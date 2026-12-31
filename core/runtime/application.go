package runtime

import (
	"context"
	"maps"
	"net/http"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"github.com/casbin/casbin/v3"
	"github.com/gin-gonic/gin"
	"github.com/robfig/cron/v3"
	"gorm.io/gorm"

	"github.com/gtl-gh/go-fast-dev/core/logger"
	"github.com/gtl-gh/go-fast-dev/core/storage"
	"github.com/gtl-gh/go-fast-dev/core/storage/queue"
	"github.com/gtl-gh/go-fast-dev/dbx"
)

const phaseCount = 4

type callbackEntry struct {
	fn    func()
	fatal bool
}

type shutdownEntry struct {
	fn    func(context.Context)
	fatal bool
}

type registry struct {
	mu      sync.Mutex
	entries []callbackEntry
	sealed  bool
}

type shutdownRegistry struct {
	mu      sync.Mutex
	entries []shutdownEntry
	sealed  bool
}

// Application 是 Runtime 的默认并发安全实现。
type Application struct {
	mu           sync.RWMutex
	db           *gorm.DB
	dbManager    *dbx.Manager
	enforcer     *casbin.SyncedEnforcer
	crontab      *cron.Cron
	engine       http.Handler
	log          logger.Logger
	middlewares  map[string]any
	cache        storage.AdapterCache
	queue        storage.AdapterQueue
	memoryQueue  storage.AdapterQueue
	before       registry
	appRouters   registry
	phases       [phaseCount]registry
	shutdown     shutdownRegistry
	shuttingDown atomic.Bool
}

var _ Runtime = (*Application)(nil)

// NewConfig 创建已初始化的 Runtime 实例。
func NewConfig() *Application {
	return &Application{
		middlewares: make(map[string]any),
		memoryQueue: queue.NewMemory(100),
	}
}

func (e *Application) logger() logger.Logger {
	e.mu.RLock()
	l := e.log
	e.mu.RUnlock()
	if l != nil {
		return l
	}
	return logger.DefaultLogger
}

func (e *Application) ensureMiddlewareMapLocked() {
	if e.middlewares == nil {
		e.middlewares = make(map[string]any)
	}
}

func (e *Application) ensureQueueLocked() storage.AdapterQueue {
	if e.queue != nil {
		return e.queue
	}
	if e.memoryQueue == nil {
		e.memoryQueue = queue.NewMemory(100)
	}
	return e.memoryQueue
}

// SetDb 设置默认主数据库连接。
func (e *Application) SetDb(db *gorm.DB) {
	e.mu.Lock()
	e.db = db
	e.mu.Unlock()
}

// GetDb 返回默认主数据库连接。
func (e *Application) GetDb() *gorm.DB {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.db
}

// SetDBManager 设置异构多数据源管理器（同时同步默认主库引用）。
func (e *Application) SetDBManager(mgr *dbx.Manager) {
	e.mu.Lock()
	e.dbManager = mgr
	if mgr != nil {
		e.db = mgr.Default()
	}
	e.mu.Unlock()
}

// GetDBManager 返回异构多数据源管理器。
func (e *Application) GetDBManager() *dbx.Manager {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.dbManager
}

// SetCasbin 设置 Casbin 执行器。
func (e *Application) SetCasbin(enforcer *casbin.SyncedEnforcer) {
	e.mu.Lock()
	e.enforcer = enforcer
	e.mu.Unlock()
}

// GetCasbin 返回 Casbin 执行器。
func (e *Application) GetCasbin() *casbin.SyncedEnforcer {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.enforcer
}

// SetCrontab 设置定时任务调度器。
func (e *Application) SetCrontab(crontab *cron.Cron) {
	e.mu.Lock()
	e.crontab = crontab
	e.mu.Unlock()
}

// GetCrontab 返回定时任务调度器。
func (e *Application) GetCrontab() *cron.Cron {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.crontab
}

// SetEngine 设置 HTTP 路由引擎。
func (e *Application) SetEngine(engine http.Handler) {
	e.mu.Lock()
	e.engine = engine
	e.mu.Unlock()
}

// GetEngine 返回 HTTP 路由引擎。
func (e *Application) GetEngine() http.Handler {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.engine
}

// GetRouter 返回 gin.Engine 已注册的全部路由快照。
func (e *Application) GetRouter() []Router {
	e.mu.RLock()
	eng := e.engine
	e.mu.RUnlock()
	ge, ok := eng.(*gin.Engine)
	if !ok || ge == nil {
		return nil
	}
	routes := ge.Routes()
	out := make([]Router, 0, len(routes))
	for _, r := range routes {
		out = append(out, Router{
			HttpMethod:   r.Method,
			RelativePath: r.Path,
			Handler:      r.Handler,
		})
	}
	return out
}

// SetLogger 设置运行时 Logger。
func (e *Application) SetLogger(l logger.Logger) {
	e.mu.Lock()
	e.log = l
	e.mu.Unlock()
}

