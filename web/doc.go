// Package web 提供内聚的 HTTP 安全与观测中间件套件：
//   - TrustedProxyClientIP：基于 net/netip CIDR 从右向左解析 X-Forwarded-For（零 DNS，覆盖 IPv6 ULA）；
//   - RoutePolicyMetadata：显式 (Method, Pattern) 路由策略元数据，前置置于 BodyLimit 之前；
//   - BodyLimitAndOptionalCache：普通路由零 Body 缓冲（仅挂 http.MaxBytesReader），按需有界缓冲；
//   - ReadPageSizeGuard：仅对 READ 路由强制 pageSize ∈ [1, maxPageSize]（Query 多值 + JSON UseNumber）；
//   - AccessLog：零 Body 读取，全状态码留痕，转义 CRLF，JSON 解析失败绝不原文回退；
//   - OperLog：声明式写操作日志，Query+Body 双采集、敏感键替换为 [REDACTED]、异步有界投递与 Close；
//   - AnonymousIPRateLimit：与内层业务限流正交叠加的外层 IP 兜底限流。
//
// 并发安全：全部中间件与 OperLogDispatcher 均并发安全；OperLogDispatcher 需在停机时调用 Close(ctx)。
package web
