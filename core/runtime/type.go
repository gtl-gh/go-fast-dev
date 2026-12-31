// Package runtime 提供单主库 + 多数据源管理器、Casbin、定时任务、缓存/队列、
// 路由注册、中间件与四阶段生命周期/优雅停机运行时容器。
package runtime

import (
	"context"
	"net/http"

	"github.com/casbin/casbin/v3"
	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
	"gorm.io/gorm"

	"github.com/gtl-gh/go-fast-dev/core/logger"
	"github.com/gtl-gh/go-fast-dev/core/storage"
	"github.com/gtl-gh/go-fast-dev/dbx"
)

// 常用中间件注册键名常量。
const (
	JwtTokenCheck   = "JwtTokenCheck"
	RoleCheck       = "RoleCheck"
	PermissionCheck = "PermissionCheck"
)

// Router 描述单个已注册 HTTP 路由。
type Router struct {
	HttpMethod   string
	RelativePath string
	Handler      string
}

// Routers 描述已注册 HTTP 路由列表。
type Routers struct {
	List []Router
}

// Phase 定义应用生命周期阶段。
type Phase int

const (
	// AfterResource 在数据库、缓存、队列等资源初始化/热重载后执行（可重入）。
	AfterResource Phase = 10
	// BeforeRouter 在创建 HTTP 路由引擎前执行。
	BeforeRouter Phase = 20
	// AfterListen 在监听端口成功绑定并开始接收连接后执行。
	AfterListen Phase = 30
	// BeforeExit 在 HTTP 监听器关闭后、进程退出前逆序执行。
	BeforeExit Phase = 40
)

// String 返回阶段名称。
func (p Phase) String() string {
	switch p {
	case AfterResource:
		return "AfterResource"
	case BeforeRouter:
		return "BeforeRouter"
	case AfterListen:
		return "AfterListen"
	case BeforeExit:
		return "BeforeExit"
	default:
		return "Phase"
	}
}

func (p Phase) index() (int, bool) {
	switch p {
	case AfterResource:
		return 0, true
	case BeforeRouter:
		return 1, true
	case AfterListen:
		return 2, true
	case BeforeExit:
		return 3, true
	default:
		return 0, false
	}
}

func (p Phase) reentrant() bool { return p == AfterResource }

// CallbackOption 配置生命周期回调行为。
type CallbackOption func(*callbackEntry)

// WithFatal 设置回调 panic 时是否终止进程（默认仅记录错误并继续执行其余回调）。
func WithFatal() CallbackOption {
	return func(e *callbackEntry) { e.fatal = true }
}

// Runtime 定义运行时容器契约（单主库 + 命名多数据源管理器）。
type Runtime interface {
	SetDb(db *gorm.DB)
	GetDb() *gorm.DB
	SetDBManager(mgr *dbx.Manager)
	GetDBManager() *dbx.Manager

	SetCasbin(enforcer *casbin.SyncedEnforcer)
	GetCasbin() *casbin.SyncedEnforcer

	SetCrontab(crontab *cron.Cron)
	GetCrontab() *cron.Cron

	SetEngine(engine http.Handler)
	GetEngine() http.Handler
	GetRouter() []Router

	SetLogger(l logger.Logger)
	GetLogger() logger.Logger

	SetMiddleware(key string, mw any)
	GetAllMiddleware() map[string]any
	GetMiddleware(key string) any
	GetHandlerFunc(key string) (gin.HandlerFunc, bool)

	SetCacheAdapter(storage.AdapterCache)
	GetCacheAdapter() storage.AdapterCache

	SetQueueAdapter(storage.AdapterQueue)
	GetQueueAdapter() storage.AdapterQueue
	GetQueuePrefix(prefix string) storage.AdapterQueue
	GetMemoryQueue(prefix string) storage.AdapterQueue
	GetStreamMessage(id, stream string, value map[string]any) (storage.Messager, error)

	SetBefore(f func())
	SetBeforeWith(f func(), opts ...CallbackOption)
	RunBefore()
	BeforeSealed() bool

	SetAppRouters(appRouters func())
	SetAppRoutersWith(appRouters func(), opts ...CallbackOption)
	RunAppRouters()
	AppRoutersSealed() bool

	SetPhase(p Phase, f func(), opts ...CallbackOption)
	RunPhase(p Phase)
	PhaseSealed(p Phase) bool
	BeginShutdown()
	SetShutdown(f func(context.Context), opts ...CallbackOption)
	RunShutdown(ctx context.Context) error
}
