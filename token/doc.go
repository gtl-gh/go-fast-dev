// Package token 提供双令牌认证、3-Key 同槽 Redis Lua 会话管理、空闲超时、客户端策略校验与 LoginGuard 防爆破。
//
// 核心特性：
//   - 统一使用 auth:{u:<uid>}:* Hash Tag，100% 兼容 Redis Cluster，普通认证仅 1 次 Redis RTT；
//   - TokenSession 内嵌旧 Access/Refresh 短宽限字段，并发刷新幂等不误杀、重放精确吊销单会话不锁死重登；
//   - 已登出或被踢出的会话调 Refresh 绝不复活，直接返回真实 RevokeReason；
//   - KickSession 在 Lua 内原子校验归属权，阻断跨用户 IDOR 删会话；
//   - 唯一 HS512 JWTCodec，严禁算法降级与纯 JWT 回退。
//
// 并发安全：Manager、JWTCodec、LoginGuard 与 CookieWriter 均并发安全。
package token
