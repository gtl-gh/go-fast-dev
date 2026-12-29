# 模块设计与 Go 实现规范

> 本文档给出 `go-fast-dev` 统一 HTTP 中间件管线、核心 Go 接口/结构体、Redis Key 命名与 Lua 脚本、数据库表结构与 CAS 约束、`adapter/goadmin` 精确桥接契约及测试验收门禁。所有设计均已闭环修复 [02-legacy-vulnerability-audit.md](./02-legacy-vulnerability-audit.md) 中的全部已知问题。

---

## 一、统一 HTTP 中间件管线

```mermaid
flowchart TD
    A["Recovery & RequestID"] --> B["web.TrustedProxyClientIP<br/>(net/netip CIDR 从右向左解析)"]
    B --> C["web.RoutePolicyMetadata<br/>(前置 O(1) 绑定 Method + RoutePattern)"]
    C --> D["web.AccessLog<br/>(零 Body 读取 + 全状态码 + CRLF 转义)"]
    D --> E["web.BodyLimitAndOptionalCache<br/>(按路由上限 MaxBytesReader，按需缓冲)"]
    E --> F["protection.ApiSignature<br/>(HMAC-SHA256 全要素 + 先验签后占 Nonce)"]
    F --> G["token.DualTokenAuth + GoAdminBridge<br/>(3-Key 1 RTT 鉴权 + 回写 jwtauth.JwtPayloadKey)"]
    G --> H["Casbin 权限校验<br/>(DataScope 改为业务调用时懒加载)"]
    H --> I["web.AnonymousIPRateLimit<br/>(外层 IP 兜底，与内层正交叠加)"]
    I --> J["protection.BusinessRateLimit<br/>(Redis Lua GCRA 原子限流)"]
    J --> K["protection.Idempotent<br/>(1-RTT SET NX PX + 异常 Lua 条件删)"]
    K --> L["web.ReadPageSizeGuard<br/>(仅 READ 路由校验 1..maxPageSize)"]
    L --> M["Handler + desensitize.Resp<br/>(O(1) 快路径 + ctx 控制脱敏)"]
```

**关键排序与性能约束**：
1. **`RoutePolicyMetadata` 必须置于 `BodyLimitAndOptionalCache` 之前**：在 Gin 中路由匹配后入口即可 O(1) 读取 `c.FullPath()`，据此区分上传路由（大上限）与普通路由（小上限），且**仅对少数声明需重放 Body 的路由（验签/`READ` 带 Body 查询/操作日志）开启缓冲**。
2. `AccessLog` 位于 `BodyLimit` / `ApiSignature` / `Auth` / `RateLimit` 之外，确保 `400`/`401`/`413`/`429` 全部留痕且**零 Body 读取**。
3. `DataScope` **不放在全局中间件预查 Redis**，而是仅在业务代码首次调用 `ReadScope`/`WriteScope` 时懒加载并缓存于当前请求 `ctx`（60%+ 无数据权限接口 0 Redis RTT）。
4. `AnonymousIPRateLimit` 与 `BusinessRateLimit` **正交独立生效**，不会因挂载按手机号/用户维度限流而静默关闭 IP 兜底。
5. 分布式锁调用约束：业务代码中必须保证 **加锁 → 开启 DB 事务 → 提交/回滚 → 释放锁**。

### 热路径性能与资源预算

| 场景 | Redis RTT | 内存/CPU 特征 | 实现保障 |
| --- | ---: | --- | --- |
| 普通认证 GET（无 DataScope） | **1 RTT** | 零 Body 缓冲、零反射拷贝 | 单 Key `auth:{u:uid}:sess:{sid}` + `hasDesensitizeTag=false` 快路径 |
| 幂等写接口（成功路径） | **1 RTT** | 零二次状态切换 | 单次 `SET NX PX` 到期自动释放，仅失败需重试时 Lua 条件删 |
| 普通 JSON/表单接口 | **0 RTT** | 零 Body 预缓冲 | 仅挂零拷贝 `http.MaxBytesReader` |
| 非数据权限接口 | **0 RTT** | 零 DataScope 查库/查缓存 | 懒加载模式 |

---

## 二、跨模块统一编码约定（5 项横切契约）

开工前先锁定以下 5 项全库契约，避免各模块风格分裂与后续返工：

1. **统一日志契约（标准库 `log/slog`）**
   - 核心包统一接受可选 `*slog.Logger`（缺省 `slog.Default()`，**零外部日志依赖**，严禁 `import go-admin-core/v2/logger`）。
   - 仅在 `adapter/goadmin/` 中提供一个轻量 `slog.Handler` 适配器桥接到 `go-admin-core/v2/logger`。
2. **统一优雅停机（`Close(ctx context.Context) error`）**
   - 任何持有后台协程、异步队列或长连接的组件（`push.Hub`、`notify.MailSender`、`file/s3store.ClientRegistry`、`protection` Watchdog）必须实现 `Close(ctx context.Context) error`。
   - 服务收到 `SIGTERM` 时的标准关闭顺序：**停止 HTTP 新请求接入 → `push.Hub.Close` 断开全部 SSE 长连接 → 排空 `notify.MailSender` 队列与 Watchdog 协程 → `file/s3store.ClientRegistry.Close` 等待在途流 drain → 关闭共享 Redis/DB 连接**。
3. **配置结构体统一范式（解耦配置框架）**
   - 各子包 `Config` 均为纯结构体（同时带 `yaml`、`json` tag），统一实现 `SetDefaults()` 与 `Validate() error`，在组件构造阶段同步 Fail-Fast（不耦合 Viper 或 `go-admin-core/config`）。
   - 仅在 `adapter/goadmin/` 内通过 `config.RegisterExtend[T]` 对接 YAML 热重载。
4. **默认业务错误码号段与覆写机制**
   - `errx.AppError` 预设以下不冲突的默认错误码段，并支持业务侧通过配置或选项覆写以对齐既有前端契约：

| 模块 | 默认错误码区间 | 典型错误示例 |
| --- | --- | --- |
| 通用参数 / 权限 | `40000 ~ 40399` | 参数非法、无权访问、越权拒绝 |
| 认证与双令牌（`token/`） | `40100 ~ 40199` | 未登录、过期、被顶下线、强退、客户端停用、重放吊销 |
| 限流 / 幂等 / 签名（`protection/`） | `42900 ~ 42999` | 限流触发、重复提交、签名无效、锁竞争 |
| 文件与分片（`file/`） | `43000 ~ 43099` | 后缀/魔数非法、超大小、分片状态冲突、压缩炸弹 |
| 风控 / OTP / 行为验证（`captcha/`） | `43100 ~ 43199` | 验证码错/过期/作废、PoW 校验失败、高风险冷却 |

