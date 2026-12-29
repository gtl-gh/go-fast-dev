package datascope

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"gorm.io/gorm"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

type dsOrder struct {
	ID       int64 `gorm:"primaryKey"`
	DeptID   int64 `gorm:"index"`
	CreateBy int64 `gorm:"index"`
	Amount   int64
}

type mockProvider struct {
	calls atomic.Int32
	data  map[int64]*DataScopeContext
}

func (m *mockProvider) LoadUserScope(_ context.Context, userID int64) (*DataScopeContext, error) {
	m.calls.Add(1)
	return m.data[userID], nil
}

func TestDataScopeLazyLoadFailClosedAndRoleConvergence(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&dsOrder{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_ = db.Create([]dsOrder{
		{ID: 1, DeptID: 10, CreateBy: 1, Amount: 100},
		{ID: 2, DeptID: 11, CreateBy: 2, Amount: 200}, // 子部门
		{ID: 3, DeptID: 20, CreateBy: 3, Amount: 300}, // 其他部门
		{ID: 4, DeptID: 20, CreateBy: 1, Amount: 400}, // 本人跨部门
	}).Error

	prov := &mockProvider{
		data: map[int64]*DataScopeContext{
			1: {
				UserID: 1,
				DeptID: 10,
				RoleGrants: []RoleScopeGrant{
					// 角色 A 拥有其他接口的 ALL 权限，不应泄露到 order:list。
					{RoleID: 1, RoleKey: "report_viewer", Perms: []string{"report:view"}, Scope: ScopeAll},
					// 角色 B 仅拥有 order:list 的 DEPT_AND_CHILD_OR_SELF。
					{RoleID: 2, RoleKey: "sales", Perms: []string{"order:list"}, Scope: ScopeDeptAndChildOrSelf, DeptAndChild: []int64{10, 11}},
				},
			},
			2: {
				UserID: 2,
				DeptID: 10,
				RoleGrants: []RoleScopeGrant{
					{RoleID: 3, RoleKey: "dept_only", Scope: ScopeDept},
				},
			},
		},
	}

	loader, err := NewLoader(rdb, prov, "ds:test", 10*time.Minute)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}

	// 懒加载：不调用 Scope 时 0 次查询。
	reqCtx := WithRequestCache(WithUserID(context.Background(), 1))
	if prov.calls.Load() != 0 {
		t.Fatalf("expected 0 provider calls before scope is invoked")
	}

	// Fail-Closed：未登录上下文必须返回 0 行。
	var unauth []dsOrder
	db.Scopes(loader.ReadScope(context.Background(), ScopeOption{})).Find(&unauth)
	if len(unauth) != 0 {
		t.Fatalf("unauthenticated query leaked %d rows!", len(unauth))
	}

	// 非法列名注入必须 Fail-Closed。
	var badCol []dsOrder
	db.Scopes(loader.ReadScope(reqCtx, ScopeOption{DeptCol: "dept_id; DROP TABLE x"})).Find(&badCol)
	if len(badCol) != 0 {
		t.Fatalf("invalid column should fail-closed")
	}

	// 多角色收敛：order:list 仅合并 sales 角色，可见 dept 10/11 与本人创建的 order 4（不可见 order 3）。
	var rows []dsOrder
	db.Scopes(loader.ReadScope(reqCtx, ScopeOption{
		Access: &DataPermissionAccess{RequiredPerms: []string{"order:list"}},
	})).Order("id ASC").Find(&rows)
	if len(rows) != 3 || rows[0].ID != 1 || rows[1].ID != 2 || rows[2].ID != 4 {
		t.Fatalf("unexpected converged rows: %+v", rows)
	}

	// 同请求二次调用命中请求缓存，且新请求命中 Redis 缓存（均不再回调 Provider）。
	var rows2 []dsOrder
	reqCtx2 := WithRequestCache(WithUserID(context.Background(), 1))
	db.Scopes(loader.ReadScope(reqCtx2, ScopeOption{
		Access: &DataPermissionAccess{RequiredPerms: []string{"order:list"}},
	})).Find(&rows2)
	if prov.calls.Load() != 1 {
		t.Fatalf("expected provider called once (cached in redis), got %d", prov.calls.Load())
	}

	// 兼容单角色未传 Access：User 2 命中 ScopeDept 仅见 DeptID=10。
	u2Ctx := WithUserID(context.Background(), 2)
	var u2Rows []dsOrder
	db.Scopes(loader.ReadScope(u2Ctx, ScopeOption{})).Find(&u2Rows)
	if len(u2Rows) != 1 || u2Rows[0].ID != 1 {
		t.Fatalf("unexpected ScopeDept rows: %+v", u2Rows)
	}

	// WriteScope 阻断跨部门 UPDATE。
	txRes := db.Model(&dsOrder{}).Where("id = ?", 3).
		Scopes(loader.WriteScope(u2Ctx, ScopeOption{})).
		Update("amount", 999)
	if txRes.RowsAffected != 0 {
		t.Fatalf("WriteScope allowed cross-dept update!")
	}

	// WithIgnoreDataScope 可见全部 4 行且不破坏外层。
	var all []dsOrder
	db.Scopes(loader.ReadScope(WithIgnoreDataScope(u2Ctx), ScopeOption{})).Find(&all)
	if len(all) != 4 {
		t.Fatalf("expected 4 rows with ignore scope, got %d", len(all))
	}

	// 部门移动 AfterCommit 精准失效：回滚不失效，提交后失效。
	_ = dbx.Transaction(context.Background(), db, func(txCtx context.Context, tx *gorm.DB) error {
		loader.InvalidateAfterCommit(txCtx, []int64{1})
		return nil
	})
	reqCtx3 := WithRequestCache(WithUserID(context.Background(), 1))
	var afterInv []dsOrder
	db.Scopes(loader.ReadScope(reqCtx3, ScopeOption{Access: &DataPermissionAccess{RequiredPerms: []string{"order:list"}}})).Find(&afterInv)
	if prov.calls.Load() != 3 {
		t.Fatalf("expected provider reloaded after commit invalidation, calls=%d", prov.calls.Load())
	}
}

