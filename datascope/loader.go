package datascope

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/dbx"
)

// Provider 从数据库加载用户强类型数据权限上下文（实现方内部查表须包 WithIgnoreDataScope(ctx)）。
type Provider interface {
	LoadUserScope(ctx context.Context, userID int64) (*DataScopeContext, error)
}

// Loader 负责强类型 Redis 缓存读写、懒加载与批量失效。
// 并发安全：内部无可变状态。
type Loader struct {
	client   goredis.UniversalClient
	provider Provider
	prefix   string
	ttl      time.Duration
}

// NewLoader 创建数据权限懒加载器。
func NewLoader(client goredis.UniversalClient, provider Provider, prefix string, ttl time.Duration) (*Loader, error) {
	if provider == nil {
		return nil, errors.New("datascope: nil provider")
	}
	if prefix == "" {
		prefix = "ds:user"
	}
	if ttl <= 0 {
		ttl = 30 * time.Minute
	}
	return &Loader{
		client:   client,
		provider: provider,
		prefix:   prefix,
		ttl:      ttl,
	}, nil
}

func (l *Loader) key(userID int64) string {
	return fmt.Sprintf("%s:%d", l.prefix, userID)
}

// Get 懒加载获取用户数据权限上下文：先查请求内缓存 -> 再查 Redis -> 最后回源 Provider（内部自动包裹 IgnoreDataScope）。
func (l *Loader) Get(ctx context.Context, userID int64) (*DataScopeContext, error) {
	if userID <= 0 {
		return nil, nil
	}
	if rc := getRequestCache(ctx); rc != nil && rc.loaded {
		return rc.ctx, nil
	}

	var ds *DataScopeContext
	if l.client != nil {
		raw, err := l.client.Get(ctx, l.key(userID)).Bytes()
		if err == nil {
			var parsed DataScopeContext
			if jErr := json.Unmarshal(raw, &parsed); jErr == nil {
				ds = &parsed
			}
		}
	}

	if ds == nil {
		// 内部回源必须忽略数据权限，避免部门/角色表开启 DataScope 后自锁清空权限。
		loaded, err := l.provider.LoadUserScope(WithIgnoreDataScope(ctx), userID)
		if err != nil {
			return nil, err
		}
		if loaded != nil {
			ds = normalizeContext(loaded)
			if l.client != nil {
				if raw, err := json.Marshal(ds); err == nil {
					_ = l.client.Set(ctx, l.key(userID), raw, l.ttl).Err()
				}
			}
		}
	}

	if rc := getRequestCache(ctx); rc != nil {
		rc.loaded = true
		rc.ctx = ds
	}
	return ds, nil
}

// InvalidateUsers 使用 Pipeline 分批 UNLINK 失效指定用户列表的数据权限缓存。
func (l *Loader) InvalidateUsers(ctx context.Context, userIDs []int64) error {
	if l.client == nil || len(userIDs) == 0 {
		return nil
	}
	const batchSize = 200
	for i := 0; i < len(userIDs); i += batchSize {
		end := i + batchSize
		if end > len(userIDs) {
			end = len(userIDs)
		}
		pipe := l.client.Pipeline()
		for _, uid := range userIDs[i:end] {
			if uid > 0 {
				pipe.Unlink(ctx, l.key(uid))
			}
		}
		if _, err := pipe.Exec(ctx); err != nil {
			return err
		}
	}
	return nil
}

// InvalidateAfterCommit 在事务提交成功后失效相关用户（如部门移动时的旧祖先+新祖先+本部门+子孙）的缓存。
func (l *Loader) InvalidateAfterCommit(ctx context.Context, userIDs []int64) {
	cp := append([]int64(nil), userIDs...)
	dbx.AfterCommit(ctx, func() {
		_ = l.InvalidateUsers(context.Background(), cp)
	})
}

func normalizeContext(ds *DataScopeContext) *DataScopeContext {
	if ds == nil {
		return nil
	}
	cp := *ds
	cp.RoleGrants = make([]RoleScopeGrant, len(ds.RoleGrants))
	for i, g := range ds.RoleGrants {
		g.CustomDepts = dedupSortInt64(g.CustomDepts)
		g.DeptAndChild = dedupSortInt64(g.DeptAndChild)
		cp.RoleGrants[i] = g
	}
	return &cp
}

func dedupSortInt64(in []int64) []int64 {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(in))
	out := make([]int64, 0, len(in))
	for _, v := range in {
		if v <= 0 {
			continue
		}
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
