package protection

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"golang.org/x/time/rate"
)

// gcraScript 实现基于 Redis TIME 驱动的 GCRA 原子限流。
// KEYS[1]: rl:<scope>:<route_id>:<sha256(subject)>
// ARGV[1]: emission_interval_ms (window_ms / rate)
// ARGV[2]: burst_tolerance_ms   (emission_interval_ms * burst)
// ARGV[3]: cost (前置校验保证 1 <= cost <= burst)
// 返回值：{1, 0} 允许；{0, retryAfterMs} 拒绝。
var gcraScript = goredis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000 + math.floor(tonumber(t[2]) / 1000)
local emission = tonumber(ARGV[1])
local burst_tol = tonumber(ARGV[2])
local cost = tonumber(ARGV[3])
local tat = tonumber(redis.call('GET', KEYS[1])) or now
local new_tat = math.max(tat, now) + emission * cost
local allow_at = new_tat - burst_tol
if now < allow_at then
  return {0, allow_at - now}
end
local ttlMs = math.ceil(new_tat - now) + 100
if ttlMs < 100 then ttlMs = 100 end
redis.call('SET', KEYS[1], new_tat, 'PX', ttlMs)
return {1, 0}
`)

// RateLimiter 提供分布式 GCRA 原子限流与有界本地 LRU 降级。
// 并发安全：内部本地缓存由互斥锁保护，Redis 客户端并发安全。
type RateLimiter struct {
	client goredis.UniversalClient
	cfg    RateLimitConfig
	logger *slog.Logger
	hooks  Hooks
	local  *boundedLimiterCache
}

// NewRateLimiter 创建 GCRA 限流器。
func NewRateLimiter(client goredis.UniversalClient, cfg RateLimitConfig, logger *slog.Logger, hooks Hooks) (*RateLimiter, error) {
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &RateLimiter{
		client: client,
		cfg:    cfg,
		logger: logger,
		hooks:  hooks,
		local:  newBoundedLimiterCache(cfg.LocalCacheMaxLen),
	}, nil
}

// BuildRateLimitKey 构造不含业务入参的稳定限流 Key（防止改参数绕过）。
func (l *RateLimiter) BuildRateLimitKey(scope, routeID, subject string) string {
	sum := sha256.Sum256([]byte(subject))
	return fmt.Sprintf("%s:%s:%s:%s", l.cfg.KeyPrefix, scope, routeID, hex.EncodeToString(sum[:8]))
}

// Allow 实现 web.IPRateLimiter 接口（cost=1）。
func (l *RateLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration, burst int) (bool, time.Duration, error) {
	return l.AllowCost(ctx, key, limit, window, burst, 1)
}

// AllowCost 执行带 cost 的 GCRA 判定；前置强校验 burst >= 1 与 1 <= cost <= burst。
func (l *RateLimiter) AllowCost(ctx context.Context, key string, limit int, window time.Duration, burst int, cost int) (bool, time.Duration, error) {
	windowMs := window.Milliseconds()
	if limit < 1 || windowMs < 1 {
		return false, 0, errors.New("protection: rate and window must be positive")
	}
	if burst < 1 {
		burst = limit
	}
	if cost < 1 || cost > burst {
		return false, 0, errors.New("protection: cost must be within [1, burst]")
	}
	emission := float64(windowMs) / float64(limit)
	burstTol := emission * float64(burst)

	if l.client == nil {
		return l.handleFailure(key, limit, window, burst, cost, errors.New("nil redis client"))
	}
	res, err := gcraScript.Run(ctx, l.client, []string{key}, emission, burstTol, cost).Slice()
	if err != nil {
		return l.handleFailure(key, limit, window, burst, cost, err)
	}
	if len(res) < 2 {
		return l.handleFailure(key, limit, window, burst, cost, errors.New("unexpected lua result"))
	}
	allowed, _ := res[0].(int64)
	retryMs, _ := res[1].(int64)
	if allowed == 1 {
		return true, 0, nil
	}
	if retryMs < 0 {
		retryMs = 0
	}
	return false, time.Duration(retryMs) * time.Millisecond, nil
}

func (l *RateLimiter) handleFailure(key string, limit int, window time.Duration, burst int, cost int, cause error) (bool, time.Duration, error) {
	l.logger.Warn("rate limiter redis error", "mode", l.cfg.FailureMode, "err", cause)
	switch l.cfg.FailureMode {
	case FailureOpen:
		return true, 0, nil
	case FailureFallbackLocal:
		lim := l.local.getOrCreate(key, limit, window, burst)
		r := lim.ReserveN(time.Now(), cost)
		if !r.OK() {
			return false, window, nil
		}
		delay := r.Delay()
		if delay > 0 {
			r.Cancel()
			return false, delay, nil
		}
		return true, 0, nil
	default:
		return false, 0, cause
	}
}

type lruEntry struct {
	key string
	lim *rate.Limiter
}

// boundedLimiterCache 使用双向链表实现有界 LRU，杜绝内存缓存无限膨胀 OOM。
type boundedLimiterCache struct {
	mu     sync.Mutex
	maxLen int
	items  map[string]*list.Element
	order  *list.List
}

func newBoundedLimiterCache(maxLen int) *boundedLimiterCache {
	return &boundedLimiterCache{
		maxLen: maxLen,
		items:  make(map[string]*list.Element, maxLen/4+1),
		order:  list.New(),
	}
}

func (c *boundedLimiterCache) getOrCreate(key string, limit int, window time.Duration, burst int) *rate.Limiter {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.order.MoveToFront(el)
		return el.Value.(*lruEntry).lim
	}
	perSec := rate.Limit(float64(limit) / math.Max(window.Seconds(), 0.001))
	lim := rate.NewLimiter(perSec, burst)
	el := c.order.PushFront(&lruEntry{key: key, lim: lim})
	c.items[key] = el
	if c.order.Len() > c.maxLen {
		back := c.order.Back()
		if back != nil {
			c.order.Remove(back)
			delete(c.items, back.Value.(*lruEntry).key)
		}
	}
	return lim
}
