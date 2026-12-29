# go-fast-dev

> 面向 `github.com/go-admin-team/go-admin-core/v2` 的独立外挂增强底座（Go 版 `legacy-fast-dev`）。  
> 采用 **“保留官方 `go-admin-core/v2` 不动 + 独立增强包组合/桥接”** 的架构模式（类似 `mybatis-plus` + `mybatis-plus-join`），避免 Fork 修改上游源码导致的升级冲突。

---

## 一、项目定位与核心架构原则

1. **零侵入上游**：不 Fork、不直接修改 `go-admin-core/v2` 源码；后续官方发布安全修复或版本升级时，只需正常 `go get -u`。
2. **核心与框架解耦**：
   - 除薄桥接层 `adapter/goadmin/` 外，其余核心子包**禁止直接 `import github.com/go-admin-team/go-admin-core/v2`**。
   - 核心子包仅依赖 Go 标准库与主流组件（`gin`、`gorm`、`go-redis/v9`、`golang-jwt/jwt/v5`、`excelize/v2`、`bluemonday` 等），未来纯 Gin + GORM 项目也可直接复用。
3. **主依赖版本对齐**：核心第三方库主版本与 `go-admin-core/v2 v2.11.0` 保持完全一致（`gin v1`、`gorm v1`、`go-redis/v9`、`golang-jwt/jwt/v5`、`excelize/v2`），杜绝依赖分裂。
4. **复用 `go-admin-core/v2` 原生扩展口**（均位于 `adapter/goadmin/` 内）：
   - `sdk/config.RegisterExtend[T](key)`：基于 `atomic.Pointer[T]` 无锁热重载 YAML `extend:` 配置节点。
   - `sdk/config.RedisOptions.Client(ctx)`：与 `go-admin-core` 的缓存/队列共享同一个 `*goredis.Client` 连接池。
   - `jwtauth.JwtPayloadKey` / `jwtauth.IdentityKey` / `"JWT_TOKEN"`：鉴权桥接写入精确类型，无缝兼容现有 `jwtauth/user` 与 Casbin 权限体系。
5. **按包按需引入**：借助 Go 按包编译与 Go 1.17+ Module Graph Pruning 依赖图裁剪机制，未 `import` 的子包（及其重依赖）既不会编译进二进制，也不会执行 `init()`。
6. **纯 Go 零 CGO & 主键统一 UUID v7**：全部模块坚持 100% 纯 Go 实现（无 CGO / 外部 C 依赖，跨平台构建简单）；新业务主键统一使用 RFC 9562 单调 **UUID v7**（天然 JSON `string` 且抗时钟回拨），不引入雪花 ID 与其 JS 大整数序列化兼容层。
7. **性能优先与最小依赖（拒绝过度防御）**：热路径最小化 Redis RTT 与反射开销（普通路由零 Body 缓冲、认证 1 RTT、成功幂等 1 RTT、DataScope 懒加载、无脱敏字段 DTO 零拷贝直出）；不引入多余第三方库，新增外部依赖仅限按需隔离的 3 个叶子包。
8. **不原样照搬历史实现**：本项目的每一项复刻功能均已对参考项目（`legacy-fast-dev`、`legacy-monomer/backend`、`RuoYi-Vue-Plus-6.X`）与 `go-admin-core/v2` 做过源码级安全与并发审计，所有已知漏洞均在新设计中闭环修复。

---

## 二、目录结构蓝图

