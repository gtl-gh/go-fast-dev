package token

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/errx"
	"github.com/gtl-gh/go-fast-dev/web"
)

const sessionCtxKey = "go_fast_dev_token_session"

// CookieWriter 使用单一 CookieConfig 读写 HttpOnly Refresh Token Cookie。
// 并发安全：无内部可变状态。
type CookieWriter struct {
	cfg CookieConfig
}

// NewCookieWriter 创建 Refresh Cookie 读写器。
func NewCookieWriter(cfg CookieConfig) *CookieWriter {
	if cfg.Name == "" {
		cfg.Name = "gfd_refresh_token"
	}
	if cfg.Path == "" {
		cfg.Path = "/api/v1/auth"
	}
	if cfg.SameSite == 0 {
		cfg.SameSite = http.SameSiteLaxMode
	}
	return &CookieWriter{cfg: cfg}
}

// Write 写入 HttpOnly Refresh Token Cookie。
func (w *CookieWriter) Write(c *gin.Context, refreshToken string, ttl time.Duration) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     w.cfg.Name,
		Value:    refreshToken,
		Path:     w.cfg.Path,
		Domain:   w.cfg.Domain,
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   w.cfg.Secure,
		SameSite: w.cfg.SameSite,
	})
}

// Clear 清除 Refresh Token Cookie。
func (w *CookieWriter) Clear(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     w.cfg.Name,
		Value:    "",
		Path:     w.cfg.Path,
		Domain:   w.cfg.Domain,
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   w.cfg.Secure,
		SameSite: w.cfg.SameSite,
	})
}

// Read 从请求 Cookie 中读取 Refresh Token。
func (w *CookieWriter) Read(c *gin.Context) string {
	val, err := c.Cookie(w.cfg.Name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

// ParseBearerToken 以大小写不敏感方式提取 Authorization: Bearer <token>。
func ParseBearerToken(header string) string {
	header = strings.TrimSpace(header)
	if len(header) < 7 {
		return ""
	}
	if !strings.EqualFold(header[:7], "bearer ") {
		return ""
	}
	return strings.TrimSpace(header[7:])
}

// CurrentSession 从 gin.Context 读取认证通过的 TokenSession。
func CurrentSession(c *gin.Context) (*TokenSession, bool) {
	if c == nil {
		return nil, false
	}
	v, ok := c.Get(sessionCtxKey)
	if !ok {
		return nil, false
	}
	s, ok := v.(*TokenSession)
	return s, ok && s != nil
}

// AuthMiddleware 执行双令牌鉴权、可选静默续期响应头回写与客户端策略实时校验。
// onSuccess 可用于 adapter/goadmin 将会话桥接写入 jwtauth.JwtPayloadKey。
func (m *Manager) AuthMiddleware(onSuccess func(c *gin.Context, rawToken string, s *TokenSession)) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw := ParseBearerToken(c.GetHeader("Authorization"))
		if raw == "" && m.cfg.AllowQueryToken {
			raw = strings.TrimSpace(c.Query("Authorization"))
		}
		if raw == "" {
			errx.RespondError(c, errx.ErrUnauthorized, m.logger)
			return
		}

		sess, newTok, err := m.Authenticate(c.Request.Context(), raw)
		if err != nil {
			errx.RespondError(c, err, m.logger)
			return
		}

		if m.policy != nil && sess.ClientID != "" {
			pol, pErr := m.policy.GetClientPolicy(c.Request.Context(), sess.ClientID)
			if pErr != nil || pol == nil || !pol.Enabled {
				errx.RespondError(c, errx.ErrUnauthorized.WithCode(errx.CodeTokenClientDisabled).WithMessage("当前客户端已停用"), m.logger)
				return
			}
			if !pol.AllowPath(c.FullPath()) || !pol.AllowIP(web.ClientIP(c)) {
				errx.RespondError(c, errx.ErrForbidden.WithMessage("客户端策略拒绝访问"), m.logger)
				return
			}
		}

		if newTok != "" {
			c.Header("X-New-Access-Token", newTok)
			raw = newTok
		}
		c.Set(sessionCtxKey, sess)
		if onSuccess != nil {
			onSuccess(c, raw, sess)
		}
		c.Next()
	}
}
