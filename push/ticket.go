package push

import (
	"context"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// TicketStore 管理基于 Redis GETDEL 的一次性短时 SSE 握手 Ticket（替代 URL 传递长期 JWT）。
// 并发安全：底层 Redis GETDEL 保证单次消费原子性。
type TicketStore struct {
	client goredis.UniversalClient
	prefix string
	ttl    time.Duration
}

// NewTicketStore 创建一次性 SSE Ticket 存储器。
func NewTicketStore(client goredis.UniversalClient, prefix string, ttl time.Duration) *TicketStore {
	if prefix == "" {
		prefix = "sse:ticket"
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	return &TicketStore{client: client, prefix: prefix, ttl: ttl}
}

// Issue 为已认证用户签发一次性 Ticket。
func (t *TicketStore) Issue(ctx context.Context, userID int64) (string, error) {
	if t.client == nil || userID <= 0 {
		return "", errx.ErrUnauthorized
	}
	ticket := dbx.NewUUIDv7()
	if err := t.client.Set(ctx, t.prefix+":"+ticket, userID, t.ttl).Err(); err != nil {
		return "", err
	}
	return ticket, nil
}

// Consume 使用 Redis GETDEL 原子消费一次性 Ticket，防重放。
func (t *TicketStore) Consume(ctx context.Context, ticket string) (int64, error) {
	if t.client == nil || ticket == "" {
		return 0, errx.ErrUnauthorized
	}
	uid, err := t.client.GetDel(ctx, t.prefix+":"+ticket).Int64()
	if err != nil || uid <= 0 {
		return 0, errx.ErrUnauthorized.WithMessage("SSE 票据无效或已使用")
	}
	return uid, nil
}
