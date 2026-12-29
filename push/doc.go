// Package push 提供基于 connID（UUID v7）的 SSE 实时推送 Hub、一次性 Redis GETDEL Ticket、
// Redis Pub/Sub 跨实例广播与标准化 PushMessage。
//
// 核心特性：
//   - 每连接独立 connID，支持同用户多标签页并存与单锁精确比对指针注销；
//   - 有界 sendCh + 独立 writeLoop 隔离慢消费者并串行写心跳；
//   - 强制 MaxConnsPerUser / MaxTotalConns 上限与 X-Accel-Buffering: no 防缓冲头；
//   - 客户端主动断开连接降噪为 Debug 日志。
//
// 并发安全：Hub 与 TicketStore 均并发安全；Hub 须在停机时调用 Close(ctx)。
package push