5. **轻量可观测性 Hook（零强依赖）**
   - 在关键事件点（限流拦截、幂等冲突、Refresh 重放吊销、SSE 在线数增减、风控风险升级、PoW/行为验证通过或失败）暴露极简可选回调接口（默认 `nil`/空实现，零运行时开销），业务侧需要接入 Prometheus / OpenTelemetry 时直接挂载适配器，底座不引入任何监控 SDK。

---

## 三、核心模块详细设计

### 3.1 `adapter/goadmin/` — 唯一耦合 `go-admin-core/v2` 的桥接层

- **配置热重载**：通过 `config.RegisterExtend[T](key)` 注册增强模块配置，基于 `atomic.Pointer[T]` 无锁读取，不修改 `go-admin-core/v2/sdk/config` 全局结构。
- **共享 Redis 连接**：调用 `coreconfig.RedisOptions.Client(ctx)`（返回值直接实现 `redis.UniversalClient`），与 `storage/cache`、`storage/queue` 共享连接池，不自行重复建池。
- **JWT 鉴权上下文精确桥接契约**：

```go
package goadmin

import (
    "github.com/gin-gonic/gin"
    "github.com/go-admin-team/go-admin-core/v2/jwtauth"
    "github.com/gtl-gh/go-fast-dev/token"
)

const RawTokenContextKey = "JWT_TOKEN"

// WriteGoAdminContext 将 token.TokenSession 精确桥接到 go-admin-core/v2/jwtauth 约定。
// 必须避开原生 3 个坑：
// 1. JwtPayloadKey 必须是 jwtauth.MapClaims 类型（user/user.go 无保护断言，否则 panic）
// 2. deptid/deptId 与 deptkey/deptName 必须双写（常量与 user.Get* 读取键名大小写不一致）
// 3. identity/roleid/deptid 必须是 int64（防止雪花 ID 转 float64 精度丢失）
func WriteGoAdminContext(c *gin.Context, rawAccessToken string, s *token.TokenSession) {
    claims := jwtauth.MapClaims{
        "identity":  s.UserID,
        "nice":      s.Username,
        "roleid":    s.RoleID,
        "rolekey":   s.RoleKey,   // 注意：user.GetRoleName 实际读 "rolekey"
        "rolename":  s.RoleName,
        "datascope": s.DataScope,
        "deptid":    s.DeptID,    // user.GetDeptId 读小写
        "deptId":    s.DeptID,    // jwtauth.DeptId 常量
        "deptkey":   s.DeptName,  // user.GetDeptName 读 "deptkey"
        "deptName":  s.DeptName,  // jwtauth.DeptName 常量
        "exp":       s.AccessExpireAt / 1000,
    }
    c.Set(jwtauth.JwtPayloadKey, claims)
    c.Set(jwtauth.IdentityKey, claims)
    c.Set(RawTokenContextKey, rawAccessToken)
}
```

- **API 基类封装**：`type BaseApi struct { api.Api }`，提供 `OK(c, data)`、`Fail(c, err)`（消费 `errx.AppError` 并执行 `desensitize`）。

---

### 3.2 `errx/` — 结构化错误码与 Fail-Closed 映射

```go
type AppError struct {
    Code        int    `json:"code"`
    HTTPStatus  int    `json:"-"`
    PublicMsg   string `json:"msg"`
    InternalErr error  `json:"-"`
}

func (e *AppError) Error() string { /* 不暴露 InternalErr 给对外层 */ }
func (e *AppError) Unwrap() error { return e.InternalErr }
```

- 响应中间件规则：使用 `errors.As(err, &appErr)` 判断；命中则返回 `appErr.HTTPStatus` + `{code, msg: appErr.PublicMsg, requestId}`；未命中则**一律 Fail-Closed** 记录完整错误堆栈至日志，对外固定返回 `500` + `"系统繁忙，请稍后重试"`。

---

### 3.3 `web/` — 可信 IP、请求体硬限流、访问/操作日志与声明式匿名分级

> 将原规划中碎片化的 `clientip/`、`bodyguard/`、`anonymous/` 合并为内聚的 `web/` 包，共享请求上下文与 `RoutePolicy` 元数据，消除跨包键耦合。

- **可信客户端 IP（`web.ClientIP`）**：配置 `TrustedProxies []netip.Prefix`（默认空）。仅当 `remoteIP` 命中任一可信前缀时，从右向左拆分遍历 `X-Forwarded-For`，跳过所有可信前缀 IP，返回首个通过 `netip.ParseAddr` 验证的合法 IP（无则回退 `X-Real-IP` → `remoteIP`）。全部基于 `net/netip` 实现，零 DNS 阻塞，原生覆盖 IPv6 ULA `fc00::/7`。
- **请求体硬限流与按需缓冲**：
  - 使用 `http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)`；遇到 `*http.MaxBytesError` 直接写 `413` JSON 并 `c.Abort()`。
  - **普通路由零 Body 缓冲**；仅在 `RoutePolicy` 显式标记 `BufferBody: true`（如验签、操作日志、`READ` 带 Body 分页）时按上限读取并重置 `r.Body`。
  - MIME 判定使用 `mime.ParseMediaType(ct)`，仅匹配 `mediaType == "application/json" || strings.HasSuffix(mediaType, "+json")`。
- **声明式匿名分级与 `READ` 分页上限**：
  - 路由注册辅助器显式绑定 `RoutePolicy{Method, Pattern, Level, MaxBodyBytes, BufferBody, MaxPageSize, PageSizePolicy, DisableDefaultIPRateLimit}`。
  - 5 级默认策略：`STATIC`（120/60s）、`READ`（60/60s + `pageSize ∈ [1, 50]`）、`STANDARD`（30/60s）、`LOGIN`（10/60s + 5s 写幂等）、`SEND_CODE`（10/60s + 5s 写幂等）。
  - `READ` 分页保护：同时校验 Query（含全部多值参数）与（仅 `Level == READ` 带 Body 路由）JSON Body（`json.Decoder` + `UseNumber()` 递归检查 `pageSize`/`page_size`/`size`/`limit`），`<= 0` 或溢出均视为非法。
