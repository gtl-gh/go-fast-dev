// Package casbin 提供基于 casbin/v3 与 gorm-adapter/v3 的 RBAC 执行器初始化与带缓存 KeyMatch2 匹配器。
package casbin

import (
	"errors"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/casbin/casbin/v3"
	"github.com/casbin/casbin/v3/model"
	"github.com/casbin/casbin/v3/persist"
	gormAdapter "github.com/casbin/gorm-adapter/v3"
	"gorm.io/gorm"
)

const (
	keyMatch2CachedName = "keyMatch2Cached"
	keyMatchCacheLimit  = 4096
)

var (
	keyMatchParamRe = regexp.MustCompile(`:[^/]+`)
	keyMatchCache   sync.Map
	keyMatchCount   atomic.Int64
)

// KeyMatch2 判断请求路径 key1 是否匹配包含 `:param` 或 `*` 的路由模板 key2。
// 使用带上限的编译缓存避免每次 Enforce 重复编译正则表达式。
func KeyMatch2(key1, key2 string) (bool, error) {
	if !strings.Contains(key2, ":") && !strings.Contains(key2, "*") {
		return key1 == key2, nil
	}
	if cached, ok := keyMatchCache.Load(key2); ok {
		return cached.(*regexp.Regexp).MatchString(key1), nil
	}
	escaped := strings.ReplaceAll(key2, "/*", "/.*")
	pattern := "^" + keyMatchParamRe.ReplaceAllString(escaped, "[^/]+") + "$"
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false, err
	}
	if keyMatchCount.Load() < keyMatchCacheLimit {
		if _, loaded := keyMatchCache.LoadOrStore(key2, re); !loaded {
			keyMatchCount.Add(1)
		}
	}
	return re.MatchString(key1), nil
}

func keyMatch2Func(args ...any) (any, error) {
	if len(args) != 2 {
		return false, errors.New("keyMatch2Cached requires 2 arguments")
	}
	k1, ok1 := args[0].(string)
	k2, ok2 := args[1].(string)
	if !ok1 || !ok2 {
		return false, errors.New("keyMatch2Cached arguments must be strings")
	}
	return KeyMatch2(k1, k2)
}

var modelText = `
[request_definition]
r = sub, obj, act

[policy_definition]
p = sub, obj, act

[policy_effect]
e = some(where (p.eft == allow))

[matchers]
m = r.sub == p.sub && (keyMatch2Cached(r.obj, p.obj) || keyMatch(r.obj, p.obj)) && (r.act == p.act || p.act == "*")
`

// ReloadInterval 控制 Enforcer 从数据库自动重载策略的周期；设为 0 关闭定时轮询。
var ReloadInterval = time.Minute

var (
	enforcersMu sync.Mutex
	enforcers   = map[string]*casbin.SyncedEnforcer{}
)

func newEnforcer(a persist.Adapter) (*casbin.SyncedEnforcer, error) {
	m, err := model.NewModelFromString(modelText)
	if err != nil {
		return nil, err
	}
	var e *casbin.SyncedEnforcer
	if a == nil {
		e, err = casbin.NewSyncedEnforcer(m)
	} else {
		e, err = casbin.NewSyncedEnforcer(m, a)
	}
	if err != nil {
		return nil, err
	}
	e.AddFunction(keyMatch2CachedName, keyMatch2Func)
	return e, nil
}

// Setup 初始化并缓存指定 key 对应的 Casbin SyncedEnforcer。
// 单库场景传 ""；单测中应传入测试唯一 key 避免复用不同内存库实例。
func Setup(db *gorm.DB, key string) *casbin.SyncedEnforcer {
	enforcersMu.Lock()
	defer enforcersMu.Unlock()

	if e, ok := enforcers[key]; ok {
		return e
	}
	adapter, err := gormAdapter.NewAdapterByDBUseTableName(db, "", "casbin_rule")
	if err != nil && err.Error() != "invalid DDL" {
		panic(err)
	}
	e, err := newEnforcer(adapter)
	if err != nil {
		panic(err)
	}
	if err := e.LoadPolicy(); err != nil {
		panic(err)
	}
	if ReloadInterval > 0 {
		e.StartAutoLoadPolicy(ReloadInterval)
	}
	enforcers[key] = e
	return e
}

// UpdateCallback 供外部 Watcher 回调使用，触发全部已建 Enforcer 重载策略。
func UpdateCallback(_ string) {
	enforcersMu.Lock()
	built := make([]*casbin.SyncedEnforcer, 0, len(enforcers))
	for _, e := range enforcers {
		built = append(built, e)
	}
	enforcersMu.Unlock()
	for _, e := range built {
		_ = e.LoadPolicy()
	}
}
