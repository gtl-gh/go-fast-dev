# go-fast-dev AI 协作规范

> 本文件为仓库根目录精简入口，供 AI 编码助手在开工前快速读取；细则以 `docs/` 对应文档为准，禁止无脑全量加载。

## 1. 交流与修改纪律

- 默认使用**中文**交流；回复简洁，以结论、改动与验证结果为主。
- 只修改与当前需求直接相关的文件，禁止无关重构、顺手格式化或未要求的新功能。
- 涉及 ≥5 个文件、预计 >150 行，或涉及并发、状态机、加密、Lua 脚本等复杂逻辑时，先输出执行计划并等待确认。
- 缺少关键业务规则、错误码或接口契约时先澄清，不擅自假设。

## 2. 文档按需路由

| 任务场景 | 必读文档 |
| --- | --- |
| 项目定位、目录树、最小依赖与 `go.work` 联调 | `README.md` |
| 判断某功能归属底座/业务层/明确排除 | `docs/01-feature-inventory-and-boundary.md` |
| 核查历史项目漏洞基线与避坑红线 | `docs/02-legacy-vulnerability-audit.md` |
| 设计或实现具体模块、管线、Lua、DDL、5 项横切契约 | `docs/03-module-design-and-implementation.md` |
| 编写代码、GoDoc/行内注释、单测/Fuzz/基准测试 | `docs/04-coding-standards-and-testing.md` |

## 3. 本仓库 10 条硬禁令

1. **隔离上游依赖**：除 `adapter/goadmin/` 外，任何核心包禁止 `import github.com/go-admin-team/go-admin-core/v2`。
2. **零 CGO 与最小依赖**：坚持 100% 纯 Go 零 CGO；禁止随意新增第三方重依赖（仅限隔离叶子包 `file/s3store`、`xss`、`captcha/behavior`）。
3. **统一主键**：新业务主键统一使用 RFC 9562 单调 UUID v7（`dbx/`），不引入雪花 ID 与其大整数序列化层。
4. **统一横切契约**：核心包日志统一用 `*slog.Logger`（禁引外部日志库）；配置为纯 struct（实现 `SetDefaults()` + `Validate() error`）；持有后台协程/长连接的组件必实现 `Close(ctx context.Context) error`。
5. **Redis Cluster 安全**：多键 Lua 脚本必须使用统一 Hash Tag 同槽（如 `auth:{u:uid}:*`），严禁在 Lua 内动态拼接未声明 Key。
6. **禁止资源失控与安全反模式**：禁止无界内存缓存/`map`、无超时 `http.Client`、无上限 `io.ReadAll`、字符串拼接 SQL、日志明文打印凭证/密码/Token、库代码运行时 `panic`、`context.Context` 存入 struct。
7. **守住热路径预算**：普通认证 1 RTT、幂等成功路径 1 RTT、DataScope 懒加载、普通路由零 Body 缓冲、`desensitize` 无 tag DTO 走 `O(1)` 零分配快路径。
8. **禁止过度防御与死代码**：按 `docs/01` 边界实现，不加未经需求确认的重型扫描/冗余状态；禁止残留无依据 `TODO`/`FIXME` 与注释掉的代码。
9. **防“假测试”铁律**：禁止只测 happy path、禁止删/跳失败用例、禁止 Mock 掉被测 Lua/核心逻辑、禁止无断言测试、禁止用 `time.Sleep` 写异步过期测试（改用可控时钟 / `miniredis.FastForward` / channel）。
10. **文档与实现一致**：修改导出契约、配置项或 Lua 协议时，同步更新对应 `doc.go` 与 `docs/03` 相关段落；不要提前空写与代码无关的示例文档。

## 4. 文件编码与验证门禁

- **编码**：默认 **UTF-8 无 BOM + LF 换行**；含中文文件仅使用 Agent 文件编辑工具修改，禁止通过 Shell 重定向写入；PowerShell 读文本须显式加 `-Encoding UTF8`。
- **注释**：导出包（`doc.go`）、类型、接口、方法、常量与 `Err*` 必写中文 GoDoc（首句以符号名开头，注明并发安全与 Fail-Closed 边界）；行内注释只写 **Why**（Lua 协议、攻击防护、锁顺序、性能原因），禁废话复述。
- **提交前必跑验证**（按改动范围执行并如实说明结果，未执行项如实标注）：
  ```powershell
  # 格式检查
  gofmt -l .
  # 静态检查（配置就绪后叠加 golangci-lint run）
  go vet ./...
  # 离线并发单测与覆盖率（核心安全/并发包 >=85%，整体 >=80%）
  go test -race -cover ./...
  # 双平台零 CGO 构建校验
  $env:CGO_ENABLED="0"; $env:GOOS="linux"; go build ./...
  $env:CGO_ENABLED="0"; $env:GOOS="windows"; go build ./...
  ```