- **访问日志与声明式操作日志（`OperLogEvent`）**：
  - `AccessLog` **零 Body 读取**，对 path/user-agent/error message 转义 `\r`、`\n`，截断超长参数；**JSON 解析失败时绝不原样回退明文**，统一走 `desensitize.MaskLog`。
  - `OperLog` 仅显式挂载于写操作/关键管理路由：Query 与 Body 同时采集；响应体默认不记录（白名单开启时必脱敏）；大小写不敏感递归将敏感键（`password`/`token`/`secret`/`accessKey`/`phone`/`idCard` 等）值替换为 `[REDACTED]`；按 `[]rune` 截断并追加 `...(truncated)`；`UserID`/`ClientID`/`OperIP` **强制取自可信会话与 `web.ClientIP`**，异步投递至事件通道/队列落库。

> **主键与 JSON 契约说明**：新业务表主键统一使用 **`dbx` 提供的 RFC 9562 单调 UUID v7**（天然 JSON `string`，抗时钟回拨），存量 `go-admin` 系统表自增 `int` 远小于 JS `2^53`，因此**不再独立维护 `jsonx/` 包或雪花 ID 安全序列化层**。如业务按需校验 JSON 字符串字段，可直接在 `validator/v10` 注册轻量规则 `json_obj`/`json_arr`。

---

### 3.4 `token/` — 双令牌 + Redis Lua 会话

#### 核心数据结构与接口

```go
type TokenSession struct {
    SessionID             string          `json:"session_id"`
    UserID                int64           `json:"user_id"`
    Username              string          `json:"username"`
    ClientID              string          `json:"client_id"` // 一等字段，永不丢失
    RoleID                int64           `json:"role_id"`
    RoleKey               string          `json:"role_key"`
    RoleName              string          `json:"role_name"`
    DeptID                int64           `json:"dept_id"`
    DeptName              string          `json:"dept_name"`
    DataScope             string          `json:"data_scope"`
    AccessJTI             string          `json:"access_jti"`
    PrevAccessJTI         string          `json:"prev_access_jti,omitempty"`          // 静默续期/刷新旧 Access 短宽限
    PrevAccessGraceUntil  int64           `json:"prev_access_grace_until,omitempty"`  // Unix ms
    RefreshJTI            string          `json:"refresh_jti"`
    PrevRefreshJTI        string          `json:"prev_refresh_jti,omitempty"`         // 并发刷新幂等宽限
    PrevRefreshGraceUntil int64           `json:"prev_refresh_grace_until,omitempty"` // Unix ms
    GraceTokenPair        *TokenPair      `json:"grace_token_pair,omitempty"`
    RefreshFamilyGen      int64           `json:"refresh_family_gen"`
    DeviceInfo            string          `json:"device_info"`
    LoginIP               string          `json:"login_ip"`
    LoginAt               int64           `json:"login_at"`
    LastActiveAt          int64           `json:"last_active_at"`
    IdleTimeoutSec        int64           `json:"idle_timeout_sec"` // 滑动空闲超时（0 表示不启用），节流回写
    AccessExpireAt        int64           `json:"access_expire_at"`
    RefreshExpireAt       int64           `json:"refresh_expire_at"`
    UserInfo              json.RawMessage `json:"user_info,omitempty"`
    Attributes            map[string]any  `json:"attributes,omitempty"`
}

// RevokeReason 细分会话下线原因码，便于前端准确提示用户。
type RevokeReason string

const (
    RevokeReplaced      RevokeReason = "REPLACED"       // 被其他设备顶下线
    RevokeKicked        RevokeReason = "KICKED"         // 管理员强退
    RevokePwdChanged    RevokeReason = "PWD_CHANGED"    // 修改/重置密码
    RevokeClientDisabled RevokeReason = "CLIENT_DISABLED" // 客户端停用
    RevokeReuseDetected RevokeReason = "REUSE_DETECTED" // 检测到 Refresh 重放
)

// ClientPolicyProvider 实时校验客户端启用状态、允许访问路径与来源 IP 白名单（实现方应加 30~60s 短缓存）。
type ClientPolicyProvider interface {
    GetClientPolicy(ctx context.Context, clientID string) (*ClientPolicy, error)
}

type ClientPolicy struct {
    ClientID     string
    Enabled      bool
    IdleTimeout  time.Duration
    AllowedPaths []string       // 匹配 Gin FullPath()，可按 Method 限定
    IPWhitelist  []netip.Prefix // 基于 clientip 可信代理 IP 校验
    GrantTypes   map[string]bool // 精确集合匹配，严禁子串 contains
}

// LoginGuard 封装高阶防爆破模板（Lua 原子 INCR+首次 EXPIRE、标识小写归一化、统一模糊错误文案）。
type LoginGuard interface {
    CheckAndExecute(ctx context.Context, identifier string, verify func() error) error
}

type TokenManager interface {
    CreateToken(ctx context.Context, req CreateTokenRequest) (*TokenPair, *TokenSession, error)
    Authenticate(ctx context.Context, accessToken string) (*TokenSession, string /*newAccessToken*/, error)
    Refresh(ctx context.Context, refreshToken string) (*TokenPair, *TokenSession, error)
    LogoutByAccess(ctx context.Context, accessToken string) error
    LogoutByRefresh(ctx context.Context, refreshToken string) error
    ListSessions(ctx context.Context, userID int64, currentSessionID string) ([]SessionInfo, error)
    KickSession(ctx context.Context, ownerUserID int64, sessionID string) error // 严格校验归属
    AdminKickSession(ctx context.Context, sessionID string) error
    KickAllSessions(ctx context.Context, userID int64) error
    UpdateSession(ctx context.Context, sessionID string, mutate func(*TokenSession)) error // 保留剩余 TTL
}
```

#### Redis Key 命名规范（3-Key 同槽模型，100% 兼容 Redis Cluster）

> JWT Claims 中携带 `uid` 与 `sid`：普通鉴权只需 **`GET auth:{u:uid}:sess:{sid}`（1 次 RTT）** 并在内存比对 `AccessJTI`（或宽限期内的 `PrevAccessJTI`），**零额外 Access/Refresh/Grace 索引键、零孤儿 Bucket、零 Cluster `CROSSSLOT`**。

| Key 模板（统一 `{u:uid}` Hash Tag） | 类型 | TTL | 说明 |
| --- | --- | --- | --- |
| `auth:{u:uid}:sess:{sid}` | String(JSON) | `RefreshExpireAt - now` | 唯一权威 `TokenSession`（内嵌旧 Access/Refresh 短宽限字段） |
| `auth:{u:uid}:zset` | ZSET | `MAX(当前 PTTL, 新 Refresh TTL)` | member=`sid`, score=`loginAt`（`maxDevices=1` 即单端） |
| `auth:{u:uid}:rev:{sid}` | String | JWT 剩余有效期 | 存入真实 `RevokeReason` 枚举（`REPLACED`/`KICKED`/`PWD_CHANGED`/`REUSE_DETECTED`） |
| `auth:login_fail:{lowerUsername}` | String | 锁定窗口 | 独立单键，Lua 原子 `INCR + 首次 EXPIRE` |

