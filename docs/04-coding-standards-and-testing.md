# 代码规范、注释标准与自动化测试体系

> 本文档面向 **AI 辅助研发 + 长期可维护 Go 基础库** 场景，统一 `go-fast-dev` 的编码风格、GoDoc 与行内注释规范、五层自动化测试金字塔以及防 AI“假测试/翻车”铁律。  
> 各模块的具体漏洞回归用例见 [03-module-design-and-implementation.md](./03-module-design-and-implementation.md) 第四节。

---

## 一、代码规范与风格（Idiomatic Go 强约束）

### 1.1 编码、格式化与 Import 分组
- **文件编码**：全部文本文件强制 **UTF-8 无 BOM + LF 换行**；`.go` 使用 Tab 缩进，`.md`/`.yml` 使用 2 空格。
- **格式化**：提交前必须经过 `gofmt` 与 `goimports`，CI 校验 `gofmt -l .` 输出为空。
- **Import 三段分组**（组间空行，严禁使用无意义别名）：
  1. Go 标准库；
  2. 第三方库；
  3. 本模块内包（`<module-path>/...`）。

### 1.2 命名规范
- **包名**：全小写短单词，禁用下划线、驼峰和无意义泛称（禁用 `utils`、`common`、`helpers`、`base`）。
- **错误哨兵**：导出的预定义错误一律以 `Err` 开头（如 `ErrForbidden`、`ErrSessionGone`）。
- **接口命名**：按最小职责命名（单方法优先 `-er` 后缀，如 `HumanVerifier`、`ClientPolicyProvider`），**禁止** Java 式 `I` 前缀（禁用 `ITokenService`）。
- **布尔命名**：优先采用 `Is`/`Has`/`Allow`/`Enable` 前缀（如 `IsAdmin`、`HasAll`、`AllowPlaintextFallback`）。
- **首字母缩写大小写一致**：`ID`、`URL`、`HTTP`、`IP`、`TTL`、`UUID`、`JSON`、`SQL`、`API`、`EOF`、`AAD`、`PoW`（如 `UserID`、`ClientIP`、`ParseUUID`，禁止 `UserId`、`ClientIp`）。
- **接收者命名**：简短一致的 1~2 字母（如 `m *Manager`、`h *Hub`），禁止 `this`/`self`，同一类型不混用值接收者与指针接收者。

### 1.3 函数、错误处理与依赖注入
- **`context.Context` 准则**：永远作为函数的**第一个参数**命名为 `ctx`；**严禁将 `context.Context` 存入结构体字段**。
- **函数复杂度**：优先卫语句早返回（Early Return）压平嵌套；单函数逻辑建议不超过 60 行；参数超过 4 个时收口为 `Config`/`Request` 结构体或 Functional Options。
- **错误处理**：
  - 严禁忽略任何 `error`（包括 `Close()`、`Flush()`、Redis 清理错误；清理失败仅记录日志时须显式写出并说明原因）；
  - 包装底层错误必须使用 `%w`（`fmt.Errorf("...: %w", err)`）或 `errx.AppError.Unwrap()` 保留原因链；
  - 严禁将底层 SQL、路径、密钥或第三方原始报错直接拼进对外响应文案。
- **禁止运行时 `panic`**：库代码运行时禁止 `panic`，仅允许在 `init()` / 显式启动注册阶段对明确编程错误（如重复注册同一 key、空必填配置）抛 `panic`（组件构造优先返回 `error`）。
- **禁止隐藏全局可变状态**：除 `adapter/goadmin/` 桥接 `go-admin-core/v2` 的既有约定外，核心子包禁止定义可写全局变量或依赖 `init()` 隐式连库/连 Redis，一律通过构造函数显式注入 `*goredis.Client`、`*gorm.DB`、`*slog.Logger`。

### 1.4 并发、资源与安全红线
1. **禁止非 `adapter/goadmin/` 包 `import github.com/go-admin-team/go-admin-core/v2`**。
2. **禁止无界结构与无退出路径协程**：禁止无容量上限/无淘汰策略的进程内 `map` 缓存；禁止无超时的 `&http.Client{}`；禁止无 `ctx.Done()`/`done` 退出机制的 goroutine；凡持有后台协程、异步队列或长连接的组件必须实现 `Close(ctx context.Context) error`。
3. **禁止无上限读取外部输入**：HTTP Body 必须经 `http.MaxBytesReader`；禁止无上限 `io.ReadAll(r.Body)` 或无解压预算的 `zip`/`gzip` 读取。
4. **禁止字符串拼接 SQL**：表别名/列名必须经过严格标识符正则白名单校验，值一律参数化绑定。
5. **禁止日志明文泄露**：严禁打印密码、JWT、Refresh Token、密钥、`appSecret`、AK/SK、原始请求入参对象。
6. **并发安全性声明**：所有导出类型必须明确标注“并发安全”或“非并发安全（仅限单协程/请求内使用）”。