// GetLogger 返回运行时 Logger。
func (e *Application) GetLogger() logger.Logger {
	return e.logger()
}

// SetMiddleware 注册中间件对象。
func (e *Application) SetMiddleware(key string, mw any) {
	e.mu.Lock()
	e.ensureMiddlewareMapLocked()
	e.middlewares[key] = mw
	e.mu.Unlock()
}

// GetAllMiddleware 返回全部已注册中间件快照。
func (e *Application) GetAllMiddleware() map[string]any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return maps.Clone(e.middlewares)
}

// GetMiddleware 按键名读取中间件对象。
func (e *Application) GetMiddleware(key string) any {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.middlewares[key]
}

// GetHandlerFunc 安全读取 gin.HandlerFunc 类型中间件。
func (e *Application) GetHandlerFunc(key string) (gin.HandlerFunc, bool) {
	v := e.GetMiddleware(key)
	fn, ok := v.(gin.HandlerFunc)
	return fn, ok && fn != nil
}

// SetCacheAdapter 设置缓存适配器。
func (e *Application) SetCacheAdapter(c storage.AdapterCache) {
	e.mu.Lock()
	e.cache = c
	e.mu.Unlock()
}

// GetCacheAdapter 返回缓存适配器。
func (e *Application) GetCacheAdapter() storage.AdapterCache {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.cache
}

// SetQueueAdapter 设置队列适配器。
func (e *Application) SetQueueAdapter(q storage.AdapterQueue) {
	e.mu.Lock()
	e.queue = q
	e.mu.Unlock()
}

// GetQueueAdapter 返回当前队列适配器（未显式配置时回退内存队列）。
func (e *Application) GetQueueAdapter() storage.AdapterQueue {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ensureQueueLocked()
}

// GetQueuePrefix 返回附加前缀封装的队列适配器。
func (e *Application) GetQueuePrefix(prefix string) storage.AdapterQueue {
	q := e.GetQueueAdapter()
	if prefix == "" {
		return q
	}
	return &prefixQueue{prefix: prefix, inner: q}
}

// GetMemoryQueue 返回内存队列适配器。
func (e *Application) GetMemoryQueue(_ string) storage.AdapterQueue {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.memoryQueue == nil {
		e.memoryQueue = queue.NewMemory(100)
	}
	return e.memoryQueue
}

// GetStreamMessage 创建通用队列消息对象。
func (e *Application) GetStreamMessage(id, stream string, value map[string]any) (storage.Messager, error) {
	msg := &queue.Message{}
	msg.SetID(id)
	msg.SetStream(stream)
	msg.SetValues(value)
	return msg, nil
}

type prefixQueue struct {
	prefix string
	inner  storage.AdapterQueue
}

func (p *prefixQueue) String() string { return p.inner.String() }
func (p *prefixQueue) Append(message storage.Messager) error {
	if message != nil {
		message.SetPrefix(p.prefix)
	}
	return p.inner.Append(message)
}
func (p *prefixQueue) Register(name string, f storage.ConsumerFunc) { p.inner.Register(name, f) }
func (p *prefixQueue) Run()                                         { p.inner.Run() }
func (p *prefixQueue) Shutdown()                                    { p.inner.Shutdown() }

func (e *Application) runEntry(entry callbackEntry) {
	defer func() {
		if r := recover(); r != nil {
			if entry.fatal {
				panic(r)
			}
			e.logger().Logf(logger.ErrorLevel, "runtime callback panic recovered: %v\n%s", r, debug.Stack())
		}
	}()
	entry.fn()
}

// SetBefore 注册路由初始化后执行的一次性回调。
func (e *Application) SetBefore(f func()) { e.SetBeforeWith(f) }

// SetBeforeWith 注册带选项的 before 回调。
func (e *Application) SetBeforeWith(f func(), opts ...CallbackOption) {
	if f == nil {
		return
	}
	ent := callbackEntry{fn: f}
	for _, opt := range opts {
		if opt != nil {
			opt(&ent)
		}
	}
	e.before.mu.Lock()
	defer e.before.mu.Unlock()
	if e.before.sealed {
		return
	}
	e.before.entries = append(e.before.entries, ent)
}

// RunBefore 按注册顺序执行 before 回调并封口。
func (e *Application) RunBefore() {
	e.before.mu.Lock()
	if e.before.sealed {
		e.before.mu.Unlock()
		return
	}
	e.before.sealed = true
	snapshot := e.before.entries
	e.before.mu.Unlock()
	for _, ent := range snapshot {
		e.runEntry(ent)
	}
}

// BeforeSealed 报告 before 阶段是否已封口。
func (e *Application) BeforeSealed() bool {
	e.before.mu.Lock()
	defer e.before.mu.Unlock()
	return e.before.sealed
}

// SetAppRouters 注册应用路由初始化回调。
func (e *Application) SetAppRouters(appRouters func()) { e.SetAppRoutersWith(appRouters) }

