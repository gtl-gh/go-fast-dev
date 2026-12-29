package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/errx"
)

// AnonymousIPRateLimit 基于 RoutePolicy.Level 执行外层 IP 兜底限流。
// 与内层业务限流（如按手机号/用户维度）正交叠加，除非显式设置 DisableDefaultIPRateLimit=true。
func AnonymousIPRateLimit(limiter IPRateLimiter) gin.HandlerFunc {
	return func(c *gin.Context) {
		if limiter == nil {
			c.Next()
			return
		}
		p, ok := GetRoutePolicy(c)
		if !ok || p.DisableDefaultIPRateLimit {
			c.Next()
			return
		}
		var rule IPRateLimitRule
		if p.CustomIPRule != nil {
			rule = *p.CustomIPRule
		} else {
			rule, ok = DefaultLevelRule(p.Level)
			if !ok {
				c.Next()
				return
			}
		}

		ip := ClientIP(c)
		sum := sha256.Sum256([]byte(ip))
		// 严禁把业务入参混入 IP 限流键，杜绝改参数绕过。
		key := fmt.Sprintf("rl:anon:%s:%s:%s", p.Method, p.Pattern, hex.EncodeToString(sum[:8]))
		allowed, retryAfter, err := limiter.Allow(c.Request.Context(), key, rule.Rate, rule.Window, rule.Burst)
		if err != nil {
			errx.RespondError(c, errx.ErrTooManyRequests.WithCause(err), nil)
			return
		}
		if !allowed {
			secs := int(retryAfter.Seconds())
			if secs < 1 {
				secs = 1
			}
			c.Header("Retry-After", strconv.Itoa(secs))
			errx.RespondError(c, errx.ErrTooManyRequests.WithStatus(http.StatusTooManyRequests), nil)
			return
		}
		c.Next()
	}
}
