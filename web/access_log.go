package web

import (
	"log/slog"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/desensitize"
)

// AccessLog 记录零 Body 读取的结构化访问日志，置于最外层覆盖全状态码（含 400/401/413/429）。
// 对 path、query、user-agent 与 error message 执行 CRLF 转义与敏感信息脱敏，绝不在解析失败时明文回退。
func AccessLog(logger *slog.Logger) gin.HandlerFunc {
	if logger == nil {
		logger = slog.Default()
	}
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		elapsed := time.Since(start)

		status := c.Writer.Status()
		path := sanitizeLogField(c.Request.URL.Path, 512)
		query := desensitize.MaskLog(sanitizeLogField(c.Request.URL.RawQuery, 512))
		ua := sanitizeLogField(c.Request.UserAgent(), 256)
		ip := ClientIP(c)

		attrs := []any{
			"method", c.Request.Method,
			"path", path,
			"query", query,
			"status", status,
			"latency_ms", elapsed.Milliseconds(),
			"client_ip", ip,
			"user_agent", ua,
			"bytes", c.Writer.Size(),
		}
		if len(c.Errors) > 0 {
			attrs = append(attrs, "err", desensitize.MaskLog(sanitizeLogField(c.Errors.String(), 512)))
		}
		if status >= 500 {
			logger.Error("http access", attrs...)
		} else if status >= 400 {
			logger.Warn("http access", attrs...)
		} else {
			logger.Info("http access", attrs...)
		}
	}
}

func sanitizeLogField(s string, maxRunes int) string {
	if s == "" {
		return ""
	}
	// 转义 CRLF 与控制字符防止日志伪造注入。
	r := strings.NewReplacer("\r", "\\r", "\n", "\\n", "\t", "\\t", "\x00", "")
	s = r.Replace(s)
	if maxRunes > 0 {
		runes := []rune(s)
		if len(runes) > maxRunes {
			return string(runes[:maxRunes]) + "...(truncated)"
		}
	}
	return s
}