```text
go-fast-dev/                     # 独立 Git 仓库，建议 module: github.com/gtl-gh/go-fast-dev
├── .editorconfig                # 统一 UTF-8 无 BOM、LF 换行、Go Tab / YAML 2 空格
├── .gitignore                   # 忽略 go.work / go.work.sum / .idea / coverage / .env
├── .golangci.yml                # Lint 门禁（errcheck/govet/staticcheck/bodyclose/sqlclosecheck/gosec）
├── .github/workflows/ci.yml     # CI：Linux + Windows 双平台无 CGO 构建与 go test -race
├── AGENTS.md                    # 仓库 AI 协作铁律（禁核心包引 core、零 CGO、同槽 Lua、UTF-8）
├── CHANGELOG.md                 # 语义化版本变更与破坏性改动记录
├── LICENSE                      # 授权与版权声明
├── Makefile                     # 或 scripts/check.ps1：统一 test -race / vet / lint / bench
├── go.mod                       # 核心主版本对齐 go-admin-core/v2 v2.11.0
├── README.md                    # 项目总览与快速入口
├── docs/                        # 规划、审计、设计与测试规范文档
│   ├── 01-feature-inventory-and-boundary.md
│   ├── 02-legacy-vulnerability-audit.md
│   ├── 03-module-design-and-implementation.md
│   └── 04-coding-standards-and-testing.md
├── internal/
│   └── testutil/                # 测试底座（miniredis + 内存 SQLite 离线单测辅助）
├── migrations/                  # 底座约定表参考 DDL（如 upload_session / upload_session_part）
├── examples/                    # 最小接入示例（examples/goadmin、examples/gin）
├── errx/                        # [P1] 结构化 AppError + Fail-Closed 错误映射
├── web/                         # [P0] 可信代理 IP + MaxBytesReader + 按需 Body 缓存 + 访问/操作日志 + 匿名分级
├── token/                       # [P0] 双令牌 + 3-Key 同槽 Redis Lua（1 RTT 鉴权）+ 空闲超时 + 客户端策略 + LoginGuard
├── protection/                  # [P0] GCRA 限流 / 1-RTT Owner-Token 幂等 / HMAC-SHA256 签名 / 分布式锁
├── file/                        # [P0] 流式分片编排 + 4 项高 ROI 文件安全防线 + 本地存储驱动
│   └── s3store/                 # [P0 隔离依赖] AWS SDK v2 统一 S3 + 热切换 + 预签名
├── encrypt/                     # [P0] AES-256-GCM 密钥环 + HKDF + CipherSuite 接口 + GORM serializer:enc + 盲索引
├── desensitize/                 # [P0] context.Context + 权限豁免 + O(1) 快路径 CoW 脱敏 + RE2 日志脱敏
├── datascope/                   # [P1] 懒加载 ReadScope/WriteScope + 权限角色收敛 + 6 策略 + 强类型缓存
├── push/                        # [P1] 统一 PushMessage + connID SSE Hub + Ticket 鉴权 + Redis Pub/Sub
├── excel/                       # [P1] 流式/报表双模式 + 单表模板填充 + 二级级联下拉 + MergeBy + 防公式注入
├── captcha/                     # [P1] 短信/邮箱 OTP + 轻量 RiskAssessor + 动态难度 ALTCHA PoW（零外部依赖）
│   └── behavior/                # [P1 隔离依赖] go-captcha/v2 点选/滑块行为验证 + 耗时/轨迹校验
├── redisx/                      # [P1] Cluster 安全 SCAN+UNLINK + KeyPrefix + KeepTTL + 自愈 Lua 单据发号器
├── dbx/                         # [P1] 强制主键游标分页 + 排序白名单 + 单调 UUID v7 + AfterCommit 钩子 + Unscoped
├── treex/                       # [P1] 零反射泛型多根树 + 环检测 + 路径索引
├── xss/                         # [P1 隔离依赖] bluemonday 语义层富文本清洗
├── notify/                      # [P1] 纯标准库 net/smtp 邮件 + SMS SPI + 安全基线校验（含 CORS 拦截）
└── adapter/
    └── goadmin/                 # [P0] 唯一 import go-admin-core/v2 的薄桥接层
```

> 说明：如 `excel/`（依赖 `excelize/v2`）、`file/s3store/`（依赖 `aws-sdk-go-v2`）、`captcha/behavior/`（依赖 `wenlng/go-captcha/v2`）等较重叶子包后续可在稳定期按需拆为子 `go.mod`；每个公开子包应补充简洁的 `doc.go`（职责、并发安全保证与最小用法）；开发联调期保持单仓库多子包结构即可，Go 按包编译与 Module Graph Pruning 会自动裁剪未引用的依赖。

### 第三方依赖清单（最小化）

| 依赖类别 | 包 / 库 | 说明 |
| --- | --- | --- |
| **复用 `go-admin-core/v2` 已有依赖** | `gin`、`gorm`、`go-redis/v9`、`golang-jwt/jwt/v5`、`excelize/v2`、`validator/v10`、`uuid`、`golang.org/x/crypto` | 零新增主版本依赖（不含淘汰的 `base64Captcha`） |
| **纯 Go 标准库实现（零新增依赖）** | `net/http`、`net/netip`、`net/smtp`、`log/slog`、`crypto/tls`、`crypto/sha256`、`crypto/hmac`、`mime/multipart`、`archive/zip`、`regexp` | `web/`、`notify/`、`file/`、`captcha/` 核心（OTP/风控/PoW）及统一日志契约均零三方包 |
| **仅 3 个新增外部依赖（按需隔离）** | `file/s3store`: `aws-sdk-go-v2`；`xss/`: `microcosm-cc/bluemonday`；`captcha/behavior/`: `wenlng/go-captcha/v2` | `aws-sdk-go-v2` 可替代业务仓原有 3 套云 SDK（阿里云/OBS/七牛），**净减 2 套**；`go-captcha/v2` 官方内置 Vue 与 UniApp 组件，纯自托管离线可用 |
| **仅测试期依赖（不进生产构建）** | `miniredis`（纯 Go 内存 Redis，支持 Lua）+ 内存 SQLite（GORM）+ `go.uber.org/goleak`（goroutine 泄漏检测） | 放入 `internal/testutil/`，保证 `go test -race ./...` 离线秒跑；真实 Redis 集群集成测试以 `//go:build integration` 隔离 |

### 热路径性能与资源预算

