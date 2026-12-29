package protection

import (
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/errx"
	"github.com/gtl-gh/go-fast-dev/web"
)

// BusinessRateLimit 返回基于 GCRA 的业务维度限流中间件，与 web.AnonymousIPRateLimit 正交叠加。
func (l *RateLimiter) BusinessRateLimit(scope string, limit int, window time.Duration, burst int, subjectFn func(c *gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		subject := ""
		if subjectFn != nil {
			subject = subjectFn(c)
		}
		if subject == "" {
			subject = web.ClientIP(c)
		}
		routeID := c.Request.Method + ":" + c.FullPath()
		key := l.BuildRateLimitKey(scope, routeID, subject)
		allowed, retryAfter, err := l.Allow(c.Request.Context(), key, limit, window, burst)
		if err != nil {
			errx.RespondError(c, errx.ErrTooManyRequests.WithCause(err), l.logger)
			return
		}
		if !allowed {
			if l.hooks.OnRateLimited != nil {
				l.hooks.OnRateLimited(scope, routeID)
			}
			secs := int(retryAfter.Seconds())
			if secs < 1 {
				secs = 1
			}
			c.Header("Retry-After", strconv.Itoa(secs))
			errx.RespondError(c, errx.ErrTooManyRequests.WithStatus(http.StatusTooManyRequests), l.logger)
			return
		}
		c.Next()
	}
}

// Middleware 返回 1-RTT 幂等中间件（优先 Idempotency-Key，否则基于请求指纹）。
// 仅在 HTTP >= 500 或 Handler 记录错误时执行 Owner Token Lua 条件释放。
func (i *Idempotent) Middleware(ttl time.Duration, actorFn func(c *gin.Context) string) gin.HandlerFunc {
	return func(c *gin.Context) {
		actor := ""
		if actorFn != nil {
			actor = actorFn(c)
		}
		if actor == "" {
			actor = "ip:" + web.ClientIP(c)
		}
		routeID := c.Request.Method + ":" + c.FullPath()
		var (
			key string
			err error
		)
		if hdr := c.GetHeader("Idempotency-Key"); hdr != "" {
			key, err = i.BuildHeaderKey(routeID, actor, hdr)
			if err != nil {
				errx.RespondError(c, errx.ErrBadRequest.WithMessage("Idempotency-Key 格式非法"), i.logger)
				return
			}
		} else {
			rawBody, _ := web.CachedBody(c)
			key = i.BuildFingerprintKey(c.Request.Method, c.FullPath(), actor, c.Request.URL.RawQuery, rawBody)
		}

		owner, ok, err := i.Acquire(c.Request.Context(), key, ttl)
		if err != nil {
			errx.RespondError(c, errx.ErrInternal.WithCause(err), i.logger)
			return
		}
		if !ok {
			if i.hooks.OnIdempotentConflict != nil {
				i.hooks.OnIdempotentConflict(routeID)
			}
			errx.RespondError(c, errx.ErrIdempotentConflict, i.logger)
			return
		}
		c.Next()
		if len(c.Errors) > 0 || c.Writer.Status() >= http.StatusInternalServerError {
			i.ReleaseOnError(c.Request.Context(), key, owner)
		}
	}
}

// Middleware 返回覆盖整组路由的 HMAC-SHA256 签名校验中间件（消除类级别注解失效）。
func (v *SignatureVerifier) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		rawBody, _ := web.CachedBody(c)
		in := SignatureInput{
			Method:   c.Request.Method,
			RawPath:  c.Request.URL.Path,
			RawQuery: c.Request.URL.RawQuery,
			RawBody:  rawBody,
			AppID:    c.GetHeader(v.cfg.HeaderAppID),
			TSMillis: c.GetHeader(v.cfg.HeaderTS),
			Nonce:    c.GetHeader(v.cfg.HeaderNonce),
			SignHex:  c.GetHeader(v.cfg.HeaderSign),
		}
		if err := v.Verify(c.Request.Context(), in); err != nil {
			if v.hooks.OnSignatureInvalid != nil {
				v.hooks.OnSignatureInvalid(fmt.Sprintf("%s:%s", c.Request.Method, c.FullPath()))
			}
			errx.RespondError(c, errx.ErrSignatureInvalid, nil)
			return
		}
		c.Next()
	}
}
