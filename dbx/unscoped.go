package dbx

import (
	"context"

	"gorm.io/gorm"
)

type unscopedKey struct{}

// WithUnscoped 返回标记为忽略软删除条件的子 context。
// 使用不可变 context.WithValue 传递，天然支持嵌套且无并发泄漏风险。
func WithUnscoped(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, unscopedKey{}, true)
}

// IsUnscoped 判断 ctx 是否显式标记为忽略软删除。
func IsUnscoped(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(unscopedKey{}).(bool)
	return v
}

// UnscopedScope 在 ctx 标记忽略软删除时调用 GORM 原生 db.Unscoped()，严禁正则改写 SQL。
func UnscopedScope(ctx context.Context) func(*gorm.DB) *gorm.DB {
	ignore := IsUnscoped(ctx)
	return func(db *gorm.DB) *gorm.DB {
		if ignore {
			return db.Unscoped()
		}
		return db
	}
}