#### 核心 Lua 逻辑：同槽原子 Refresh 轮换与防复活重放检测

```lua
-- KEYS[1]: auth:{u:uid}:sess:{sid}
-- KEYS[2]: auth:{u:uid}:zset
-- KEYS[3]: auth:{u:uid}:rev:{sid}
-- ARGV[1]: sid, ARGV[2]: submittedRefreshJTI, ARGV[3]: nowMs
-- ARGV[4]: newAccessJTI, ARGV[5]: newRefreshJTI, ARGV[6]: newAccessExpireMs
-- ARGV[7]: accessGraceMs, ARGV[8]: refreshGraceMs, ARGV[9]: pairJSON
-- ARGV[10]: revokeTTLms, ARGV[11]: revokeReasonReuse

local raw = redis.call('GET', KEYS[1])
if not raw then
  -- 已登出或被踢出的会话绝不允许复活，直接返回细分吊销原因
  local reason = redis.call('GET', KEYS[3])
  if reason then
    return {0, reason}
  end
  return {0, 'SESSION_GONE'}
end

local sess = cjson.decode(raw)
local nowMs = tonumber(ARGV[3])
local remainMs = tonumber(sess.refresh_expire_at) - nowMs
if remainMs <= 0 then
  redis.call('DEL', KEYS[1])
  redis.call('ZREM', KEYS[2], ARGV[1])
  return {0, 'EXPIRED'}
end

-- 1. 命中并发刷新宽限期：幂等返回同对新令牌，不误杀
if sess.prev_refresh_jti == ARGV[2] and sess.prev_refresh_grace_until
   and nowMs <= tonumber(sess.prev_refresh_grace_until) and sess.grace_token_pair then
  return {2, cjson.encode(sess.grace_token_pair)}
end

-- 2. 非当前 RefreshJTI 且已过宽限期：判定重放攻击，删除会话并写入真实原因码
if sess.refresh_jti ~= ARGV[2] then
  redis.call('DEL', KEYS[1])
  redis.call('ZREM', KEYS[2], ARGV[1])
  redis.call('SET', KEYS[3], ARGV[11], 'PX', math.max(remainMs, tonumber(ARGV[10])))
  return {0, ARGV[11]}
end

-- 3. 正常原子轮换：旧 Access/Refresh 仅保留内存字段宽限期
sess.prev_access_jti = sess.access_jti
sess.prev_access_grace_until = nowMs + tonumber(ARGV[7])
sess.prev_refresh_jti = sess.refresh_jti
sess.prev_refresh_grace_until = nowMs + tonumber(ARGV[8])
sess.grace_token_pair = cjson.decode(ARGV[9])
sess.access_jti = ARGV[4]
sess.refresh_jti = ARGV[5]
sess.access_expire_at = tonumber(ARGV[6])
sess.refresh_family_gen = (tonumber(sess.refresh_family_gen) or 0) + 1
sess.last_active_at = nowMs

redis.call('SET', KEYS[1], cjson.encode(sess), 'PX', remainMs)
return {1, ARGV[9]}
```

---

### 3.5 `protection/` — 限流、幂等、API 签名与分布式锁

1. **GCRA 原子限流 Lua 脚本**（Redis Key: `rl:<scope>:<route_id>:<sha256(subject)>`）：
   - Go 侧前置强校验：`rate >= 1`、`windowMs >= 1`、`burst >= 1`（默认 `burst = rate`）、`1 <= cost <= burst`，消除 `burst=0` 永久拒绝边界 Bug。
   ```lua
   -- ARGV[1]: emission_interval_ms (window_ms / rate)
   -- ARGV[2]: burst_tolerance_ms   (emission_interval_ms * burst)
   -- ARGV[3]: cost (通常为 1，前置保证 1 <= cost <= burst)
   local t = redis.call('TIME')
   local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
   local emission = tonumber(ARGV[1])
   local burst_tol = tonumber(ARGV[2])
   local cost = tonumber(ARGV[3])
   local tat = tonumber(redis.call('GET', KEYS[1])) or now
   local new_tat = math.max(tat, now) + emission * cost
   local allow_at = new_tat - burst_tol
   if now < allow_at then
     return {0, allow_at - now}
   end
   local ttlMs = math.ceil(new_tat - now) + 100
   if ttlMs < 100 then ttlMs = 100 end
   redis.call('SET', KEYS[1], new_tat, 'PX', ttlMs)
   return {1, 0}
   ```
2. **幂等 Owner Token 条件删除（正常成功路径仅 1 RTT）**（Redis Key: `idem:<route_id>:<user_or_ip>:<sha256(key)>`）：
   - 占位：**单次 `SET key ownerToken NX PX ttlMs`**（正常业务成功**不再二次发 `SET XX` 切状态**，到期自动释放，节省 1 次 Redis RTT）。
   - 仅当业务失败且允许立即重试时，执行 Lua 原子释放（失败仅打日志不覆盖业务错误）：
     ```lua
     if redis.call('GET', KEYS[1]) == ARGV[1] then
       return redis.call('DEL', KEYS[1])
     end
     return 0
     ```
3. **API 签名规范化原文**（`HMAC-SHA256`，先验签后 `SET sig:nonce:<appId>:<nonce> "1" NX PX (2*window+skew)`）：
   ```text
   <HTTP_METHOD>\n
   <CLEAN_CANONICAL_PATH>\n
   <CANONICAL_QUERY_RFC3986_SORTED>\n
   <LOWER_HEX_SHA256(RAW_BODY_BYTES)>\n
   <APP_ID>\n
   <TIMESTAMP_MS>\n
   <NONCE>
   ```
4. **分布式锁**：同幂等 Owner Token 模式 + 基于 `context.Context` 的可选 Watchdog 续期协程（间隔 `ttl/3`，设最大续期总时长）。

---

### 3.6 `file/`（含 `file/s3store/`）— 流式分片编排与 4 项高 ROI 安全防线

#### 数据库表结构要点（精简状态机与联合主键）

