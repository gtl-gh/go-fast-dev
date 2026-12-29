package goadmin

import (
	"context"

	coreconfig "github.com/go-admin-team/go-admin-core/v2/sdk/config"
	goredis "github.com/redis/go-redis/v9"
)

// RegisterExtend 桥接 go-admin-core/v2/sdk/config.RegisterExtend[T]，基于 atomic.Pointer 无锁热重载。
// 约定仅在启动/init 阶段调用一次。
func RegisterExtend[T any](key string) func() *T {
	return coreconfig.RegisterExtend[T](key)
}

// SharedRedisClient 复用 go-admin-core/v2 的 RedisOptions.Client(ctx)，与缓存/队列共享同一个连接池。
func SharedRedisClient(ctx context.Context, opts coreconfig.RedisOptions) (*goredis.Client, error) {
	return opts.Client(ctx)
}
