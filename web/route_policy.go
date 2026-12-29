package web

import (
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

const routePolicyCtxKey = "go_fast_dev_route_policy"

// RoutePolicy 定义单条 (Method, Pattern) 路由的声明式安全策略。
// 废弃路径扫描与 endsWith 猜测，确保 GET /item/:id 匿名绝不影响 DELETE /item/:id 鉴权。
type RoutePolicy struct {
	Method                    string
	Pattern                   string
	Level                     RouteLevel
	Anonymous                 bool
	MaxBodyBytes              int64
	BufferBody                bool
	MaxPageSize               int
	PageSizePolicy            PageSizePolicy
	DisableDefaultIPRateLimit bool
	CustomIPRule              *IPRateLimitRule
}

// RoutePolicyRegistry 维护显式 (Method, Pattern) 策略注册表。
// 并发安全：内部由 RWMutex 保护。
type RoutePolicyRegistry struct {
	mu       sync.RWMutex
	policies map[string]RoutePolicy
}

// NewRoutePolicyRegistry 创建空路由策略注册表。
func NewRoutePolicyRegistry() *RoutePolicyRegistry {
	return &RoutePolicyRegistry{
		policies: make(map[string]RoutePolicy),
	}
}

// Register 注册或覆盖指定 (Method, Pattern) 策略。
func (r *RoutePolicyRegistry) Register(p RoutePolicy) {
	method := strings.ToUpper(strings.TrimSpace(p.Method))
	pattern := strings.TrimSpace(p.Pattern)
	if method == "" || pattern == "" {
		return
	}
	p.Method = method
	p.Pattern = pattern
	r.mu.Lock()
	r.policies[policyKey(method, pattern)] = p
	r.mu.Unlock()
}

// Lookup 精确按 (Method, FullPath) 匹配策略。
func (r *RoutePolicyRegistry) Lookup(method, pattern string) (RoutePolicy, bool) {
	if r == nil {
		return RoutePolicy{}, false
	}
	r.mu.RLock()
	p, ok := r.policies[policyKey(strings.ToUpper(method), pattern)]
	r.mu.RUnlock()
	return p, ok
}

// RoutePolicyMetadata 在 BodyLimit 之前前置 O(1) 绑定当前路由策略到 gin.Context。
func RoutePolicyMetadata(reg *RoutePolicyRegistry) gin.HandlerFunc {
	return func(c *gin.Context) {
		if reg != nil {
			if p, ok := reg.Lookup(c.Request.Method, c.FullPath()); ok {
				c.Set(routePolicyCtxKey, p)
			}
		}
		c.Next()
	}
}

// GetRoutePolicy 从上下文读取已绑定的路由策略。
func GetRoutePolicy(c *gin.Context) (RoutePolicy, bool) {
	if c == nil {
		return RoutePolicy{}, false
	}
	v, ok := c.Get(routePolicyCtxKey)
	if !ok {
		return RoutePolicy{}, false
	}
	p, ok := v.(RoutePolicy)
	return p, ok
}

func policyKey(method, pattern string) string {
	return method + " " + pattern
}