```sql
CREATE TABLE upload_session (
    upload_id        VARCHAR(64)  PRIMARY KEY,
    tenant_id        BIGINT       NOT NULL DEFAULT 0,
    uploader_id      BIGINT       NOT NULL,
    file_name        VARCHAR(255) NOT NULL, -- 清洗后的展示名
    storage_ext      VARCHAR(16)  NOT NULL, -- 小写白名单扩展名
    file_size        BIGINT       NOT NULL,
    chunk_size       INT          NOT NULL,
    total_parts      INT          NOT NULL,
    expected_sha256  CHAR(64)     NULL,
    status           VARCHAR(16)  NOT NULL, -- 创建即 UPLOADING；流转 MERGING / COMPLETED / FAILED / CANCELLED
    version          BIGINT       NOT NULL DEFAULT 0,
    merge_started_at DATETIME     NULL,
    expire_at        DATETIME     NOT NULL,
    final_file_id    VARCHAR(64)  NULL,
    created_at       DATETIME     NOT NULL,
    updated_at       DATETIME     NOT NULL,
    INDEX idx_status_expire (status, expire_at),
    INDEX idx_uploader (tenant_id, uploader_id)
);

CREATE TABLE upload_session_part (
    upload_id   VARCHAR(64)  NOT NULL,
    part_number INT          NOT NULL,
    part_size   INT          NOT NULL,
    sha256      CHAR(64)     NOT NULL,
    etag        VARCHAR(128) NOT NULL,
    storage_key VARCHAR(512) NOT NULL,
    created_at  DATETIME     NOT NULL,
    PRIMARY KEY (upload_id, part_number) -- 省去多余自增主键与二级唯一索引
);
```

- **合并 CAS**：`UPDATE upload_session SET status='MERGING', merge_started_at=?, version=version+1 WHERE upload_id=? AND tenant_id=? AND uploader_id=? AND status='UPLOADING'`；仅 `RowsAffected == 1` 继续。
- **统一 S3 协议驱动（独立子包 `file/s3store/` 隔离 `aws-sdk-go-v2`）**：
  - 配置项显式包含 `Endpoint`、`Region`、`Bucket`、`ForcePathStyle bool`（禁止按 endpoint 子串猜测）、`AccessPolicy`（默认 **`PRIVATE`**）、`CustomDomain`（仅绑定默认桶生效）、以及 `RequestChecksumCalculation: WHEN_REQUIRED` / `ResponseChecksumValidation: WHEN_REQUIRED`（兼容阿里云 OSS/MinIO/七牛网关）。
  - `ClientRegistry` 以 `atomic.Pointer` 保存不可变客户端句柄 + `singleflight.Group` 防并发重复建连；配置变更经 `dbx.AfterCommit` + `redisx` Pub/Sub 广播跨节点失效，旧客户端待在途请求 drain 结束后再释放连接，**绝不强关在途大文件流**。
  - 预签名：自定义域名使用 **`github.com/aws/aws-sdk-go-v2/aws/signer/v4` 的 `PresignHTTP`** 对 `domainUri + encodedPath` 无桶名签名；直传优先采用 **S3 Presigned POST Policy**（锁定 `content-length-range`、`Content-Type` 与精确 `key`），`secretKey` 落库与缓存均走 `encrypt/`。
  - 下载响应：直接 `io.Copy` 流式输出（严禁整文件读 `[]byte`），附加 `Access-Control-Expose-Headers: Content-Disposition`。
- **4 项高 ROI 核心文件安全防线（拒绝过度防御）**：
  1. **存储重命名**：一律使用 `UUIDv7 + 白名单小写后缀`；展示名仅做 UTF-8 + `norm.NFKC`、去控制符/BiDi/路径符与首段 Windows 保留名校验。
  2. **大小硬上限 + 前 4KB 魔数校验**：仅读取文件头（不整文件读内存），OOXML（`docx`/`xlsx`/`pptx`）额外用 `archive/zip.NewReader` 验证 `[Content_Types].xml`。
  3. **有界 ZipBomb & ZipSlip 检测**：仅在允许上传压缩包且需服务端解压/解析时触发，读 Central Directory、共享全局解压预算、`maxEntries`、`maxDepth`，拒绝绝对路径、`..` 与 `os.ModeSymlink`。
  4. **下载/预览响应头隔离**：强加 `X-Content-Type-Options: nosniff` + `CSP: default-src 'none'; sandbox`，禁内联预览 `html`/`svg`（私有桶/独立域名兜底）。
  - **明确不做**：不实施图片重编码/EXIF 剥离、全文件 Polyglot 滑窗扫描、`ConfigFileDetector`、PDF `FlateDecode` 压缩流扫描及默认全量 OOXML XXE 解压扫。
- **清理条件**：`(expire_at < NOW() AND status IN ('UPLOADING','FAILED','CANCELLED')) OR (status = 'MERGING' AND merge_started_at < NOW() - INTERVAL 30 MINUTE)`，确认底层对象全部删完再删 DB 记录。

---

### 3.7 `encrypt/` 与 `desensitize/`

- **`encrypt/`**：
  - 保留零外部依赖的 `CipherSuite` 接口（默认国际套件 `AES-256-GCM` + `HKDF-SHA256` + `HMAC-SHA256`；如需国密由业务侧外部实现，不在底座预置 `encrypt/gm` 子包）。
  - **GORM 原生集成（推荐 `schema.SerializerInterface`）**：注册 `schema.RegisterSerializer("enc", encSerializer)`，模型字段保持普通 `string` 并标注 `gorm:"serializer:enc"`。序列化/反序列化时直接从 `*schema.Field` 读取 `field.Schema.Table` 与 `field.DBName` 构造精准 `AAD = keyID + "|" + table + "." + col`（避免 `driver.Valuer`/`sql.Scanner` 拿不到列上下文且难注入实例的问题）。
  - 加密信封：`ENC$<keyID>$<base64url(nonce12 || ciphertext || tag16)>`，启动校验 `Keys[CurrentKeyID]` 非占位符且 ≥32B；解密失败必报错，绝不吞异常明文落库。
  - 盲索引：独立 `HKDF(key, "blind-index:"+table+":"+col)` 计算 `HMAC-SHA256(normalize(plaintext))` 存 `*_hash` 列。
