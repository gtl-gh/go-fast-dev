package cache

import (
	"context"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/core/storage"
)

// Redis 是基于 go-redis/v9 的 AdapterCache 实现。
type Redis struct {
	client  goredis.UniversalClient
	timeout time.Duration
}

var _ storage.AdapterCache = (*Redis)(nil)

// NewRedis 创建 Redis 缓存适配器。
func NewRedis(client goredis.UniversalClient) *Redis {
	return &Redis{
		client:  client,
		timeout: 5 * time.Second,
	}
}

func (r *Redis) ctx() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), r.timeout)
}

// String 返回适配器标识。
func (r *Redis) String() string { return "redis" }

// Get 读取键值，键不存在时返回空字符串与 nil。
func (r *Redis) Get(key string) (string, error) {
	ctx, cancel := r.ctx()
	defer cancel()
	val, err := r.client.Get(ctx, key).Result()
	if errors.Is(err, goredis.Nil) {
		return "", nil
	}
	return val, err
}

// Set 写入键值；expire 单位为秒。
func (r *Redis) Set(key string, val any, expire int) error {
	ctx, cancel := r.ctx()
	defer cancel()
	var ttl time.Duration
	if expire > 0 {
		ttl = time.Duration(expire) * time.Second
	}
	return r.client.Set(ctx, key, val, ttl).Err()
}

// Del 删除指定键。
func (r *Redis) Del(key string) error {
	ctx, cancel := r.ctx()
	defer cancel()
	return r.client.Del(ctx, key).Err()
}

// HashGet 读取哈希字段值。
func (r *Redis) HashGet(hk, key string) (string, error) {
	ctx, cancel := r.ctx()
	defer cancel()
	val, err := r.client.HGet(ctx, hk, key).Result()
	if errors.Is(err, goredis.Nil) {
		return "", nil
	}
	return val, err
}

// HashDel 删除哈希字段。
func (r *Redis) HashDel(hk, key string) error {
	ctx, cancel := r.ctx()
	defer cancel()
	return r.client.HDel(ctx, hk, key).Err()
}

// Increase 对整数键自增 1。
func (r *Redis) Increase(key string) error {
	ctx, cancel := r.ctx()
	defer cancel()
	return r.client.Incr(ctx, key).Err()
}

// Decrease 对整数键自减 1。
func (r *Redis) Decrease(key string) error {
	ctx, cancel := r.ctx()
	defer cancel()
	return r.client.Decr(ctx, key).Err()
}

// Expire 更新键过期时间。
func (r *Redis) Expire(key string, dur time.Duration) error {
	ctx, cancel := r.ctx()
	defer cancel()
	return r.client.Expire(ctx, key, dur).Err()
}
