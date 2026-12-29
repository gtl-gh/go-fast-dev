# 功能清单与边界划分

> 本文档明确 `go-admin-core/v2 v2.11.0` 的处置边界、`go-fast-dev` 拟开发的全部增强模块、明确不复刻的能力以及业务层（`业务后端项目`）同步补齐清单。

---

## 一、`go-admin-core/v2 v2.11.0` 全量包处置矩阵

### 1.1 体量基准

对本地模块缓存 `github.com/go-admin-team/go-admin-core/v2@v2.11.0` 实测统计：
- **非测试源码**：**170 个 `.go` 文件，约 19,396 行**
- **全量源码（含测试与基准）**：**285 个 `.go` 文件，约 34,218 行**（测试占比约 43%）

### 1.2 Go 依赖裁剪机制说明

`go-admin-core/v2` 为单 `go.mod` 模块，无需像 Maven 那样编写 `<exclusion>` 剔除子模块：
- **编译与运行层面**：Go 按包编译，只要业务代码与 `go-fast-dev` 不 `import` 某个子包，该子包不会进入最终二进制，也不会执行任何 `init()`。
- **依赖图层面**：Go 1.17+ 启用 **Module Graph Pruning**，执行 `go mod tidy` 后只有实际 `import` 路径可达的第三方依赖会参与编译构建（如 `go-qrcode`、`freetype` 等未使用子包依赖不会拖累产物）。

### 1.3 全量包处置表

| 处置策略 | `go-admin-core/v2` 包路径 | 职责摘要 | 决策说明 |
| --- | --- | --- | --- |
| **直接引用（原样保留）** | `logger/`、`logger/writer/` | 异步日志、采样日志、PII 脱敏、Logrus/Zap 适配、文件切割 | 性能指标优秀且零数据竞争，比 Java 侧更轻量，直接复用 |
| **直接引用（原样保留）** | `config/`（含 `encoder/`、`loader/`、`reader/`、`source/`） | 多源配置加载与文件/内存热监听 | 直接复用 |
| **直接引用（原样保留）** | `sdk/config/` | 应用/数据库/JWT/日志/Redis 配置与 `RegisterExtend[T]` | 直接复用；增强包通过 `config.RegisterExtend[T]` 挂载独立配置段 |
| **直接引用（原样保留）** | `sdk/runtime/` | 全局运行时容器（DB、Casbin、Cron、Cache、Queue、Middleware） | 直接复用 |
| **直接引用（原样保留）** | `sdk/bootstrap/`、`sdk/service/` | 启动编排与基础 Service 结构体 | 直接复用 |
| **直接引用（原样保留）** | `casbin/` | Casbin v3 + GORM 适配器封装 | 继续承担 API 级 RBAC 权限校验 |
| **直接引用（原样保留）** | `storage/`、`storage/cache/`、`storage/queue/`、`storage/redis/` | 内存/Redis 基础 KV 缓存、内存/Redis Streams 异步队列 | 基础缓存与异步队列继续复用；高级 Redis 操作（Lua/PubSub/分布式锁/SCAN+UNLINK）由 `go-fast-dev` 直接消费 `*goredis.Client` 实现 |
| **直接引用（原样保留）** | `sdk/pkg/`、`sdk/pkg/cronjob/`、`sdk/pkg/table/`、`sdk/pkg/utils/` | 通用工具、本地定时任务包装 | 直接复用 |
| **直接引用（原样保留）** | `sdk/contract/models/`、`sdk/contract/dto/`、`sdk/contract/app/`、`sdk/contract/migration/`、`sdk/contract/seed/` | 与 `业务后端项目` 绑定的模型/DTO/迁移/种子契约 | 直接复用，保持与现有业务仓兼容 |
| **直接引用（原样保留）** | `server/`、`server/listener/` | HTTP Server 启动与监听封装 | 按需直接复用 |
| **直接引用（原样保留）** | `tools/search/`、`tools/database/`、`tools/gorm/gormlog/`、`tools/transfer/` | GORM Search Tag 查询构建、DB 配置辅助、GORM 日志适配 | 直接复用（如需增强 SQL 脱敏/慢日志开关，可改用 `dbx/` 日志器） |
| **桥接/增强替代** | `jwtauth/`、`jwtauth/user/` | 原生无状态单 JWT 中间件与 Claims 读取工具 | 保留其上下文契约（`jwtauth.JwtPayloadKey`、`IdentityKey`、`"JWT_TOKEN"`）；由 `go-fast-dev/token` 实现双令牌 + Redis 会话，通过 `adapter/goadmin` 桥接写入 |
| **桥接/增强替代** | `sdk/contract/actions/` | 单角色 `DataPermission` 中间件与 GORM Scope | 保留存量老模块兼容；新/改造模块渐进切换至 `go-fast-dev/datascope`（支持多角色并集、强类型缓存、`IgnoreCtx`） |
| **桥接/增强替代** | `sdk/api/`、`response/` | Gin API 基类与标准响应模型 | 由 `adapter/goadmin` 嵌入 `api.Api` 扩展统一 `AppError` 错误映射与 `desensitize` 响应脱敏输出 |
| **桥接/增强替代** | `errors/` | 旧式 RPC JSON 错误结构（含 `.pb.go`），不支持 `errors.Is/As` | 新代码统一使用 `go-fast-dev/errx.AppError` |
| **排除/不引入** | `captcha/` | 传统字符/算术图形验证码（`base64Captcha`） | 易被 OCR/视觉模型秒破，且 `SetStore` 无并发保护；全面由 `go-fast-dev/captcha`（OTP + 风控 + 动态 PoW）+ `captcha/behavior`（`go-captcha/v2`）替代 |
| **排除/不引入** | `tools/poster/` | 海报合成生成（拖入图片/字体依赖） | 业务不需要，禁止 `import` |
| **排除/不引入** | `tools/coreupgrade/` | `go-admin-core` 自身版本迁移 CLI | 与运行期无关，禁止 `import` |
| **排除/不引入** | `tools/utils/excel.go` | 简易 Excel 工具 | 由 `go-fast-dev/excel`（流式 + 防公式注入 + 字典缓存）替代 |
| **排除/不引入** | `tools/utils/grpc_header.go`、`tools/language/` | gRPC 头与语言解析辅助 | 当前单体/模块化后端未启用，按需忽略 |
| **排除/不引入** | `response/antd/` | Ant Design 专用响应格式 | 项目前端非 Antd Pro 契约，禁止 `import` |
| **排除/不引入** | `sdk/pkg/ws/` | 简易 WebSocket 封装 | 实时推送统一走 `go-fast-dev/push`（SSE + Redis Pub/Sub） |
| **排除/不引入** | `observe/audit/` | 轻量内存调试日志流接口 | 当前审计走 `sys_opera_log` + 队列异步落库，禁止 `import` |
| **排除/不引入** | `storage/cachetest/` | 仅 `go-admin-core` 自身存储契约测试 | 测试工具包，业务不 `import` |