- **`desensitize/`**：
  - `reflect.Type` 启动/首次缓存 `{hasDesensitizeTag bool, fields []fieldMeta}`：**`hasDesensitizeTag == false` 时走 `O(1)` 零分配快路径直接原样返回**（覆盖 80%+ 普通响应 DTO）。
  - 支持字段级权限/角色动态豁免（例如 `desensitize:"mobile,perm=sys:user:phone,role=auditor"`）及新增策略 `fixed_mask`、`secret`、`clear`、`ipv4`、`ipv6`。
  - 定义 `type ExemptChecker func(ctx context.Context, roles, perms []string) bool`：**严格 Fail-Closed**（未注入 Checker 或 `ctx` 无主体时强制脱敏）；`password`/`secret`/`clear` 强制不可豁免；底座不硬编码超管免脱敏。
  - **Copy-on-Write 安全遍历**：`time.Time`、`json.Marshaler`、`encoding.TextMarshaler` 一律视为**叶子节点原样复用**，仅对包含 `desensitize` tag 的 exported string 路径按需写时复制，避免反射拷贝 unexported 字段 panic 或丢值。
  - 输出层按 `cfg.Enabled && !desensitize.IsIgnore(ctx)` 执行 `[]rune` 安全切片；短秘钥长度 ≤ `prefix+suffix+4` 时一律返回固定 `"******"`。

---

### 3.8 `datascope/` 与 `treex/`

```go
type DataScopeContext struct {
    UserID      int64             `json:"user_id"`
    DeptID      int64             `json:"dept_id"`
    IsAdmin     bool              `json:"is_admin"`
    RoleGrants  []RoleScopeGrant  `json:"role_grants"` // 按角色保留权限，供接口权限收敛
}

// DataPermissionAccess 按当前路由所需权限/角色收敛参与计算的角色子集，防多角色跨接口越权。
type DataPermissionAccess struct {
    RequiredPerms []string
    RequiredRoles []string
}
```

- **懒加载（Lazy Load）**：不在全局中间件预查 Redis；仅在首次调用 `ReadScope`/`WriteScope` 时加载并缓存于当前请求 `ctx`（无数据权限接口 0 Redis RTT）。
- **6 种标准策略**：`ALL`、`CUSTOM`、`DEPT`、`DEPT_AND_CHILD`、`SELF`、**`DEPT_AND_CHILD_OR_SELF`**。
- **兼容单/多角色与 Fail-Closed**：传入 `DataPermissionAccess` 时仅合并真正授予该权限/角色的角色子集；**未传入时（如存量单角色 `go-admin`）直接使用用户生效角色列表**；若未登录、`ctx` 无上下文、筛选/角色结果为空、`UserID<=0` 或 `DeptID<=0`，一律附加 `1 = 0`。
- **显式 GORM `Scopes`（不做脆弱 SQL AST 重写）**：提供 `db.Scopes(datascope.ReadScope(ctx, opt))`（多条件 `OR` 括号包裹）与 `db.Scopes(datascope.WriteScope(ctx, opt))`（显式挂载到 `UPDATE`/`DELETE` 查询，防跨部门 IDOR 修改/删除）。
- GORM Scope 注入：先正则 `^[a-zA-Z_][a-zA-Z0-9_]*$` 校验 `tableAlias`/`deptCol`/`userCol`；组合条件用独立 `db.Where(subTx)` 强加括号隔离优先级；`len(DeptIDs) > 500` 分片或切 `EXISTS` + 前缀索引；严禁引入 SpEL 拼 SQL。
- 缓存失效：通过 `dbx.AfterCommit(ctx, ...)` 回调在事务提交后收集旧祖先+新祖先+本部门+子孙关联用户，Pipeline 分批 `UNLINK`。
- **`treex/`**（泛型树工具）：零反射 `Build`、`BuildMultiRoot`（`allParentIDs - allNodeIDs`，完美适配 `datascope` 裁剪后断根子树）、`LeafNodes`、`BuildPathMap`（`"根/子/叶" -> Node` 供 `excel/` 树形字典使用）；内置 `visited` 环检测与最大深度限制，空结果返回空切片而非 `nil`。

---

### 3.9 `push/`、`captcha/`、`redisx/`、`excel/`、`dbx/`、`xss/`、`notify/`

- **`push/`**：
  - 标准化推送消息结构 `PushMessage{MessageID, Type, Source, Message, Data, Path, Timestamp}` 与可插拔 `Transport` 接口（默认实现 SSE，预留未来扩展 WebSocket 边界：强制 Origin 白名单、禁 Pong 回 Pong、禁客户端文本直推 Redis Pub/Sub、握手前鉴权、按 `connID` 比对清理）。
  ```go
  type Client struct {
      ID     string      // UUID v7，独立于 Token
      UserID int64
      sendCh chan []byte // 有界缓冲（如 64）
      done   chan struct{}
  }
  ```
  `Hub` 维护 `map[int64]map[string]*Client`；广播非阻塞 `select default` 驱逐慢端；单 `writeLoop` 串行写出事件与 25s 心跳 + `SetWriteDeadline`；`POST /sse/ticket` 换 30s 一次性 Ticket（Redis `GETDEL`）；响应头必含 `X-Accel-Buffering: no`；客户端主动断连（`context.Canceled`/`EPIPE`/`ECONNRESET`）做 Debug 级降噪。
