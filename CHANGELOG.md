# Changelog

All notable changes to this project will be documented in this file.

## [0.2.0] - 2026-12-31

本版本正式将后端基础底座收敛至 `go-fast-dev`，新增异构多数据源与读写分离能力，并彻底移除对 `go-admin-core/v2` 的依赖。

### 新增
- **异构多数据源与单源读写分离（`dbx`）**：
  - 新增 `dbx.Manager` 与 `dbx.OpenDatasource`，支持「默认主库 + 命名异构业务数据源」（可混合 MySQL / PostgreSQL / SQLite 等不同驱动与内容）；
  - 单数据源支持简化 `replicas` 配置及高级 `registers` 按表路由读写分离（基于 `gorm.io/plugin/dbresolver`，支持 `random` / `round_robin` 策略）；
  - 内置连接池统一配置、DSN 凭证脱敏（`RedactDSN`）、多库健康检测（`Ping`）以及主从全连接池优雅关闭（`Close`）。
- **独立应用底座（`core/`）**：
  - 新增无多租户历史包袱的轻量底座子包：`core/config`（YAML/JSON 加载、`RegisterExtend[T]` 无锁原子热读、`RedisOptions`）、`core/runtime`（四阶段生命周期与逆序优雅停机）、`core/sdk`、`core/bootstrap`、`core/logger`（基于标准库 `log/slog`）、`core/logger/gormlog`；
  - 新增 Web 与安全支撑包：`core/api`（`Api` / `BaseApi`）、`core/service`、`core/response`、`core/jwtauth`（含 `WriteTokenSessionContext`）、`core/jwtauth/user`、`core/casbin`（带上限 `KeyMatch2` 正则缓存）、`core/captcha`；
  - 新增存储、检索与稳定契约包：`core/storage`（Memory / Redis 缓存与队列）、`core/search`、`core/pkg`、`core/contract/{models,dto,actions,migration,seed,app}`。

### 移除（破坏性变更）
- 彻底移除 `github.com/go-admin-team/go-admin-core/v2` 依赖。
- 移除 `adapter/goadmin` 与 `examples/goadmin`（原桥接能力已分别并入 `core/jwtauth`、`core/api`、`core/config`、`core/logger`）。

### 升级指引
- 原 `github.com/go-admin-team/go-admin-core/v2/...` 导入路径迁移至 `github.com/gtl-gh/go-fast-dev/core/...`；
- 原 `adapter/goadmin.WriteGoAdminContext` / `BaseApi` / `RegisterExtend` / `NewSlogHandler` 分别迁移至 `core/jwtauth.WriteTokenSessionContext`、`core/api.BaseApi`、`core/config.RegisterExtend`、`core/logger.NewSlogHandler`。

## [0.1.0] - 2026-12-29

### Added
- 工程底座（`go.mod`、`.editorconfig`、`.gitignore`、`.golangci.yml`、CI 工作流、`scripts/check.ps1`、`internal/testutil`）
- Phase 1 核心安全底座：`errx`、`web`、`protection`、`token`、`adapter/goadmin`
- Phase 2 数据与文件安全：`encrypt`、`desensitize`、`file`、`file/s3store`
- Phase 3 企业级效率与实时能力：`dbx`、`redisx`、`treex`、`datascope`、`push`、`excel`、`captcha`、`captcha/behavior`、`xss`、`notify`
- 最小接入示例：`examples/gin`、`examples/goadmin`
