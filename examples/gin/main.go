// Command gin-example 演示纯 Gin + GORM 项目（零 go-admin-core/v2 依赖）接入 go-fast-dev 统一管线。
package main

import (
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/desensitize"
	"github.com/gtl-gh/go-fast-dev/errx"
	"github.com/gtl-gh/go-fast-dev/protection"
	"github.com/gtl-gh/go-fast-dev/token"
	"github.com/gtl-gh/go-fast-dev/web"
)

type profileDTO struct {
	UserID int64  `json:"user_id"`
	Phone  string `json:"phone" desensitize:"mobile"`
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	des := desensitize.NewDefault()
	reg := web.NewRoutePolicyRegistry()
	reg.Register(web.RoutePolicy{
		Method:      http.MethodGet,
		Pattern:     "/api/v1/public/items",
		Level:       web.LevelRead,
		Anonymous:   true,
		MaxPageSize: 50,
	})

	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(web.TrustedProxyClientIP(nil))
	r.Use(web.RoutePolicyMetadata(reg))
	r.Use(web.AccessLog(logger))
	r.Use(web.BodyLimitAndOptionalCache(4 << 20))
	r.Use(web.ReadPageSizeGuard(50, web.PageSizeReject))

	r.GET("/api/v1/public/items", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"items": []any{}})
	})
	r.GET("/api/v1/profile", func(c *gin.Context) {
		dto := des.Process(c.Request.Context(), &profileDTO{UserID: 1, Phone: "13800138000"})
		c.JSON(http.StatusOK, gin.H{"data": dto})
	})

	// 以下仅展示组件类型引用（真实运行请注入 Redis 客户端与强随机密钥）。
	_ = token.Config{AccessTTL: 30 * time.Minute, RefreshTTL: 7 * 24 * time.Hour}
	_ = protection.RateLimitConfig{}
	_ = errx.ErrUnauthorized
	logger.Info("pure gin example router initialized", "routes", len(r.Routes()))
}