- **`captcha/`（含隔离依赖 `captcha/behavior/`）— 淘汰传统图形验证码，纯自托管分层对抗方案**：
  1. **短信 / 邮箱 OTP 原子校验 Lua 脚本**（Redis Hash `otp:{scene}:{normalizedTarget}`，字段 `code` / `attempts`；Go 侧前置校验目标非空、`submitted_code` 非空、`max_attempts > 0`）：
     ```lua
     -- ARGV[1]: submitted_code, ARGV[2]: max_attempts
     local stored = redis.call('HGET', KEYS[1], 'code')
     if not stored then return 0 end -- 不存在或已过期
     if stored == ARGV[1] then
       redis.call('DEL', KEYS[1])
       return 1 -- 校验成功并原子销毁
     end
     local attempts = redis.call('HINCRBY', KEYS[1], 'attempts', 1)
     if attempts >= tonumber(ARGV[2]) then
       redis.call('DEL', KEYS[1])
       return -1 -- 超过重试上限已作废
     end
     return 0 -- 错码但保留 OTP 防单次 DoS
     ```
  2. **轻量异常行为风控（`RiskAssessor`，零外部依赖）**：综合 3 项确定性信号判定风险等级 `Low` / `Medium` / `High`：
     - 账号连续失败次数（复用 `token.LoginGuard` 计数：≥2 → `Medium`，≥5 → `High` 锁定冷却）；
     - 同 IP 短时（如 5 分钟）尝试多账号撞库检测（**有界 Set，上限 16 个元素防内存膨胀**）：
       ```lua
       -- KEYS[1]: risk:ip_accts:{clientIP}, ARGV[1]: lowerAccountHash, ARGV[2]: ttlSec, ARGV[3]: maxSize(16)
       local cnt = redis.call('SCARD', KEYS[1])
       if cnt < tonumber(ARGV[3]) then
         redis.call('SADD', KEYS[1], ARGV[1])
         cnt = redis.call('SCARD', KEYS[1])
       end
       if redis.call('TTL', KEYS[1]) < 0 then
         redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
       end
       return cnt
       ```
     - 高成本敏感入口（发短信/发邮件/公开注册/找回密码）默认起评 `Medium`。
     - **三级渐进策略**：`Low`（正常首次登录）→ 仅无感轻量 ALTCHA PoW（~100ms）或免挑战放行；`Medium` → 弹出 `go-captcha/v2` 点选/滑块 + 提难 PoW；`High` → 直接冷却返回 `429`。
  3. **动态难度自托管 ALTCHA PoW（纯 Go 标准库 `crypto/sha256` + `crypto/hmac`，零第三方包）**：
     - 签发：`salt = randHex(16) + "?expires=" + expUnix`，`secretNumber` 随机落于 `[0, maxNumber]`（`Low` 低难度 ~100ms，`Medium` 提难 10~20× 至 1~3s），`challenge = sha256(salt + secretNumber)`，`signature = hmacSHA256(hmacKey, challenge)`；下发 `{algorithm: "SHA-256", challenge, salt, maxNumber, signature}`（**不写 Redis**）。
     - 校验（**先验算后占 Redis 防未认证写放大**）：解析 `expires` 未过期 → `hmac.Equal` 验签名 → `sha256(salt + submittedNumber) == challenge` → **全部通过后**再执行 `SET pow:used:{sha256(salt)} "1" NX PX remainTTL` 防重放。
  4. **统一 `HumanVerifier` SPI 与 `captcha/behavior/`（独立叶子包隔离 `github.com/wenlng/go-captcha/v2`）**：
     - 接口：`type HumanVerifier interface { Verify(ctx context.Context, token string, clientIP string) error }`。
     - `captcha/behavior/` 适配 PC Vue 与移动端 UniApp（优先推荐多字/图标点选或滑块）：
       - **资源单例预加载**：启动期一次性加载背景图与字体（严禁按请求读盘/解析字体）；
       - **签发限流**：生成接口强制挂载 `web` 匿名 IP 限流（防滥用绘图 CPU）；
       - **Redis Hash 存储**：`bcap:{challengeID}` 含 `{answer, attempts, issued_at}`（拒绝空 `challengeID`，TTL 120s）；
       - **单段 Lua 原子校验**：先校验服务端 **`nowMs - issued_at >= 250`**（防瞬移脚本，前端上报的耗时不可信）、坐标/点选误差容差匹配、命中即 `DEL`、错 3 次作废；
       - **滑块轨迹基础校验**：校验采样点数量下限与时间/位移速度方差（拒绝零方差匀速直线拖动）。
- **`redisx/`**：
  - `ScanAndUnlink(ctx, pattern, batchSize, maxKeys)` 流式分批 `UNLINK`，Cluster 模式 `ForEachMaster` 节点内执行；PubSub 订阅返回 `unsubscribe func() error`。
  - 可选全局 `KeyPrefix` 包装与 `SetKeepTTL`（兼容更新值不覆盖剩余过期时间）。
  - 自愈式单条 Lua 原子单据发号器 `NextSequence`（Go 侧前置校验 `step > 0 && ttlSeconds > 0`；用 `TTL < 0` 替代 `v == step`，既不延长活跃 Key TTL，又能自愈遗留无 TTL 键）：
    ```lua
    -- KEYS[1]: seq:{biz}:{dateBucket}, ARGV[1]: step, ARGV[2]: ttlSeconds
    local v = redis.call('INCRBY', KEYS[1], tonumber(ARGV[1]))
    if redis.call('TTL', KEYS[1]) < 0 then
      redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
    end
    return v
    ```
- **`excel/`（明确双模式边界，确保纯 Go 稳健落地）**：
  - **大数据流式模式**：基于 `excelize.StreamWriter` 分批写出与 `Rows` 流式读入（配合解压预算/行数上限、`SanitizeExcelFormula`、单例 `validator.New()`、请求级 `DictCache`），专注高性能吞吐，**不做 `MergeBy` 合并**。
  - **常规报表模式**（强制行数上限如 ≤20,000 行）：支持带 `MergeBy` 依赖字段的单元格合并（空值中断）、必填表头高亮与批注、二级级联下拉（`DropDownOptions` + `DefinedName` + `=INDIRECT(...)` + 名称合法性校验；**单隐藏 Sheet `_dict_options` 多列存储 + 主表二级列单条范围规则**，强检总长 `> 255`）。
  - **简单模板填充**：收口为**单对象变量 + 单列表纵向填充**（强制经 `fs.FS`/`embed.FS` 安全根目录加载防路径穿越，填充值同样执行 `SanitizeExcelFormula`）；**不支持**复杂多表/多区域动态模板（`MULTI_LIST`），多表格报表改用多 Sheet 分别写出。
  - 通用能力：动态列裁剪（`IncludeFields`/`ExcludeFields`）、流式分页 ZIP 导出（清洗文件名与 `ZipEntry`）、结构化错误返回（严禁拼 `<br/>`）、RFC 5987 文件名编码、`Access-Control-Expose-Headers: Content-Disposition`。
- **`dbx/`**：
  - 行值游标分页 `(sort_col, id) < (?, ?)`（**Base64URL JSON 不透明游标 + 严格类型校验 + 强白名单列名**）；**强制默认/最大 `pageSize` 闭区间 + `AllowedSortCols` 白名单映射**；参数化跨库 `FindInSet(dialect, col, val)`（列名正则校验）。
  - **RFC 9562 Section 6.2 单调 UUID v7**：统一作为新业务主键（天然 JSON `string`），维护 `(lastMs, 12-bit counter)` 抗时钟回拨（同毫秒递增、回拨维持 `lastMs` 递增），底层使用 `crypto/rand` 播种的 `math/rand/v2.ChaCha8`。
  - **极简事务后钩子（弥补 Go/GORM 无 `@TransactionalEventListener(AFTER_COMMIT)`）**：
    ```go
    // Transaction 包装 gorm.DB.Transaction；仅当事务成功提交后按序触发全部 AfterCommit 回调，回滚时不触发。
    func Transaction(ctx context.Context, db *gorm.DB, fn func(txCtx context.Context, tx *gorm.DB) error) error
    func AfterCommit(ctx context.Context, hook func()) // 非事务 ctx 下直接立即执行
    ```
  - 脱敏截断 GORM SQL Logger（**吸纳 `IgnoreTables`：先剥离单引号字面量再匹配表名**）；`ctx` 驱动 `db.Unscoped()`。
