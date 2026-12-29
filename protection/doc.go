// Package protection 提供基于 Redis Lua 的分布式防护组件：
//   - GCRA 原子限流（由 Redis TIME 驱动，前置校验 burst >= 1，支持 FailClosed/FailOpen/FallbackLocal）；
//   - 1-RTT 幂等控制（正常成功路径仅 1 次 SET NX PX，异常重试走 Owner Token Lua 条件删）；
//   - API 签名校验（HMAC-SHA256 七要素规范化 + 先验签后占 Nonce）；
//   - 分布式锁（Owner Token + 可选 Watchdog 续期 + Close 优雅退出）。
//
// 并发安全：RateLimiter、Idempotent、SignatureVerifier 与 Locker 均并发安全。
package protection
