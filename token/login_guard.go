package token

import (
	"context"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/errx"
)

// LoginGuard 封装基于 Redis Lua 原子计数、标识小写归一化与统一模糊报错的防爆破模板。
// 并发安全：内部无可变状态。
type LoginGuard struct {
	client      goredis.UniversalClient
	prefix      string
	maxAttempts int64
	lockWindow  time.Duration
}

// NewLoginGuard 创建登录防爆破守卫。
func NewLoginGuard(client goredis.UniversalClient, maxAttempts int64, lockWindow time.Duration) *LoginGuard {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	if lockWindow <= 0 {
		lockWindow = 15 * time.Minute
	}
	return &LoginGuard{
		client:      client,
		prefix:      "auth:login_fail:",
		maxAttempts: maxAttempts,
		lockWindow:  lockWindow,
	}
}

// NormalizeIdentifier 统一去除首尾空白并转小写，杜绝 admin/Admin 大小写切换绕过失败上限。
func NormalizeIdentifier(id string) string {
	return strings.ToLower(strings.TrimSpace(id))
}

// FailCount 返回指定标识当前窗口内的失败次数。
func (g *LoginGuard) FailCount(ctx context.Context, identifier string) (int64, error) {
	if g.client == nil {
		return 0, nil
	}
	key := g.prefix + NormalizeIdentifier(identifier)
	v, err := g.client.Get(ctx, key).Int64()
	if err == goredis.Nil {
		return 0, nil
	}
	return v, err
}

// CheckAndExecute 先检查锁定状态，再执行 verify 回调；
// 失败时原子递增计数并返回统一模糊文案（杜绝账号枚举）；成功时清零计数。
func (g *LoginGuard) CheckAndExecute(ctx context.Context, identifier string, verify func() error) error {
	norm := NormalizeIdentifier(identifier)
	if norm == "" {
		return errx.ErrUnauthorized.WithCode(errx.CodeLoginFailed).WithMessage("账号或密码错误")
	}
	key := g.prefix + norm

	cnt, err := g.FailCount(ctx, norm)
	if err != nil {
		return errx.ErrInternal.WithCause(err)
	}
	if cnt >= g.maxAttempts {
		return errx.ErrTooManyRequests.WithCode(errx.CodeLoginLocked).WithMessage("登录失败次数过多，请稍后再试")
	}

	if err := verify(); err != nil {
		newCnt, incrErr := loginFailIncrScript.Run(ctx, g.client, []string{key}, int64(g.lockWindow.Seconds())).Int64()
		if incrErr == nil && newCnt >= g.maxAttempts {
			return errx.ErrTooManyRequests.WithCode(errx.CodeLoginLocked).WithMessage("登录失败次数过多，请稍后再试")
		}
		// 统一返回模糊错误文案，不区分账号不存在/密码错误/已停用。
		return errx.ErrUnauthorized.WithCode(errx.CodeLoginFailed).WithMessage("账号或密码错误").WithCause(err)
	}

	_ = g.client.Del(ctx, key).Err()
	return nil
}
