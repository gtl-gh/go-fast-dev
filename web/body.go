package web

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/errx"
)

const cachedBodyCtxKey = "go_fast_dev_cached_body"

// BodyLimitAndOptionalCache 强制挂载 http.MaxBytesReader 硬上限。
// 普通路由零 Body 缓冲；仅当 RoutePolicy.BufferBody 为 true 时按上限有界读入并重置 r.Body。
func BodyLimitAndOptionalCache(defaultMaxBytes int64) gin.HandlerFunc {
	if defaultMaxBytes <= 0 {
		defaultMaxBytes = 4 << 20
	}
	return func(c *gin.Context) {
		maxBytes := defaultMaxBytes
		needBuffer := false
		if p, ok := GetRoutePolicy(c); ok {
			if p.MaxBodyBytes > 0 {
				maxBytes = p.MaxBodyBytes
			}
			needBuffer = p.BufferBody
		}
		if c.Request.Body == nil {
			c.Next()
			return
		}
		// 快速拦截明确声明超大的 Content-Length，避免进入 Handler 再浪费 I/O。
		if c.Request.ContentLength > maxBytes {
			errx.RespondError(c, errx.ErrPayloadTooLarge, nil)
			return
		}

		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBytes)
		if !needBuffer {
			c.Next()
			return
		}

		raw, err := io.ReadAll(c.Request.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				errx.RespondError(c, errx.ErrPayloadTooLarge, nil)
				return
			}
			errx.RespondError(c, errx.ErrBadRequest.WithMessage("请求体读取失败"), nil)
			return
		}
		c.Set(cachedBodyCtxKey, raw)
		c.Request.Body = io.NopCloser(bytes.NewReader(raw))
		c.Next()
	}
}

// CachedBody 返回当前请求已按需缓冲的原始请求体（未缓冲时返回 nil, false）。
func CachedBody(c *gin.Context) ([]byte, bool) {
	if c == nil {
		return nil, false
	}
	v, ok := c.Get(cachedBodyCtxKey)
	if !ok {
		return nil, false
	}
	b, ok := v.([]byte)
	return b, ok
}

// IsJSONMediaType 精确匹配 application/json 或 *+json，杜绝 */* 误判为 JSON。
func IsJSONMediaType(contentType string) bool {
	if contentType == "" {
		return false
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	mt = strings.ToLower(strings.TrimSpace(mt))
	return mt == "application/json" || strings.HasSuffix(mt, "+json")
}
