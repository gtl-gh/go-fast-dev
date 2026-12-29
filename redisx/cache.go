package redisx

import (
	"context"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// CacheSpec 描述强校验 TTL 的缓存命名空间规范，杜绝 0/负 TTL 导致永不过期或运行时崩溃。
type CacheSpec struct {
	Prefix string        `yaml:"prefix" json:"prefix"`
	TTL    time.Duration `yaml:"ttl" json:"ttl"`
}

// Validate 校验缓存前缀非空且 TTL > 0。
func (s CacheSpec) Validate() error {
	if s.Prefix == "" {
		return errors.New("redisx: empty cache prefix")
	}
	if s.TTL <= 0 {
		return errors.New("redisx: cache ttl must be positive")
	}
	return nil
}

// Key 使用固定分隔符拼接完整缓存键，避免多 '#' 截断碰撞。
func (s CacheSpec) Key(suffix string) string {
	return s.Prefix + ":" + suffix
}

// SetKeepTTL 更新键值同时保留其原有剩余过期时间。
func SetKeepTTL(ctx context.Context, client goredis.Cmdable, key string, value any) error {
	if client == nil {
		return errors.New("redisx: nil redis client")
	}
	return client.Set(ctx, key, value, goredis.KeepTTL).Err()
}
