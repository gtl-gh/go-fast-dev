package push

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/errx"
	"github.com/gtl-gh/go-fast-dev/redisx"
)

// Client 表示单个 SSE 长连接会话（connID 独立于登录 Token）。
type Client struct {
	ID     string
	UserID int64
	sendCh chan []byte
	done   chan struct{}
	once   sync.Once
}

func (c *Client) close() {
	c.once.Do(func() {
		close(c.done)
	})
}

// Hub 管理全部活跃 SSE 连接并支持 Redis Pub/Sub 跨实例广播。
// 并发安全：连接映射由单个互斥锁保护，注销时严格比对指针防止异步回调误删新连接。
type Hub struct {
	cfg    Config
	logger *slog.Logger
	hooks  Hooks

	mu     sync.Mutex
	conns  map[int64]map[string]*Client
	total  int
	closed bool

	unsub func() error
	wg    sync.WaitGroup
}

// NewHub 创建 SSE Hub。
func NewHub(cfg Config, logger *slog.Logger, hooks Hooks) (*Hub, error) {
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		cfg:    cfg,
		logger: logger,
		hooks:  hooks,
		conns:  make(map[int64]map[string]*Client),
	}, nil
}

// Register 为指定用户注册新连接，强制检查单用户与全局连接上限。
func (h *Hub) Register(userID int64) (*Client, error) {
	if userID <= 0 {
		return nil, errx.ErrUnauthorized
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil, errx.ErrInternal.WithMessage("推送服务正在关闭")
	}
	if h.total >= h.cfg.MaxTotalConns {
		return nil, errx.ErrTooManyRequests.WithMessage("系统连接数已达上限")
	}
	userMap := h.conns[userID]
	if len(userMap) >= h.cfg.MaxConnsPerUser {
		return nil, errx.ErrTooManyRequests.WithMessage("当前用户连接数已达上限")
	}
	if userMap == nil {
		userMap = make(map[string]*Client)
		h.conns[userID] = userMap
	}
	c := &Client{
		ID:     dbx.NewUUIDv7(),
		UserID: userID,
		sendCh: make(chan []byte, h.cfg.SendBufferSize),
		done:   make(chan struct{}),
	}
	userMap[c.ID] = c
	h.total++
	if h.hooks.OnConnectChange != nil {
		h.hooks.OnConnectChange(h.total)
	}
	return c, nil
}

// Unregister 在单锁内精确比对指针注销连接并清理空用户 map。
func (h *Hub) Unregister(c *Client) {
	if c == nil {
		return
	}
	c.close()
	h.mu.Lock()
	defer h.mu.Unlock()
	userMap := h.conns[c.UserID]
	if userMap == nil {
		return
	}
	if cur, ok := userMap[c.ID]; ok && cur == c {
		delete(userMap, c.ID)
		h.total--
		if len(userMap) == 0 {
			delete(h.conns, c.UserID)
		}
		if h.hooks.OnConnectChange != nil {
			h.hooks.OnConnectChange(h.total)
		}
	}
}

// SendToUser 非阻塞向指定用户的全部连接发送消息；缓冲区满的慢消费者将被直接驱逐。
func (h *Hub) SendToUser(userID int64, msg PushMessage) int {
	frame, err := formatSSEFrame(msg)
	if err != nil {
		return 0
	}
	var slow []*Client
	sent := 0

	h.mu.Lock()
	for _, c := range h.conns[userID] {
		select {
		case c.sendCh <- frame:
			sent++
		default:
			slow = append(slow, c)
		}
	}
	h.mu.Unlock()

	for _, c := range slow {
		h.Unregister(c)
		if h.hooks.OnSlowEvicted != nil {
			h.hooks.OnSlowEvicted(c.UserID, c.ID)
		}
	}
	return sent
}

// Broadcast 非阻塞向全服连接广播消息并驱逐慢消费者。
func (h *Hub) Broadcast(msg PushMessage) int {
	frame, err := formatSSEFrame(msg)
	if err != nil {
		return 0
	}
	var slow []*Client
	sent := 0

	h.mu.Lock()
	for _, userMap := range h.conns {
		for _, c := range userMap {
			select {
			case c.sendCh <- frame:
				sent++
			default:
				slow = append(slow, c)
			}
		}
	}
	h.mu.Unlock()

	for _, c := range slow {
		h.Unregister(c)
		if h.hooks.OnSlowEvicted != nil {
			h.hooks.OnSlowEvicted(c.UserID, c.ID)
		}
	}
	return sent
}

// TotalConns 返回当前活跃总连接数。
func (h *Hub) TotalConns() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.total
}

// AttachPubSub 订阅 Redis Pub/Sub 频道实现跨实例消息路由。
func (h *Hub) AttachPubSub(ctx context.Context, client goredis.UniversalClient) error {
	unsub, err := redisx.Subscribe(ctx, client, []string{h.cfg.PubSubChannel}, func(_, payload string) {
		var env pubsubEnvelope
		if err := json.Unmarshal([]byte(payload), &env); err != nil {
			return
		}
		if env.TargetUserID > 0 {
			h.SendToUser(env.TargetUserID, env.Message)
		} else {
			h.Broadcast(env.Message)
		}
	})
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.unsub = unsub
	h.mu.Unlock()
	return nil
}

type pubsubEnvelope struct {
	TargetUserID int64       `json:"target_user_id,omitempty"`
	Message      PushMessage `json:"message"`
}

// PublishCluster 通过 Redis Pub/Sub 向集群所有实例投递消息（TargetUserID==0 表示全服广播）。
func (h *Hub) PublishCluster(ctx context.Context, client goredis.UniversalClient, targetUserID int64, msg PushMessage) error {
	if msg.MessageID == "" {
		msg.MessageID = dbx.NewUUIDv7()
	}
	if msg.Timestamp == 0 {
		msg.Timestamp = time.Now().UnixMilli()
	}
	raw, err := json.Marshal(pubsubEnvelope{TargetUserID: targetUserID, Message: msg})
	if err != nil {
		return err
	}
	return client.Publish(ctx, h.cfg.PubSubChannel, raw).Err()
}

// Close 退订 Pub/Sub 并优雅关闭所有活跃 SSE 连接与写协程。
func (h *Hub) Close(ctx context.Context) error {
	h.mu.Lock()
	h.closed = true
	unsub := h.unsub
	h.unsub = nil
	all := make([]*Client, 0, h.total)
	for _, userMap := range h.conns {
		for _, c := range userMap {
			all = append(all, c)
		}
	}
	h.conns = make(map[int64]map[string]*Client)
	h.total = 0
	h.mu.Unlock()

	for _, c := range all {
		c.close()
	}
	var unsubErr error
	if unsub != nil {
		unsubErr = unsub()
	}

	done := make(chan struct{})
	go func() {
		h.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return unsubErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
