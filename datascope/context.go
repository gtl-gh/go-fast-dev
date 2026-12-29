package datascope

import "context"

// ScopeType 定义 6 种标准数据权限策略。
type ScopeType string

const (
	ScopeAll                ScopeType = "ALL"
	ScopeCustom             ScopeType = "CUSTOM"
	ScopeDept               ScopeType = "DEPT"
	ScopeDeptAndChild       ScopeType = "DEPT_AND_CHILD"
	ScopeSelf               ScopeType = "SELF"
	ScopeDeptAndChildOrSelf ScopeType = "DEPT_AND_CHILD_OR_SELF"
)

// RoleScopeGrant 描述单个角色的数据权限授予快照。
type RoleScopeGrant struct {
	RoleID       int64     `json:"role_id"`
	RoleKey      string    `json:"role_key"`
	Perms        []string  `json:"perms,omitempty"`
	Scope        ScopeType `json:"scope"`
	CustomDepts  []int64   `json:"custom_depts,omitempty"`
	DeptAndChild []int64   `json:"dept_and_child,omitempty"`
}

// DataScopeContext 是强类型序列化的用户数据权限缓存模型（杜绝弱类型断言导致 deptId 变 nil）。
type DataScopeContext struct {
	UserID     int64            `json:"user_id"`
	DeptID     int64            `json:"dept_id"`
	IsAdmin    bool             `json:"is_admin"`
	RoleGrants []RoleScopeGrant `json:"role_grants"`
}

// DataPermissionAccess 按当前接口所需权限或角色收敛参与计算的角色子集，防多角色跨接口继承 ALL。
type DataPermissionAccess struct {
	RequiredPerms []string
	RequiredRoles []string
}

type (
	ignoreKey struct{}
	userIDKey struct{}
	cachedKey struct{}
)

// WithIgnoreDataScope 返回忽略数据权限的子 context（不可变，支持任意嵌套）。
func WithIgnoreDataScope(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ignoreKey{}, true)
}

// IsIgnoreDataScope 判断 ctx 是否标记忽略数据权限。
func IsIgnoreDataScope(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ignoreKey{}).(bool)
	return v
}

// WithUserID 将当前已认证用户 ID 注入 ctx 供懒加载读取。
func WithUserID(ctx context.Context, userID int64) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, userIDKey{}, userID)
}

// UserIDFromContext 读取 ctx 中的用户 ID。
func UserIDFromContext(ctx context.Context) (int64, bool) {
	if ctx == nil {
		return 0, false
	}
	v, ok := ctx.Value(userIDKey{}).(int64)
	return v, ok && v > 0
}

type requestCache struct {
	loaded bool
	ctx    *DataScopeContext
}

// WithRequestCache 为单次 HTTP 请求挂载懒加载槽位，避免同请求多次调用 Scope 重复查 Redis。
func WithRequestCache(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, cachedKey{}, &requestCache{})
}

func getRequestCache(ctx context.Context) *requestCache {
	if ctx == nil {
		return nil
	}
	rc, _ := ctx.Value(cachedKey{}).(*requestCache)
	return rc
}
