package dbx

import (
	"context"
	"sync"

	"gorm.io/gorm"
)

type afterCommitKey struct{}

type afterCommitQueue struct {
	mu    sync.Mutex
	hooks []func()
}

func (q *afterCommitQueue) add(fn func()) {
	q.mu.Lock()
	q.hooks = append(q.hooks, fn)
	q.mu.Unlock()
}

func (q *afterCommitQueue) flush() {
	q.mu.Lock()
	hooks := q.hooks
	q.hooks = nil
	q.mu.Unlock()
	for _, fn := range hooks {
		if fn != nil {
			fn()
		}
	}
}

// Transaction 包装 gorm.DB.Transaction 并挂载 AfterCommit 钩子队列。
// 仅当数据库事务成功提交后按注册顺序触发全部回调；回滚或返回错误时绝不触发。
func Transaction(ctx context.Context, db *gorm.DB, fn func(txCtx context.Context, tx *gorm.DB) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	q := &afterCommitQueue{}
	txCtx := context.WithValue(ctx, afterCommitKey{}, q)

	if err := db.WithContext(txCtx).Transaction(func(tx *gorm.DB) error {
		return fn(txCtx, tx)
	}); err != nil {
		return err
	}

	// 事务已成功 COMMIT，此时执行缓存失效或事件投递可消除并发读回填脏数据窗口。
	q.flush()
	return nil
}

// AfterCommit 在当前事务成功提交后执行 hook。
// 若 ctx 不在 Transaction 内，则直接同步执行以保证单操作语义一致。
func AfterCommit(ctx context.Context, hook func()) {
	if hook == nil {
		return
	}
	if ctx != nil {
		if q, ok := ctx.Value(afterCommitKey{}).(*afterCommitQueue); ok && q != nil {
			q.add(hook)
			return
		}
	}
	hook()
}
