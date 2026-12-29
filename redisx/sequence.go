package redisx

import (
	"context"
	"errors"

	goredis "github.com/redis/go-redis/v9"
)

// nextSequenceScript 自愈式单条 Lua 原子单据发号器。
// KEYS[1]: 序列号键（如 seq:{biz}:{dateBucket}）
// ARGV[1]: step（正整数步长）
// ARGV[2]: ttlSeconds（正整数过期秒数）
// 返回值：递增后的新序列值。
// 说明：使用 TTL < 0 判定替代 v == step，既不会延长活跃键过期时间，又能自愈遗留无 TTL 键。
var nextSequenceScript = goredis.NewScript(`
local v = redis.call('INCRBY', KEYS[1], tonumber(ARGV[1]))
if redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
end
return v
`)

// NextSequence 执行自愈式原子发号，前置校验 step > 0 与 ttlSeconds > 0。
func NextSequence(ctx context.Context, client goredis.Cmdable, key string, step int64, ttlSeconds int64) (int64, error) {
	if client == nil {
		return 0, errors.New("redisx: nil redis client")
	}
	if key == "" {
		return 0, errors.New("redisx: empty sequence key")
	}
	if step <= 0 || ttlSeconds <= 0 {
		return 0, errors.New("redisx: step and ttlSeconds must be positive")
	}
	return nextSequenceScript.Run(ctx, client, []string{key}, step, ttlSeconds).Int64()
}