// SetAppRoutersWith 注册带选项的应用路由初始化回调。
func (e *Application) SetAppRoutersWith(appRouters func(), opts ...CallbackOption) {
	if appRouters == nil {
		return
	}
	ent := callbackEntry{fn: appRouters}
	for _, opt := range opts {
		if opt != nil {
			opt(&ent)
		}
	}
	e.appRouters.mu.Lock()
	defer e.appRouters.mu.Unlock()
	if e.appRouters.sealed {
		return
	}
	e.appRouters.entries = append(e.appRouters.entries, ent)
}

// RunAppRouters 按注册顺序执行应用路由初始化回调并封口。
func (e *Application) RunAppRouters() {
	e.appRouters.mu.Lock()
	if e.appRouters.sealed {
		e.appRouters.mu.Unlock()
		return
	}
	e.appRouters.sealed = true
	snapshot := e.appRouters.entries
	e.appRouters.mu.Unlock()
	for _, ent := range snapshot {
		e.runEntry(ent)
	}
}

// AppRoutersSealed 报告应用路由初始化阶段是否已封口。
func (e *Application) AppRoutersSealed() bool {
	e.appRouters.mu.Lock()
	defer e.appRouters.mu.Unlock()
	return e.appRouters.sealed
}

// SetPhase 注册指定生命周期阶段的回调。
func (e *Application) SetPhase(p Phase, f func(), opts ...CallbackOption) {
	if f == nil {
		return
	}
	i, ok := p.index()
	if !ok {
		e.logger().Logf(logger.ErrorLevel, "runtime: unknown phase %v", p)
		return
	}
	if e.shuttingDown.Load() && p != BeforeExit {
		return
	}
	ent := callbackEntry{fn: f}
	for _, opt := range opts {
		if opt != nil {
			opt(&ent)
		}
	}
	reg := &e.phases[i]
	reg.mu.Lock()
	defer reg.mu.Unlock()
	if reg.sealed && !p.reentrant() {
		return
	}
	reg.entries = append(reg.entries, ent)
}

// RunPhase 执行指定生命周期阶段回调。
func (e *Application) RunPhase(p Phase) {
	i, ok := p.index()
	if !ok {
		e.logger().Logf(logger.ErrorLevel, "runtime: unknown phase %v", p)
		return
	}
	if e.shuttingDown.Load() && p != BeforeExit {
		return
	}
	reg := &e.phases[i]
	reg.mu.Lock()
	if reg.sealed && !p.reentrant() {
		reg.mu.Unlock()
		return
	}
	if !p.reentrant() {
		reg.sealed = true
	}
	snapshot := append([]callbackEntry(nil), reg.entries...)
	reg.mu.Unlock()
	for _, ent := range snapshot {
		e.runEntry(ent)
	}
}

// PhaseSealed 报告指定阶段是否已封口。
func (e *Application) PhaseSealed(p Phase) bool {
	i, ok := p.index()
	if !ok {
		return false
	}
	reg := &e.phases[i]
	reg.mu.Lock()
	defer reg.mu.Unlock()
	return reg.sealed
}

// BeginShutdown 标记应用进入退出流程，后续非 BeforeExit 阶段将不再触发。
func (e *Application) BeginShutdown() {
	e.shuttingDown.Store(true)
}

// SetShutdown 注册 BeforeExit 优雅停机回调（逆序执行）。
func (e *Application) SetShutdown(f func(context.Context), opts ...CallbackOption) {
	if f == nil {
		return
	}
	var dummy callbackEntry
	for _, opt := range opts {
		if opt != nil {
			opt(&dummy)
		}
	}
	e.shutdown.mu.Lock()
	defer e.shutdown.mu.Unlock()
	if e.shutdown.sealed {
		return
	}
	e.shutdown.entries = append(e.shutdown.entries, shutdownEntry{fn: f, fatal: dummy.fatal})
}

// RunShutdown 标记退出并按逆序执行全部停机回调；若 ctx 先超时则返回 ctx.Err()。
func (e *Application) RunShutdown(ctx context.Context) error {
	e.BeginShutdown()
	if ctx == nil {
		ctx = context.Background()
	}
	e.shutdown.mu.Lock()
	if e.shutdown.sealed {
		e.shutdown.mu.Unlock()
		return nil
	}
	e.shutdown.sealed = true
	entries := append([]shutdownEntry(nil), e.shutdown.entries...)
	e.shutdown.mu.Unlock()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := len(entries) - 1; i >= 0; i-- {
			if ctx.Err() != nil {
				return
			}
			ent := entries[i]
			func() {
				defer func() {
					if r := recover(); r != nil {
						if ent.fatal {
							panic(r)
						}
						e.logger().Logf(logger.ErrorLevel, "runtime shutdown panic recovered: %v\n%s", r, debug.Stack())
					}
				}()
				ent.fn(ctx)
			}()
		}
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		select {
		case <-done:
			return nil
		default:
			return ctx.Err()
		}
	}
}