### 1.5 `.golangci.yml` 强制启用的核心 Linter

| Linter | 拦截重点 |
| --- | --- |
| `errcheck` | 遗漏处理的返回值错误 |
| `govet` | 常见逻辑错误、锁拷贝、printf 格式错位 |
| `staticcheck` | 废弃 API、死代码、可疑条件分支 |
| `bodyclose` | HTTP `resp.Body` 未关闭导致连接泄漏 |
| `sqlclosecheck` | `sql.Rows`/`Stmt` 未关闭 |
| `gosec` | 弱哈希/弱随机、硬编码凭证、路径穿越等安全问题 |
| `nilerr` | `if err != nil { return nil }` 吞错反模式 |
| `exhaustive` | 枚举 `switch` 遗漏分支 |
| `revive` | 导出符号命名、GoDoc 缺失、缩写大小写规范 |

---

## 二、注释写法规范（GoDoc + 防 AI 废话注释）

### 2.1 语言与总体原则
- **默认语言**：使用简明准确的**中文**编写注释；专有名词、类型名、方法名、协议名、字段 tag 保持英文原文。
- **核心原则**：GoDoc 讲 **契约（做什么、边界、并发安全、返回值）**；行内注释只讲 **Why（为什么这么写、防什么攻击、避什么坑）**，严禁复述代码表面行为。

### 2.2 GoDoc 硬性要求
1. **覆盖范围**：所有导出包（`doc.go`）、导出 `type` / `interface`、导出函数 / 方法、导出常量与 `Err*` 哨兵必须编写 GoDoc。
2. **首句格式**：必须以**被注释符号名开头**（符合 GoDoc 工具规范），一句说清核心职责：
   ```go
   // Refresh 原子轮换双令牌并执行重放检测。
   // 并发安全：单段同槽 Redis Lua 完成宽限期幂等、轮换与重放吊销；
   // 已登出或被踢出的会话绝不复活，直接返回对应 RevokeReason。
   func (m *Manager) Refresh(ctx context.Context, refreshToken string) (*TokenPair, *TokenSession, error)
   ```
3. **关键契约必写项**：
   - 是否**并发安全**；
   - 是否**Fail-Closed**（如未配置 Checker、无权限上下文时的默认行为）；
   - 重要的错误返回或哨兵错误（如 `ErrForbidden`、`ErrSessionGone`）；
   - 是否有所有权/关闭责任（如“调用方须负责调用 `Close(ctx)`”）。

### 2.3 包级 `doc.go` 标准模板

```go
// Package token 提供基于双令牌与 3-Key 同槽 Redis Lua 的会话管理能力。
//
// 核心特性：
//   - 统一使用 {u:<userID>} Hash Tag，兼容 Redis Cluster；
//   - 普通鉴权仅需 1 次 Redis RTT，旧 Access/Refresh 宽限期内嵌于会话 JSON；
//   - 支持空闲超时（IdleTimeout）、细分下线原因与客户端策略实时校验。
//
// 并发安全：Manager 实例并发安全，可在服务生命周期内单例复用。
package token
```

### 2.4 行内注释：正例 vs 反例

- **禁止的 AI 废话注释（What）**：
  ```go
  // BAD: 遍历用户列表
  for _, u := range users {
  // BAD: 如果错误不为空则返回错误
  if err != nil {
      return err
  }
  // BAD: 定义变量 count 初始为 0
  count := 0
  ```
- **推荐的高价值注释（Why）**：
  ```go
  // GOOD: 先验算 HMAC/SHA-256 全部通过后再写 Redis，防止未认证请求利用错误解放大 Redis 写入。
  // GOOD: 必须双写 deptid/deptId，go-admin-core/v2/jwtauth 的常量与 user.GetDeptId 大小写不一致。
  // GOOD: 此处按 []rune 而非字节/UTF-16 切片，避免截断中文生僻字或 Emoji 产生非法 UTF-8。
  // GOOD: 单锁内先比对指针再删除，防止旧连接异步关闭回调误删同 connID 的新连接。
  ```
- **Lua 脚本头部注释（强制）**：每段内嵌 Lua 脚本顶部必须注明全部 `KEYS[i]`、`ARGV[i]` 含义及返回值协议枚举。
- **TODO 纪律**：禁止提交无负责人/无上下文的 `TODO`/`FIXME` 与成段注释掉的死代码。

---

## 三、自动化测试体系（五层金字塔 + 门禁）

### 3.1 五层测试结构