- **`xss/`**（隔离依赖 `bluemonday`）：封装 `bluemonday.UGCPolicy()` 供富文本字段反序列化后调用。
- **`notify/`**：
  - **`MailSender` 基于纯 Go 标准库 `net/smtp` + `crypto/tls` + `mime/multipart` 实现（零第三方邮件库）**，吸纳 `MailBuilder` 流畅选项（`Cc`/`Bcc`、附件、CID 内嵌图、按次覆盖账号不污染全局），严守 `net/mail.ParseAddress`、禁 `\r\n\x00`、`html/template`、默认超时、有界异步队列与异常路径 `defer Close`。
  - `SmsSender` 轻量化 SPI + 统一对外错误脱敏（对接 `errx.AppError`）。
  - `secbaseline` 启动安全检查：prod 禁默认密钥、关 Swagger、开上传安全、**禁止 `AllowCredentials=true` 与 `AllowedOrigins=["*"]` CORS 共存**。

---

## 四、测试与验收门禁

> 通用代码规范、注释标准、五层自动化测试金字塔（单测/并发/基准/Fuzz/集成）、覆盖率门禁（核心包 ≥85%、整体 ≥80%）、CI 流水线与防 AI 假测试铁律统一归口于 [04-coding-standards-and-testing.md](./04-coding-standards-and-testing.md)；本节仅列出各模块合并前必过的专项回归用例清单。

1. **P0/P1 漏洞专项回归用例清单**：
   - `token/`：**3-Key 均带 `{u:uid}` 同槽标签校验（Redis Cluster 零 `CROSSSLOT`）**；并发 20 路 `/refresh` 同旧 Refresh Token 仅触发宽限期返回同对新令牌不误杀；宽限期外重放精确吊销当前 `sessionID` 且写入真实 `REUSE_DETECTED` 原因码、重登立即可用；**已踢/已登出会话调 `/refresh` 必返 `SESSION_GONE`/吊销原因且绝不复活**；跨用户 `KickSession` 必返 `ErrForbidden` 且受害者会话完好；静默续期并发请求不报 401；`adapter/goadmin` 下 `jwtauth/user.GetUserId/GetDeptId/GetDeptName/GetRoleName` 零 panic 且取值精确。
   - `protection/`：GCRA 窗口到期后继续请求不报错、**`burst=1` 与 `burst=0` 前置校验边界正确**；更改业务入参不绕过 IP 限流；伪造 `X-Forwarded-For` 不绕过；**正常写接口幂等仅 1 次 Redis RTT** 且超时后旧请求异常不误删新请求锁；非 JSON Body 改动导致签名验签失败；`appId` 不存在与错签返回完全相同响应。
   - `web/`（原 `clientip`/`bodyguard`/`anonymous`）：`pageSize=0/-1/4294967297` 与 `READ` 路由嵌套 JSON 超限均被拦截；`GET /item/:id` 匿名不影响 `DELETE /item/:id` 鉴权；**普通路由零 Body 缓冲，Chunked 超限直返 `413`**；`AccessLog` 零 Body 读取。
   - `file/`（含 `file/s3store`）：12 分片并发乱序上传合并后 SHA-256 与原文件完全一致；0/1 分片合并无 `INIT` 状态阻塞；非本人 `uploadId` 操作全部返 403；文件名含双换行符与 `CON.a.jpg` 被拒；压缩包 ZipBomb & ZipSlip 被拒；动态切换 S3 配置时在途并发上传下载不中断报错；`PresignPost` 拒绝超大小/错 MIME 直传。
   - `encrypt/`（`serializer:enc`）：验证密文跨列移植因 `AAD` 不匹配被拒绝；`"vip:13800138000"` 正常加密落库与解密还原；密钥环切换新 KeyID 后旧密文可解。
   - `desensitize/`（权限豁免、快路径与 CoW）：未注册 `ExemptChecker` 时强制 Fail-Closed 脱敏；`password`/`secret`/`clear` 即使豁免命中也不可返回明文；`WithIgnore(ctx)` 在响应层真正跳过脱敏；`json:"user_phone"` 蛇形字段与 Emoji/中文姓名脱敏无乱码；**含 `time.Time` / `json.Marshaler` 字段的 DTO 脱敏后时间值完整不丢失不 panic**；**无脱敏字段 DTO 走 `O(1)` 零分配快路径**；`MaskLog` 含邮箱时保留完整日志上下文。
   - `datascope/` & `push/` & `excel/` & `dbx/` & `redisx/` & `treex/` & `notify/`：**非数据权限接口 0 Redis DataScope 查询（懒加载）**；缓存命中后本部门策略结果与未命中一致；部门移动后旧/新祖先缓存均失效；**多角色跨接口按 `DataPermissionAccess` 收敛不继承他接口 `ALL` 权限，未传时兼容单角色，写操作 `UPDATE`/`DELETE` 拦截越权**；SSE 同用户 3 Tab 共存且慢消费者不阻塞正常用户；Excel 多值字典全量转换、公式注入前置 `'`、大数导出再导入不报错、**二级级联下拉仅生成单条范围规则且模板加载拦截 `..` 路径穿越**；游标越界返回空页、**非白名单排序列被拒**；`NextSequence` 高并发单调不重复、不续期且可自愈无 TTL 遗留键；**UUID v7 在模拟时钟回拨 1s 时仍严格单调递增不撞号；`dbx.Transaction` 回滚时不触发 `AfterCommit` 钩子**；`treex` 对环数据 `A->B->A` 安全返回错误/截断不栈溢出；`secbaseline` 拦截 `AllowCredentials=true` 与 `AllowedOrigins=["*"]`。
   - `captcha/`（含 `captcha/behavior/`）：OTP 并发 10 路仅 1 次成功、单次错码不作废合法码、空码拦截；**`RiskAssessor` 同 IP 灌入 50 个随机账号时 Redis Set 大小恒定 ≤16**；**ALTCHA PoW 错误解不写 Redis、正确解重放必被拒、动态难度随风险等级提升**；**`go-captcha/v2` 行为验证 `<250ms` 瞬移必拒、匀速零方差轨迹必拒、错 3 次作废、并发 10 路仅 1 次成功**。
   - `token/`（客户端策略与空闲超时）：客户端禁用后在短缓存失效窗口内立即拦截存量 Token，伪造 `X-Forwarded-For` 不绕过 `IPWhitelist`，`grantType` 子串（如 `sms_v2` 传 `sms`）被精确拒绝。