---

## 二、`go-fast-dev` 拟开发功能清单（11 大核心模块 + 1 个桥接层）

| 编号 | Go 包路径 | 优先级 | 参考来源（Java） | 核心职责与能力清单 |
| --- | --- | --- | --- | --- |
| 0 | `adapter/goadmin/` | **P0** | `go-admin-core/v2` | **唯一**直接依赖 `go-admin-core/v2` 的薄桥接层：1. 双令牌认证结果回写 `jwtauth.JwtPayloadKey`（精确 `jwtauth.MapClaims` + 双写大小写键名）与 `"JWT_TOKEN"`；2. 基于 `config.RegisterExtend[T]` 注册增强模块热重载配置；3. 复用 `RedisOptions.Client(ctx)` 获取共享 `*goredis.Client`；4. 嵌入 `api.Api` 提供统一响应/错误处理辅助方法 |
| 1 | `token/` | **P0** | `legacy-fast-dev-security` + `legacy-monomer/.../TokenService` + **RuoYi 6.X `satoken`/`security`/`IAuthStrategy`** | 双令牌（Access + Refresh）签发/鉴权/静默续期/原子刷新轮换与重用检测；**3-Key 同槽 Redis 模型（`{u:uid}` Hash Tag，100% 兼容 Cluster，普通认证仅 1 RTT）**；**`IdleTimeout`（滑动空闲超时）+ `RefreshExpireAt` 双轨控制**；**`RevokeReason` 细分下线原因码**（`REPLACED`/`KICKED`/`PWD_CHANGED`/`CLIENT_DISABLED`/`REUSE_DETECTED`）；**`ClientPolicyProvider` SPI**（实时短缓存校验启用状态、`AllowedPaths`、`IPWhitelist`）；在线查询、归属校验踢出、强退、改密全踢；**`LoginGuard` 防爆破高阶模板**（Lua 原子计数 + 大小写归一化 + 统一模糊报错） |
| 2 | `web/` | **P0** | `legacy-fast-dev-web/anonymous` + `web/api` + `web/apilog` + `ServletUtils` + **RuoYi 6.X `ruoyi-common-log`** | 合并原 `clientip`/`bodyguard`/`anonymous` 为单一内聚包（共享上下文键，零碎片）：1. **可信 IP**：`net/netip` CIDR 白名单从右向左解析 `X-Forwarded-For`（零 DNS 阻塞、覆盖 IPv6 `fc00::/7`）；2. **声明式 `(Method, RoutePattern)` 匿名路由分级**（`STATIC`/`READ`/`STANDARD`/`LOGIN`/`SEND_CODE`），置于 `BodyLimit` 之前；3. **按路由上限 `http.MaxBytesReader`**（普通路由零 Body 缓冲，直返 `413`）+ 仅对需签名/分页检测路由按需缓冲；4. **`READ` 级强制闭区间 `[1, maxPageSize]`**（Query + 仅 `READ` 路由 JSON Body `UseNumber()`）；5. **防 CRLF 访问日志**（零 Body 读取，JSON 解析失败绝不原文回退）；6. **声明式操作日志中间件与 `OperLogEvent` 异步契约**（仅挂载写/关键管理路由，Query+Body 双采集、响应体默认不记且开启必脱敏、敏感键替换为 `[REDACTED]`、`[]rune` 截断、身份/IP/ClientID 强制取可信上下文） |
| 3 | `protection/` | **P0** | `legacy-fast-dev-protection` | **限流**：Redis Lua GCRA 原子限流（IP/User/自定义维度，强制 `burst >= 1` 与 `PX` 毫秒 TTL，支持 `FailClosed`/`FailOpen`/`FallbackLocal`）；**幂等**：**正常成功路径 1 RTT（单次 `SET NX PX` 到期自动释放）**，仅异常需重试时执行 Owner Token Lua 条件删除 + 可选 Watchdog；**API 签名**：HMAC-SHA256 全要素规范化 + 先验签后占 Nonce；**分布式锁**：Owner Token + 可选 Watchdog |
| 4 | `file/`（含隔离依赖 `file/s3store/`） | **P0** | `legacy-fast-dev-file` + `legacy-monomer/.../chunk` + **RuoYi 6.X `ruoyi-common-oss`** | **统一 S3 协议驱动（独立子包 `file/s3store/` 隔离 `aws-sdk-go-v2`，可替代业务仓原有 3 套云 SDK）**：显式 `Checksum: WHEN_REQUIRED` 与 `ForcePathStyle`，辅以本地驱动；**动态多配置 `ClientRegistry`**（`atomic.Pointer` + `singleflight` + Pub/Sub 跨节点失效 + 旧客户端平滑 drain）；**公私桶 `AccessPolicy`（默认 `PRIVATE`）**、自定义域名无桶名预签名（`aws/signer/v4.PresignHTTP`）、**S3 Presigned POST Policy 锁定直传**、`Access-Control-Expose-Headers: Content-Disposition`；**流式分片编排**（创建即 `UPLOADING` 去冗余 `INIT`、联合主键分片表 + CAS + 归属鉴权 + 合并后 SHA-256 核验与安全检查）；**4 项高 ROI 核心文件安全防线**（① `UUIDv7 + 白名单后缀` 重命名；② 大小硬上限 + 前 4KB 魔数校验含 OOXML `[Content_Types].xml`；③ 压缩包/OOXML 有界防 ZipBomb & ZipSlip；④ 预览/下载头沙箱隔离 + 禁内联 `html`/`svg`） |
| 5 | `encrypt/` | **P0** | `legacy-fast-dev-encrypt` + **RuoYi 6.X `IEncryptor` 抽象** | 多版本密钥环 + HKDF-SHA256 派生 + AES-256-GCM 字段级加密；高辨识度信封格式 `ENC$<keyID>$<b64url>` + AAD 绑定表/列上下文；显式 `AllowPlaintextFallback` 迁移开关；**GORM 原生 `schema.SerializerInterface`（`gorm:"serializer:enc"`，字段保持普通 `string`，精准取 `Table`/`DBName` 构造 AAD）**；可搜索盲索引（`HMAC-SHA256` 写入 `*_hash` 索引列）；**保留零外部依赖的 `CipherSuite` 可插拔接口**（国密按需外部实现，不在底座预置 `encrypt/gm` 子包） |
| 6 | `desensitize/` | **P0** | `legacy-fast-dev-web/desensitize` + **RuoYi 6.X `ruoyi-common-sensitive`** | 基于 Struct Tag（`desensitize:"mobile\|id_card\|name\|email\|bank_card\|password\|fixed_phone\|car_license\|fixed_mask\|secret\|clear\|ipv4\|ipv6\|slider:p,s,perm=...,role=..."`）与 `reflect.Type` 元数据缓存；**`hasDesensitizeTag` `O(1)` 零分配快路径（无脱敏字段 DTO 原样直出）**；**Copy-on-Write 按需拷贝（跳过 `time.Time`/`json.Marshaler`/`encoding.TextMarshaler` 叶子防丢值）**；**字段级按角色/权限动态豁免 + `ExemptChecker` SPI**（严格 **Fail-Closed**，`password`/`secret`/`clear` 强制不可豁免，底座不硬编码超管免脱敏）；接口级 `WithIgnore(ctx)`；`[]rune` Unicode 安全切片；RE2 安全的日志脱敏工具 `MaskLog` |
| 7 | `datascope/` | **P1** | `legacy-fast-dev-mybatis/datascope` + `legacy-monomer` + **RuoYi 6.X `PlusDataPermissionHandler`** | **懒加载机制（Lazy Load，仅首次调用 `ReadScope`/`WriteScope` 时查 Redis 并缓存到请求 `ctx`，非数据权限接口 0 RTT）**；**6 种标准策略**（ALL/CUSTOM/DEPT/DEPT_AND_CHILD/SELF/**`DEPT_AND_CHILD_OR_SELF`**）+ 自定义策略注册表；**兼容单/多角色**：传入 `DataPermissionAccess` 时按权限收敛角色子集，未传入时使用用户生效角色列表（空列表一律 Fail-Closed `1 = 0`）；**显式 GORM `Scopes`：`ReadScope` / `WriteScope`（覆盖 `SELECT`/`UPDATE`/`DELETE`，零脆弱 AST 重写）**；强类型 Struct JSON 缓存至 Redis；联动 `dbx.AfterCommit` 精准失效（含旧/新祖先部门链）；不可变 `context.Context` 可嵌套 `WithIgnoreDataScope(ctx)`；标识符正则校验 |
| 8 | `push/` | **P1** | `legacy-fast-dev-push` + `legacy-monomer/.../sse` + **RuoYi 6.X `PushPayloadDTO`** | **统一标准消息体 `PushMessage`**（`MessageID`/`Type`/`Source`/`Message`/`Data`/`Path`/`Timestamp`）与可插拔 **`Transport` 抽象接口**；基于 `connID`（UUID v7）的 SSE `Hub`（多标签页/多设备并存）；`MaxConnsPerUser` 与 `MaxTotalConns` 连接上限；每连接有界 `sendCh` + 独立 `writeLoop` 隔离慢消费者与串行写心跳；`POST /sse/ticket` 一次性短时 Ticket（Redis `GETDEL`）；Redis Pub/Sub 跨实例广播；Nginx `X-Accel-Buffering: no`；**SSE 客户端主动断开 Debug 级降噪**；优雅关闭 |
| 9 | `excel/` | **P1** | `legacy-fast-dev-excel` + **RuoYi 6.X `ruoyi-common-excel`** | 基于 `excelize/v2` 的 **双模式设计**：**① 大数据流式模式**（`StreamWriter` + 分页回调、`Rows` 流式读入，专注高性能与公式防护，不做 `MergeBy`）；**② 常规报表模式**（有行数上限如 ≤20,000 行，支持 `MergeBy` 依赖字段合并、必填表头高亮/批注、单隐藏 Sheet 单条范围规则二级级联下拉 `=INDIRECT(...)`）；**简单模板填充**（收口为单对象变量 + 单列表纵向填充，`fs.FS` 安全加载 + 公式防护）；动态列裁剪（`IncludeFields`/`ExcludeFields`）；流式分页 ZIP 导出；文件体积/解压预算/最大行数上限；`SanitizeExcelFormula`；全局单例 `validator.New()`；请求级 `DictCache` 消 N+1；多值/树形字典互转；大整数文本/数值双兼容；结构化错误返回（禁拼 `<br/>`）；RFC 5987 文件名编码 |
| 10 | `errx/`、`xss/`、`notify/` | **P1** | `legacy-fast-dev-common/exception`、`web/xss`、`mail`/`sms` + **RuoYi 6.X `MailBuilder`/`SmsExceptionHandler`** | **`errx/`**：不可变 `AppError`（含 `Unwrap()` 原因链）与 Fail-Closed Gin 错误映射；**`xss/`**（隔离依赖 `bluemonday`）：语义层富文本 HTML 清洗（反序列化后显式调用）；**`notify/`**：**纯标准库 `net/smtp` + `crypto/tls` + `mime/multipart` 实现 `MailSender`（零第三方邮件库）**，吸纳 `MailBuilder` 流畅选项（`Cc`/`Bcc`、附件、CID 内嵌图、按次覆盖账号），严守 CRLF 防护、`html/template`、默认超时、有界异步队列；`SmsSender` SPI（默认 `LoggingSmsSender`）+ 统一对外错误脱敏；**`notify/secbaseline`**：启动期生产安全基线校验（含**拦截 `AllowCredentials=true` 与 `AllowedOrigins=["*"]` CORS 配置**） |
| 11 | `captcha/`（含隔离依赖 `captcha/behavior/`）、`redisx/` | **P1** | `legacy-fast-dev-captcha`、`legacy-fast-dev-redis` + **RuoYi 6.X `KeyPrefix`/`SequenceUtils`** + **`wenlng/go-captcha/v2`** | **`captcha/`（零新增外部依赖）**：① **短信/邮箱 OTP**（`crypto/rand` + Redis Lua 原子“比对/成功即删/错码计数达限再删” + `POST` + 归一化）；② **轻量异常行为风控 `RiskAssessor`**（账号失败次数 + 同 IP 有界 Set ≤16 账号撞库检测 + 敏感入口分级 → `Low`/`Medium`/`High`）；③ **动态难度自托管 ALTCHA PoW**（纯 Go SHA-256 + HMAC，先验后 Redis `SET NX` 防重放，按风险动态提难）；④ **统一 `HumanVerifier` SPI**；**`captcha/behavior/`（独立叶子包隔离 `wenlng/go-captcha/v2`，适配 Vue PC + UniApp）**：点选/滑块行为验证，单例预加载资源、Redis Lua 一次性消费（错 3 次作废）、**服务端 `issued_at` 硬耗时下限（≥250ms）+ 前端轨迹方差校验**、发图接口挂匿名 IP 限流防绘图 CPU 滥用；**`redisx/`**：Cluster 安全流式 `SCAN` + 分批 `UNLINK`（`ForEachMaster`）、强校验 TTL > 0 的缓存 Spec、带 `unsubscribe` 句柄的 Pub/Sub、**可选全局 `KeyPrefix` 隔离**、**`SetKeepTTL`**、**自愈式单条 Lua 原子单据发号器 `NextSequence`（`TTL < 0` 设过期）** |
| 12 | `dbx/` | **P1** | `legacy-fast-dev-mybatis` + **RuoYi 6.X `SqlLogInterceptor`/`PageQuery`** | 强制主键 Tie-Breaker 的行值游标分页（`(sort_col, id) < (?, ?)`，**Base64URL JSON 不透明游标 + 严格类型校验 + 强白名单列名**）；**分页上限强约束 + 排序列白名单映射（`AllowedSortCols`）**；**RFC 9562 Section 6.2 单调 UUID v7 生成器**（12-bit 序列号抗时钟回拨 + `crypto/rand` 播种 `ChaCha8`）；**`dbx.Transaction` + `dbx.AfterCommit(ctx, fn)` 极简事务后钩子**；开发态脱敏截断 SQL 日志（**`IgnoreTables` 先剥离单引号字面量再正则匹配**）；基于 `ctx` + GORM 原生 `db.Unscoped()` 软删除忽略；**参数化跨库 `FindInSet`** |
| 13 | `treex/` | **P1** | **RuoYi 6.X `TreeBuildUtils`** | 零反射纯泛型树构建工具：`Build`、`BuildMultiRoot`（适配 `datascope` 裁剪后断根子树）、`LeafNodes`、`BuildPathMap`（支撑 `excel/` 树形字典 `"根/子/叶" -> Node`）；**内置 `visited` 环检测与最大深度保护**，保证返回空切片而非 `nil` |

---

## 三、明确不复刻的功能及 Go 侧替代实践

| 原项目模块 | 不复刻原因 | Go 侧推荐替代实践 |
| --- | --- | --- |
| `legacy-fast-dev-translation` + `legacy-fast-dev-web/enhance`（全局 JSON 序列化自动翻译） | Java 依赖 Jackson 注解与切面自动把 `deptId` 翻译成 `deptName`；在 Go 中用反射二次处理 JSON 性能差、隐蔽性高、难排查 | 借鉴 RuoYi 三阶段（`collect -> prepare -> render`）思想，编写**显式泛型批量回填函数**（如 `FillByIDs[T, K, V]`），单次 `IN` 查询零 N+1 |
| `MapStruct` / `MPJLambdaWrapperX` / `TransmittableThreadLocal` / `BaseMapperPlus` | 属于 Java 生态特定补丁（消除 Getter/Setter 样板、弥补缺少原生异步上下文传递） | Go 原生 `context.Context` 显式透传请求上下文 + GORM Scope + 显式 DTO 转换函数 |
| `XssFilter` / `HTMLFilter` / `RepeatedlyRequestWrapper` / `XssValidator`（原始 JSON 正则清洗） | 必然被 JSON `\u003cscript\u003e` 绕过，无上限缓冲致 OOM，误伤合法比较表达式与破坏 JSON 语义 | API 默认 `application/json` + `nosniff` + Go `encoding/json` 默认转义；富文本字段反序列化后按需调用 `xss.SanitizeHTML`（`bluemonday`） |
| `Snail Job` 外部分布式调度中心 | 需额外部署运维一套 Java 服务端；当前项目已有 `robfig/cron` 与 `app/jobs` | 本地 Cron + `protection` 提供的 Redis 分布式锁防多副本重复执行 |
| RuoYi 6.X 垂直/重中间件（`ai`、`mcp`、`mqtt`、`liteflow`、`elasticsearch`、`doc` 运行期模块、`workflow`、`gen`） | 垂直领域绑定、重中间件依赖或开发态生成器（绝不可进入生产运行期暴露表元数据） | 按需在业务侧独立服务或模块接入；仅借鉴 `doc` 将权限元数据透出到 OpenAPI 的思路用于离线脚本 |
| RuoYi 6.X `satoken` 本地无广播 Caffeine 缓存 / `AllUrlHandler` / `CaffeineCacheDecorator` / 多态反序列化 | 集群踢人/失效延迟不一致、`KEYS *` 阻塞、收集式路由鉴权逃逸、多态反序列化 RCE 风险 | 坚持 `token/` Redis Lua 单一权威模型、显式 `(Method, RoutePattern)` 路由策略及 Go 强类型 JSON 序列化 |
| RuoYi 6.X `SqlUtil` 黑名单 / `BigNumberSerializer` 与雪花 ID 序列化 / JustAuth 20+ 平台重封装 / 移动端原生推送（APNs/FCM） | 黑名单防注入可绕过；**新业务主键统一使用 RFC 9562 单调 UUID v7（天然 JSON `string`，抗时钟回拨）**，存量 `go-admin` 系统表自增 `int` 远小于 `2^53`，无需雪花 ID 及大整数序列化兼容层；20+ 小众平台 SDK 与厂商推送通道过重 | 参数化查询 + 标识符白名单；主键统一 UUID v7（`dbx/`）；未来确有社交登录需求时再按标准 OIDC 独立接入；移动端离线推送放业务侧独立扩展 |
| RuoYi 6.X 复杂多表动态 Excel 模板引擎（`MULTI_LIST`） | 在 `excelize/v2` 中动态插入多区域列表并同步维护公式/样式移位极易出错且维护成本高 | `excel/` 模板填充收口为**单对象变量 + 单列表纵向填充**；多表格报表改用多 Sheet 分别写出 |
| `apicrypto` 应用层混合传输加密 | HTTPS/TLS 1.3 已提供传输加密与完整性，应用层再套非对称+对称信封徒增 CPU 与 Body 缓冲开销 | 仅在政企密评明确强制要求时另建独立扩展（参考 `02` 文档 `RYP-ENC-01~03` 红线） |
| `oauth` 第三方社交登录 / `encrypt/gm` 国密实现 / `ip2region` 离线 IP 库 | 当前业务尚未启用社交登录与国密，提前建包会拉入 `x/oauth2`、国密库及 `.xdb` 维护负担 | 底座仅保留零依赖 `encrypt.CipherSuite` 接口，有实际业务需求时按需独立挂载 |
| 全量上传图片强制重编码/EXIF 剥离 / 全文件 Polyglot 滑窗扫 / `ConfigFileDetector` / PDF 压缩流解析 / 全量 OOXML XXE 解压扫 | 10MB JPEG 解码重编码瞬时占 ~48MB 堆+高 CPU 且损画质/动图；Go `encoding/xml` 原生免疫 XXE；独立桶与沙箱头已兜底 | 直接不做，统一收口为 `file/` 的 **4 项高 ROI 核心防线** |
| 传统字符/算术图形验证码（`base64Captcha`/`Kaptcha`）及第三方云风控（Cloudflare Turnstile / 阿里云 / 腾讯云行为验证） | 传统图形码易被 OCR/多模态视觉模型秒破，仅拦截真实用户；项目要求纯自托管、不绑外部云风控厂商 | 统一采用 **`captcha/`（OTP + `RiskAssessor` 轻量风控 + 动态难度 ALTCHA PoW）+ `captcha/behavior/`（`go-captcha/v2` 点选/滑块 + 耗时/轨迹校验）** |

---

## 四、配套业务层（`业务后端项目`）同步补齐清单

以下能力属于**业务模型与接口层**，不放入 `go-fast-dev` 底座，后续在 `业务后端项目/app/` 中按需补齐：

1. **双端 API 边界规范与增强 `sys_client`**：参考 `legacy-monomer/backend/docs/api-boundary.md`，隔离 PC 管理端（`/server`）与移动端认证薄壳（`/app`）；`sys_client` 表落地 `idle_timeout`、`access_paths`、`ip_whitelist`、`grant_types`（**精确集合匹配，严禁子串 `contains`**）、`status` 字段（配合 30~60s 短缓存及变更主动驱逐）；`client_secret` **禁止在列表或 Excel 导出中明文返回**（加密存储或强制掩码）。
2. **认证策略模式**：吸收 RuoYi 6.X `IAuthStrategy` 理念，落地 `map[GrantType]AuthStrategy` 策略注册表，使用 `errgroup.Group` 并发组装登录权限上下文，登录成功审计与在线状态更新走事件/队列异步解耦（严禁组级/控制器级全局匿名豁免）。
3. **在线用户监控与强退**：对接 `token/` 的 `ListSessions` 与 `AdminKickSession`（含改密/禁用账号/禁用客户端联动 `KickAllSessions`）。
4. **通知公告（已读表）+ 站内消息 + 未读角标**：`sys_notice_read`、`sys_message` 及消息盒子合并查询，对接 `push/` SSE + Redis Pub/Sub。
5. **树形字典与字典合法性校验**：`sys_tree_dict_type` / `sys_tree_dict_data` 及其缓存，对接 `excel/` 树形字典转换器与 `treex/`；多值字典校验必须拆分逐项全量验证。
6. **文件中心元数据、动态 OSS 配置与分片会话表**：落地 `sys_oss_config`（`secretKey` 加密存储、`AfterCommit` + Pub/Sub 跨节点刷缓存、列表视图对私有桶动态签发临时 URL）、`upload_session` + `upload_session_part` 及文件业务表，对接 `file/`。
7. **日志按天保留定时裁剪与异步落库**：参考 `legacy-monomer/backend/docs/log-retention.md`，消费 `OperLogEvent` 异步写入 `sys_opera_log` / `sys_login_log`；通过本地 Cron + 分布式锁按保留天数（默认 90 天）物理清理。
