package datascope

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"gorm.io/gorm"
)

var identRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// ScopeOption 定义 GORM 数据权限过滤选项。
type ScopeOption struct {
	TableAlias string                // 可选表别名，必须匹配安全标识符正则
	DeptCol    string                // 默认 "dept_id"
	UserCol    string                // 默认 "create_by"
	Access     *DataPermissionAccess // 可选：按权限/角色收敛参与计算的角色子集
}

// CustomPolicyHandler 允许业务注册自定义数据权限策略（priority 数值越小优先级越高）。
type CustomPolicyHandler struct {
	Priority int
	Apply    func(db *gorm.DB, ds *DataScopeContext, deptCol, userCol string) *gorm.DB
}

// ReadScope 生成适用于 SELECT 的数据权限 GORM Scope（懒加载 + 括号隔离 OR + Fail-Closed）。
func (l *Loader) ReadScope(ctx context.Context, opt ScopeOption) func(*gorm.DB) *gorm.DB {
	return l.buildScope(ctx, opt)
}

// WriteScope 生成适用于 UPDATE/DELETE 的显式数据权限 GORM Scope（防跨部门 IDOR 写操作）。
func (l *Loader) WriteScope(ctx context.Context, opt ScopeOption) func(*gorm.DB) *gorm.DB {
	return l.buildScope(ctx, opt)
}

func (l *Loader) buildScope(ctx context.Context, opt ScopeOption) func(*gorm.DB) *gorm.DB {
	if IsIgnoreDataScope(ctx) {
		return func(db *gorm.DB) *gorm.DB { return db }
	}
	deptCol := opt.DeptCol
	if deptCol == "" {
		deptCol = "dept_id"
	}
	userCol := opt.UserCol
	if userCol == "" {
		userCol = "create_by"
	}
	if !identRe.MatchString(deptCol) || !identRe.MatchString(userCol) {
		return denyAllScope
	}
	if opt.TableAlias != "" {
		if !identRe.MatchString(opt.TableAlias) {
			return denyAllScope
		}
		deptCol = opt.TableAlias + "." + deptCol
		userCol = opt.TableAlias + "." + userCol
	}

	userID, ok := UserIDFromContext(ctx)
	if !ok {
		// 严格 Fail-Closed：未登录或 ctx 缺失用户 ID 一律附加 1 = 0。
		return denyAllScope
	}
	ds, err := l.Get(ctx, userID)
	if err != nil || ds == nil || ds.UserID <= 0 {
		return denyAllScope
	}
	if ds.IsAdmin {
		return func(db *gorm.DB) *gorm.DB { return db }
	}

	grants := filterGrants(ds.RoleGrants, opt.Access)
	if len(grants) == 0 {
		return denyAllScope
	}

	hasAll := false
	includeSelf := false
	deptSet := make(map[int64]struct{})
	for _, g := range grants {
		switch g.Scope {
		case ScopeAll:
			hasAll = true
		case ScopeCustom:
			for _, id := range g.CustomDepts {
				deptSet[id] = struct{}{}
			}
		case ScopeDept:
			if ds.DeptID > 0 {
				deptSet[ds.DeptID] = struct{}{}
			}
		case ScopeDeptAndChild:
			if ds.DeptID > 0 {
				deptSet[ds.DeptID] = struct{}{}
			}
			for _, id := range g.DeptAndChild {
				deptSet[id] = struct{}{}
			}
		case ScopeSelf:
			includeSelf = true
		case ScopeDeptAndChildOrSelf:
			if ds.DeptID > 0 {
				deptSet[ds.DeptID] = struct{}{}
			}
			for _, id := range g.DeptAndChild {
				deptSet[id] = struct{}{}
			}
			includeSelf = true
		}
	}

	if hasAll {
		return func(db *gorm.DB) *gorm.DB { return db }
	}

	deptIDs := make([]int64, 0, len(deptSet))
	for id := range deptSet {
		if id > 0 {
			deptIDs = append(deptIDs, id)
		}
	}
	if len(deptIDs) == 0 && !includeSelf {
		return denyAllScope
	}

	return func(db *gorm.DB) *gorm.DB {
		// 使用独立 Session 构造子条件，保证外层 AND 优先级不被内部 OR 破坏。
		sub := db.Session(&gorm.Session{NewDB: true})
		var conds []string
		var args []any

		if len(deptIDs) > 0 {
			// 超过 500 个部门时分片 OR 拼接，规避单条 IN 过长限制。
			const chunkSize = 500
			for i := 0; i < len(deptIDs); i += chunkSize {
				end := i + chunkSize
				if end > len(deptIDs) {
					end = len(deptIDs)
				}
				conds = append(conds, fmt.Sprintf("%s IN ?", deptCol))
				args = append(args, deptIDs[i:end])
			}
		}
		if includeSelf {
			conds = append(conds, fmt.Sprintf("%s = ?", userCol))
			args = append(args, ds.UserID)
		}
		expr := strings.Join(conds, " OR ")
		return db.Where(sub.Where(expr, args...))
	}
}

func filterGrants(grants []RoleScopeGrant, access *DataPermissionAccess) []RoleScopeGrant {
	// 未传 Access 时兼容单角色/全角色合并语义。
	if access == nil || (len(access.RequiredPerms) == 0 && len(access.RequiredRoles) == 0) {
		return grants
	}
	out := make([]RoleScopeGrant, 0, len(grants))
	for _, g := range grants {
		if matchAny(g.RoleKey, access.RequiredRoles) || intersectAny(g.Perms, access.RequiredPerms) {
			out = append(out, g)
		}
	}
	return out
}

func matchAny(val string, targets []string) bool {
	if val == "" {
		return false
	}
	for _, t := range targets {
		if val == t {
			return true
		}
	}
	return false
}

func intersectAny(a, b []string) bool {
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	set := make(map[string]struct{}, len(a))
	for _, x := range a {
		set[x] = struct{}{}
	}
	for _, y := range b {
		if _, ok := set[y]; ok {
			return true
		}
	}
	return false
}

func denyAllScope(db *gorm.DB) *gorm.DB {
	return db.Where("1 = 0")
}
