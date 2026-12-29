package protection

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// releaseOwnerScript 校验 Owner Token 后原子删除幂等键或分布式锁。
// KEYS[1]: 锁或幂等占位键
// ARGV[1]: ownerToken
// 返回值：1 已删除；0 Token 不匹配或键不存在。
var releaseOwnerScript = goredis.NewScript(`
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`)

var idemKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]{8,128}$`)

// ErrIdempotentKeyInvalid 表示显式 Idempotency-Key 格式非法。
var ErrIdempotentKeyInvalid = errors.New("protection: invalid idempotency key")

// Idempotent 提供正常成功路径仅 1 RTT 的幂等控制。
// 成功路径执行单次 SET NX PX 到期自动释放；仅业务失败需重试时执行 Owner Token Lua 条件删除。
// 并发安全：内部无可变状态。
type Idempotent struct {
	client goredis.UniversalClient
	prefix string
	logger *slog.Logger
	hooks  Hooks
}

// NewIdempotent 创建幂等控制器。
func NewIdempotent(client goredis.UniversalClient, prefix string, logger *slog.Logger, hooks Hooks) *Idempotent {
	if prefix == "" {
		prefix = "idem"
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Idempotent{
		client: client,
		prefix: prefix,
		logger: logger,
		hooks:  hooks,
	}
}

// Acquire 尝试获取幂等占位（单次 SET NX PX）。返回 (ownerToken, acquired, error)。
func (i *Idempotent) Acquire(ctx context.Context, key string, ttl time.Duration) (string, bool, error) {
	if i.client == nil {
		return "", false, errors.New("protection: nil redis client")
	}
	if ttl <= 0 {
		ttl = 5 * time.Second
	}
	owner, err := randomHexToken(16)
	if err != nil {
		return "", false, err
	}
	ok, err := i.client.SetNX(ctx, key, owner, ttl).Result()
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	return owner, true, nil
}

// ReleaseOnError 仅在业务失败需允许重试时按 Owner Token 原子释放占位；失败只记录日志不覆盖业务错误。
func (i *Idempotent) ReleaseOnError(ctx context.Context, key, ownerToken string) {
	if i.client == nil || key == "" || ownerToken == "" {
		return
	}
	if _, err := releaseOwnerScript.Run(ctx, i.client, []string{key}, ownerToken).Result(); err != nil {
		// 刻意吞掉释放异常仅打告警，防止覆盖调用方原本要返回的业务错误。
		i.logger.Warn("idempotent release failed", "key", key, "err", err)
	}
}

// BuildHeaderKey 基于显式 Idempotency-Key 构造命名空间隔离的幂等键。
func (i *Idempotent) BuildHeaderKey(routeID, actor, idemKey string) (string, error) {
	if !idemKeyRe.MatchString(idemKey) {
		return "", ErrIdempotentKeyInvalid
	}
	sum := sha256.Sum256([]byte(actor + "\x00" + idemKey))
	return fmt.Sprintf("%s:%s:%s", i.prefix, routeID, hex.EncodeToString(sum[:16])), nil
}

// BuildFingerprintKey 对 Method + RoutePattern + Actor + Query + RawBody 执行长度前缀编码 SHA-256。
func (i *Idempotent) BuildFingerprintKey(method, routePattern, actor, rawQuery string, rawBody []byte) string {
	h := sha256.New()
	writeLenPrefixed(h.Write, method)
	writeLenPrefixed(h.Write, routePattern)
	writeLenPrefixed(h.Write, actor)
	writeLenPrefixed(h.Write, rawQuery)
	var lb [8]byte
	binary.BigEndian.PutUint64(lb[:], uint64(len(rawBody)))
	h.Write(lb[:])
	h.Write(rawBody)
	sum := h.Sum(nil)
	return fmt.Sprintf("%s:%s:%s", i.prefix, routePattern, hex.EncodeToString(sum[:16]))
}

func writeLenPrefixed(w func([]byte) (int, error), s string) {
	var lb [8]byte
	binary.BigEndian.PutUint64(lb[:], uint64(len(s)))
	_, _ = w(lb[:])
	_, _ = w([]byte(s))
}

func randomHexToken(numBytes int) (string, error) {
	b := make([]byte, numBytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