| 热路径 | Redis RTT | 内存/CPU 开销 | 设计手段 |
| --- | ---: | --- | --- |
| 普通认证 GET 接口（无 DataScope） | **1 RTT** | 零 Body 缓冲、零反射拷贝 | 单 Key `auth:{u:uid}:sess:{sid}` 内存比对 `AccessJTI`；DataScope 懒加载；`hasDesensitizeTag=false` O(1) 直出 |
| 幂等写接口（正常成功路径） | **1 RTT** | 零二次状态切换 | 单次 `SET NX PX` 到期自动释放，仅异常需重试时执行 Lua 条件删 |
| 普通 JSON/表单路由 Body 校验 | **0 RTT** | 零 Body 预缓冲 | `RoutePolicyMetadata` 前置，普通路由仅挂零拷贝 `http.MaxBytesReader` |
| 非脱敏 DTO 响应输出 | **0 RTT** | O(1) 零分配 | `reflect.Type` 缓存 `hasDesensitizeTag bool` 快路径 |

---

## 三、本地联调规范（`go.work`）

相比 Java 侧每次修改 `legacy-fast-dev` 都需 `mvn install`，Go 使用 `go.work` 即可实现零发布实时联调（`go.work` 与 `go.work.sum` 加入业务仓库 `.gitignore`，禁止提交）：

```bash
# 在本地开发根目录（如 <workspace-root>）执行一次
go work init ./backend ../go-fast-dev
```

- **开发期**：在 IDE 中修改 `../go-fast-dev` 代码，`业务后端项目` 立即生效并支持跨仓库单步调试。
- **发布/CI 期**：将 `go-fast-dev` 推送至私有 Git 仓库并打语义化版本 Tag（如 `v0.1.0`），业务仓库通过 `go.mod` 正常拉取指定版本。

---

## 四、分阶段研发路线摘要

| 阶段 | 优先级 | 交付模块 | 阶段验收目标 |
| --- | --- | --- | --- |
| **Phase 1：工程骨架与安全底座** | P0 核心 | Git/`.gitignore`/`.editorconfig`/`AGENTS.md`/`.golangci.yml`/`internal/testutil/`/校验脚本 + `errx`、`web`、`token`、`adapter/goadmin`、`protection` | 先完成工程底座与离线测试门禁，再打通双令牌认证（3-Key 同槽 1 RTT + 空闲超时/客户端策略/`LoginGuard`）+ `go-admin-core/v2` 无缝桥接 + 分布式防护 + 匿名分级，并与 `业务后端项目` 完成 `go.work` 联调 |
| **Phase 2：数据与文件安全** | P0 闭环 | `file`（含隔离依赖 `file/s3store`）、`encrypt`、`desensitize` | 完成大文件流式分片、统一 S3 与动态注册表、4 项高 ROI 安全防线、`serializer:enc` 字段加密/盲索引、O(1) 快路径 CoW 脱敏与日志脱敏 |
| **Phase 3：企业级效率与实时能力** | P1 | `datascope`、`treex`、`push`、`captcha`（含 `behavior`）、`redisx`、`excel`、`dbx`、`xss`、`notify` | 补齐懒加载 `ReadScope`/`WriteScope` 权限收敛、泛型多根树、SSE 集群推送、OTP+轻量行为风控+动态 PoW+`go-captcha/v2` 行为验证、Cluster 安全 Redis 工具与自愈发号器、流式/报表双模式 Excel、游标分页、`AfterCommit` 与单调 UUID v7 |

---

## 五、详细文档导航

| 文档 | 内容说明 |
| --- | --- |
| [01-feature-inventory-and-boundary.md](./docs/01-feature-inventory-and-boundary.md) | `go-admin-core/v2 v2.11.0` 全量包处置矩阵、11 个核心增强模块 + 桥接层功能清单、明确不复刻/不纳入清单（含精简原因）、以及 `业务后端项目` 业务层同步补齐清单 |
| [02-legacy-vulnerability-audit.md](./docs/02-legacy-vulnerability-audit.md) | 对 `legacy-fast-dev`、`legacy-monomer/backend`、`go-admin-core/v2`、`RuoYi-Vue-Plus-6.X` 的只读源码级漏洞审计全集（含精确文件路径/行号、根因、触发场景与 Go 侧强制修复要求） |
| [03-module-design-and-implementation.md](./docs/03-module-design-and-implementation.md) | 统一 HTTP 中间件管线、5 项横切编码约定、核心 Go 接口与结构体、Redis Key 与 Lua 脚本、数据库表结构与 CAS、`adapter/goadmin` 精确桥接契约及专项回归清单 |
| [04-coding-standards-and-testing.md](./docs/04-coding-standards-and-testing.md) | Idiomatic Go 代码规范、`.golangci.yml` Linter 清单、GoDoc 与行内注释标准、五层自动化测试金字塔（含 Fuzz/Benchmark/并发/集成）、覆盖率门禁与防 AI 假测试铁律 |

---

## 六、参考来源

- 上游 Go 核心库：`github.com/go-admin-team/go-admin-core/v2@v2.11.0`（Apache-2.0，约 170 个非测试 `.go` 文件 / ~19,396 行）
- 参考 Java 底座：`legacy-fast-dev`（14 个 starter 模块）
- 参考 Java 业务后端：`legacy-monomer/backend`（Spring Boot 4 + Spring Security + MyBatis-Plus）
- 参考开源增强项目：`RuoYi-Vue-Plus-6.X`（吸收高价值设计并规避其已知缺陷）
- 目标业务后端：`业务后端项目`
