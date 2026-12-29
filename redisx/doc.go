// Package redisx 提供面向 Redis Cluster 安全的流式 SCAN+UNLINK、强校验 TTL 缓存规范、
// 可退订 Pub/Sub、可选 KeyPrefix、SetKeepTTL 与自愈式单据发号器 NextSequence。
//
// 并发安全：包内无全局可变状态，所有函数依赖调用方传入的 redis.UniversalClient。
package redisx
