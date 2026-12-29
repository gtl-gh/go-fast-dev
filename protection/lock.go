package protection

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/errx"
)

// renewOwnerScript 校验 Owner Token 后原子续期分布式锁。
// KEYS[1]: 锁键
// ARGV[1]: ownerToken
// ARGV[2]: ttlMs
// 返回值：1 续期成功；0 Token 不匹配或键已失效。
var renewOwnerScript = goredis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], tonumber(ARGV[2]))
end
return 0
`)

// LockFailureHandler 自定义抢锁失败后的返回错误。
type LockFailureHandler func(key string) error

// Locker 提供 Owner Token 分布式锁及可选 Watchdog 续期协程。
// 调用约束：业务侧必须保证“加锁 -> 开启 DB 事务 -> 提交/回滚 -> 释放锁”。
// 并发安全：Locker 与 LockHandle 均并发安全；启用 Watchdog 时须在停机前调用 Close(ctx) 或释放全部句柄。
type Locker struct {
	client    goredis.UniversalClient
	prefix    string
	logger    *slog.Logger
	onFailure LockFailureHandler
	hooks     Hooks
	wg        sync.WaitGroup
}

// NewLocker 创建分布式锁实例。
func NewLocker(client goredis.UniversalClient, prefix string, logger *slog.Logger, onFailure LockFailureHandler, hooks Hooks) *Locker {
	if prefix == "" {
		prefix = "lock"
	}
	if logger == nil {
		logger = slog.Default()
	}
	if onFailure == nil {
		onFailure = func(string) error { return errx.ErrLockFailed }
	}
	return &Locker{
		client:    client,
		prefix:    prefix,
		logger:    logger,
		onFailure: onFailure,
		hooks:     hooks,
	}
}

// LockHandle 表示一次已获得的锁持有权。
type LockHandle struct {
	locker *Locker
	key    string
	owner  string
	cancel context.CancelFunc
	done   chan struct{}
	once   sync.Once
}

// TryLock 尝试非阻塞获取分布式锁。若 maxWatchDuration > 0 则启动 Watchdog 按 ttl/3 定期续期。
func (l *Locker) TryLock(ctx context.Context, name string, ttl, maxWatchDuration time.Duration) (*LockHandle, error) {
	if l.client == nil {
		return nil, errors.New("protection: nil redis client")
	}
	if name == "" {
		return nil, errors.New("protection: empty lock name")
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	owner, err := randomHexToken(16)
	if err != nil {
		return nil, err
	}
	key := l.prefix + ":" + name
	ok, err := l.client.SetNX(ctx, key, owner, ttl).Result()
	if err != nil {
		return nil, err
	}
	if !ok {
		if l.hooks.OnLockFailed != nil {
			l.hooks.OnLockFailed(key)
		}
		return nil, l.onFailure(key)
	}

	h := &LockHandle{
		locker: l,
		key:    key,
		owner:  owner,
	}
	if maxWatchDuration > 0 {
		wCtx, cancel := context.WithTimeout(ctx, maxWatchDuration)
		h.cancel = cancel
		h.done = make(chan struct{})
		l.wg.Add(1)
		go h.watchdog(wCtx, ttl)
	}
	return h, nil
}

func (h *LockHandle) watchdog(ctx context.Context, ttl time.Duration) {
	defer h.locker.wg.Done()
	defer close(h.done)
	interval := ttl / 3
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renewed, err := renewOwnerScript.Run(ctx, h.locker.client, []string{h.key}, h.owner, ttl.Milliseconds()).Int64()
			if err != nil || renewed != 1 {
				return
			}
		}
	}
}

// Unlock 停止 Watchdog（若启用）并按 Owner Token 原子释放锁。
func (h *LockHandle) Unlock(ctx context.Context) {
	if h == nil {
		return
	}
	h.once.Do(func() {
		if h.cancel != nil {
			h.cancel()
		}
		if h.done != nil {
			<-h.done
		}
		if _, err := releaseOwnerScript.Run(ctx, h.locker.client, []string{h.key}, h.owner).Result(); err != nil {
			h.locker.logger.Warn("distributed lock release failed", "key", h.key, "err", err)
		}
	})
}

// Close 等待所有活跃 Watchdog 协程退出或 ctx 超时。
func (l *Locker) Close(ctx context.Context) error {
	ch := make(chan struct{})
	go func() {
		l.wg.Wait()
		close(ch)
	}()
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