| 层级 | 运行方式 | 工具与目标 | 适用范围 |
| --- | --- | --- | --- |
| **1. 单元测试** | 默认 `go test -race ./...`（离线秒跑） | `internal/testutil/`（`miniredis` 支持 Lua + 内存 SQLite）+ 表格驱动 `t.Run` | 全部子包核心逻辑、边界条件、错误分支与 Lua 全部返回值路径 |
| **2. 并发竞态测试** | 同上（强制 `-race`） | `sync.WaitGroup` + 同步起跑 barrier（`close(startCh)`）多协程并发压测 | `token` 刷新/踢人、`protection` 限流/幂等/锁、`push.Hub`、`file` 分片 CAS、`dbx` UUID v7、`captcha` Lua、`s3store.ClientRegistry` 热切换 |
| **3. 基准与分配门禁** | `go test -bench=. -benchmem` | 固化关键热路径性能指标，防止无意识回退 | `desensitize` 无 tag 快路径（断言 `0 B/op, 0 allocs/op`）、`web.ClientIP`、`dbx.NewUUIDv7` |
| **4. 模糊测试（Fuzz）** | `go test -fuzz=... -fuzztime=10s` | Go 原生 `testing.F`，验证任意畸形外部字节**永不 panic / 越界** | 文件名规范化、`desensitize` `[]rune` 切片、`dbx` 游标 Base64URL 解码、API 签名规范化、`excel` 公式清洗、`web` `READ` JSON 分页解析、`X-Forwarded-For` 解析 |
| **5. 真实依赖集成测试** | `go test -tags=integration -race ./...` | 真实 Redis / Redis Cluster（实测同槽无 `CROSSSLOT`）、MySQL/PostgreSQL、MinIO | 发行前与专项环境验证，与日常离线单测完全解耦 |

### 3.2 覆盖率与资源泄漏门禁
- **覆盖率下限**：
  - 核心安全/并发包（`token`、`protection`、`datascope`、`encrypt`、`captcha`、`web`）：语句覆盖率 **≥ 85%**；
  - 全库整体平均语句覆盖率：**≥ 80%**。
- **goroutine 泄漏检测**：所有持有后台协程或长连接的包（`push`、`notify`、`file/s3store`、`protection` Watchdog）在测试中接入 `go.uber.org/goleak`（`goleak.VerifyTestMain(m)` 或测试收尾校验），确保 `Close(ctx)` 后无残留 goroutine。

### 3.3 一键校验与 CI 门禁流水线

本地 `scripts/check.ps1` / `Makefile` 与 CI（`.github/workflows/ci.yml`）执行同一套固定步骤：

1. **编码检查**：确认变更文件无 UTF-8 BOM；
2. **格式检查**：`gofmt -l .` 必须为空；
3. **静态检查**：`go vet ./...` + `golangci-lint run`；
4. **核心依赖隔离检查**：验证非 `adapter/goadmin/` 包零 `import github.com/go-admin-team/go-admin-core/v2`；
5. **离线并发单测与覆盖率**：`go test -race -coverprofile=coverage.out ./...`；
6. **Fuzz 冒烟**：关键 Fuzz 目标短时执行验证；
7. **热路径基准**：检查 `desensitize` 无 tag 快路径分配预算；
8. **双平台零 CGO 构建**：分别以 `GOOS=linux` 与 `GOOS=windows`、`CGO_ENABLED=0 go build ./...` 验证。

---

## 四、AI 开发防翻车铁律（防“假测试”与常见反模式）

### 4.1 严禁出现的 6 种 AI 测试反模式
1. **禁止只测 happy path**：安全与权限类函数必须至少包含等量的负向拒绝用例（Fail-Closed）。
2. **禁止删除、注释或 `t.Skip` 失败测试**来“凑绿色构建”。
3. **禁止 Mock 掉被测核心逻辑**：例如测 `token.Refresh` 或 `protection.RateLimit` 时直接 Mock 返回成功，**必须真实跑通 `miniredis` Lua 脚本**。
4. **禁止无断言测试**：仅检查“没 panic”或“没报错”不算有效测试，必须断言精确状态码、返回值、Redis Key/TTL 与副作用。
5. **禁止用 `time.Sleep` 写脆弱异步/过期测试**：时间推进统一通过注入可控时钟 `Clock func() time.Time`、Redis 用 `miniredis.FastForward(d)`、并发协调使用 channel 同步。
6. **禁止测试间共享可变状态**：每个用例独立新建 `miniredis.RunT(t)` / 独立 SQLite 实例，保证 `go test -shuffle=on` 与并发执行均稳定通过。

### 4.2 每个子包完成后的强制自检清单
- [ ] 是否包含清晰的 `doc.go`，所有导出符号 GoDoc 首句以符号名开头且注明并发安全性？
- [ ] Lua 脚本是否覆盖了**全部 5 类分支**（成功、重放/幂等命中、过期/不存在、并发竞争、非法入参）？
- [ ] 是否包含边界值表驱动测试（空串、`0`、负数、超大数、中文多字节、Emoji、畸形格式）？
- [ ] 是否包含 Fail-Closed 负向测试（缺上下文、错归属、未注入 SPI、Redis 错误）？
- [ ] `go test -race ./...` 是否零警告通过且覆盖率达标？
- [ ] 若包含后台协程/连接，是否验证了 `Close(ctx)` 优雅退出且 `goleak` 零泄漏？
