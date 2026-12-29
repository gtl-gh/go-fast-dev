// Command goadmin-example 演示通过 adapter/goadmin 薄桥接层将 go-fast-dev 接入 go-admin-core/v2。
package main

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	corelogger "github.com/go-admin-team/go-admin-core/v2/logger"

	goadmin "github.com/gtl-gh/go-fast-dev/adapter/goadmin"
	"github.com/gtl-gh/go-fast-dev/token"
)

type demoExtConfig struct {
	FeatureEnabled bool `json:"feature_enabled" yaml:"feature_enabled"`
}

var getExtCfg = goadmin.RegisterExtend[demoExtConfig]("go_fast_dev_demo")

type demoAPI struct {
	goadmin.BaseApi
}

func main() {
	sl := slog.New(goadmin.NewSlogHandler(corelogger.DefaultLogger, slog.LevelInfo))
	r := gin.New()
	r.GET("/api/v1/demo", func(c *gin.Context) {
		// 实际场景下由 token.Manager.AuthMiddleware 的 onSuccess 回调调用。
		goadmin.WriteGoAdminContext(c, "sample-access-token", &token.TokenSession{
			UserID:   1,
			Username: "admin",
			RoleID:   1,
			RoleKey:  "admin",
			DeptID:   10,
			DeptName: "总部",
		})
		api := &demoAPI{}
		api.Context = c
		api.SlogLogger = sl
		api.OKOutput(gin.H{"enabled": getExtCfg().FeatureEnabled}, "ok")
	})
	_ = http.StatusOK
	sl.Info("goadmin bridge example router initialized", "routes", len(r.Routes()))
}
