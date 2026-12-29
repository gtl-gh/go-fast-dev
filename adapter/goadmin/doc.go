// Package goadmin 是 go-fast-dev 中唯一允许 import github.com/go-admin-team/go-admin-core/v2 的薄桥接层。
//
// 职责：
//   - 将 token.TokenSession 精确写入 jwtauth.JwtPayloadKey（避开原生 MapClaims 断言、大小写不一致与 float64 精度 3 个坑）；
//   - 封装 config.RegisterExtend[T] 支持无锁热重载；
//   - 复用 sdk/config.RedisOptions.Client(ctx) 获取共享 *goredis.Client；
//   - 提供 slog.Handler -> go-admin-core/v2/logger 适配器；
//   - 嵌入 api.Api 提供统一响应（desensitize）与 Fail-Closed 错误映射（errx）。
//
// 并发安全：包内无隐藏全局可变状态，Bridge 与 BaseApi 方法均按请求隔离。
package goadmin