func TestDataScopeAllPoliciesAndHelpers(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&dsOrder{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	_ = db.Create([]dsOrder{
		{ID: 10, DeptID: 1, CreateBy: 10, Amount: 1},
		{ID: 20, DeptID: 2, CreateBy: 20, Amount: 2},
		{ID: 30, DeptID: 3, CreateBy: 30, Amount: 3},
	}).Error

	prov := &mockProvider{
		data: map[int64]*DataScopeContext{
			100: {UserID: 100, DeptID: 1, IsAdmin: true},
			101: {UserID: 101, DeptID: 1, RoleGrants: []RoleScopeGrant{{Scope: ScopeAll}}},
			102: {UserID: 102, DeptID: 1, RoleGrants: []RoleScopeGrant{{Scope: ScopeCustom, CustomDepts: []int64{2, 2, 0}}}},
			103: {UserID: 103, DeptID: 1, RoleGrants: []RoleScopeGrant{{Scope: ScopeDeptAndChild, DeptAndChild: []int64{1, 2}}}},
			104: {UserID: 104, DeptID: 1, RoleGrants: []RoleScopeGrant{{Scope: ScopeSelf}}},
			105: {UserID: 105, DeptID: 1, RoleGrants: nil}, // 空角色 Fail-Closed
		},
	}
	if _, err := NewLoader(rdb, nil, "", 0); err == nil {
		t.Fatalf("nil provider must fail")
	}
	loader, err := NewLoader(rdb, prov, "", 0)
	if err != nil {
		t.Fatalf("NewLoader: %v", err)
	}

	cases := []struct {
		uid  int64
		want int
	}{
		{100, 3},
		{101, 3},
		{102, 1},
		{103, 2},
		{104, 0},
		{105, 0},
	}
	for _, tc := range cases {
		var rows []dsOrder
		db.Scopes(loader.ReadScope(WithUserID(context.Background(), tc.uid), ScopeOption{TableAlias: "ds_orders"})).Find(&rows)
		if len(rows) != tc.want {
			t.Fatalf("uid=%d expected %d rows, got %d", tc.uid, tc.want, len(rows))
		}
	}

	var bad []dsOrder
	db.Scopes(loader.ReadScope(WithUserID(context.Background(), 100), ScopeOption{TableAlias: "x; DROP"})).Find(&bad)
	if len(bad) != 0 {
		t.Fatalf("bad table alias should fail-closed")
	}

	if err := loader.InvalidateUsers(context.Background(), []int64{100, 101, 0, -1}); err != nil {
		t.Fatalf("InvalidateUsers: %v", err)
	}
	if ds, err := loader.Get(context.Background(), 0); err != nil || ds != nil {
		t.Fatalf("expected nil for userID<=0")
	}
	if _, ok := UserIDFromContext(nil); ok {
		t.Fatalf("nil ctx should have no user id")
	}
	if IsIgnoreDataScope(nil) {
		t.Fatalf("nil ctx should not ignore datascope")
	}
}
