package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/core/logger"
	"github.com/gtl-gh/go-fast-dev/core/storage"
)

const redisPayloadField = "payload"

// Redis 是基于 Redis Streams 的 AdapterQueue 实现。
// 语义约束：消费者必须在 Run 启动前完成 Register；Run 启动后再 Register 将被拒绝并记录错误日志，
// 且对应未注册消费者组的主题在 Append 时返回错误。
type Redis struct {
	client    goredis.UniversalClient
	group     string
	keyPrefix string
	consumer  string

	mu        sync.Mutex
	handlers  map[string][]storage.ConsumerFunc
	started   bool
	closed    bool
	cancel    context.CancelFunc
	wg        sync.WaitGroup
	runCtx    context.Context
	closeOnce sync.Once
}

var _ storage.AdapterQueue = (*Redis)(nil)

// NewRedis 创建 Redis Streams 队列适配器。
func NewRedis(client goredis.UniversalClient, group, keyPrefix string) *Redis {
	if group == "" {
		group = "default"
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Redis{
		client:    client,
		group:     group,
		keyPrefix: keyPrefix,
		consumer:  fmt.Sprintf("%s-%d", group, time.Now().UnixNano()),
		handlers:  make(map[string][]storage.ConsumerFunc),
		runCtx:    ctx,
		cancel:    cancel,
	}
}

func (r *Redis) streamKey(stream string) string {
	if r.keyPrefix == "" {
		return stream
	}
	return r.keyPrefix + ":" + stream
}

// String 返回适配器标识。
func (r *Redis) String() string { return "redis" }

// Register 注册消费者；若队列已启动则拒绝并记录错误日志。
func (r *Redis) Register(name string, f storage.ConsumerFunc) {
	if f == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return
	}
	if r.started {
		logger.Errorf("queue/redis: %v (stream=%s)", storage.ErrQueueAlreadyStarted, name)
		return
	}
	r.handlers[name] = append(r.handlers[name], f)
}

// Append 将消息写入 Redis Stream；若未注册该主题或队列已关闭则返回错误。
func (r *Redis) Append(message storage.Messager) error {
	if message == nil {
		return errors.New("queue: nil message")
	}
	stream := message.GetStream()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return storage.ErrQueueClosed
	}
	_, hasHandler := r.handlers[stream]
	r.mu.Unlock()
	if !hasHandler {
		return fmt.Errorf("%w: stream %q", storage.ErrNoHandler, stream)
	}
	raw, err := json.Marshal(message.GetValues())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return r.client.XAdd(ctx, &goredis.XAddArgs{
		Stream: r.streamKey(stream),
		Values: map[string]any{redisPayloadField: string(raw)},
	}).Err()
}

// Run 创建消费组并阻塞消费直至 Shutdown。
func (r *Redis) Run() {
	r.mu.Lock()
	if r.started || r.closed {
		r.mu.Unlock()
		return
	}
	r.started = true
	snapshot := make(map[string][]storage.ConsumerFunc, len(r.handlers))
	for k, v := range r.handlers {
		snapshot[k] = append([]storage.ConsumerFunc(nil), v...)
	}
	ctx := r.runCtx
	r.mu.Unlock()

	for stream, fns := range snapshot {
		key := r.streamKey(stream)
		_ = r.client.XGroupCreateMkStream(ctx, key, r.group, "$").Err()
		for _, fn := range fns {
			r.wg.Add(1)
			go r.consumeLoop(ctx, stream, key, fn)
		}
	}
	r.wg.Wait()
}

func (r *Redis) consumeLoop(ctx context.Context, stream, key string, fn storage.ConsumerFunc) {
	defer r.wg.Done()
	for {
		if ctx.Err() != nil {
			return
		}
		res, err := r.client.XReadGroup(ctx, &goredis.XReadGroupArgs{
			Group:    r.group,
			Consumer: r.consumer,
			Streams:  []string{key, ">"},
			Count:    16,
			Block:    200 * time.Millisecond,
		}).Result()
		if err != nil {
			if errors.Is(err, goredis.Nil) || ctx.Err() != nil {
				continue
			}
			time.Sleep(50 * time.Millisecond)
			continue
		}
		for _, s := range res {
			for _, xm := range s.Messages {
				msg := &Message{ID: xm.ID, Stream: stream}
				if raw, ok := xm.Values[redisPayloadField].(string); ok && raw != "" {
					var vals map[string]any
					if err := json.Unmarshal([]byte(raw), &vals); err == nil {
						msg.Values = vals
					}
				}
				if err := fn(msg); err == nil {
					ackCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					_ = r.client.XAck(ackCtx, key, r.group, xm.ID).Err()
					cancel()
				}
			}
		}
	}
}

// Shutdown 幂等停止所有消费协程并拒绝新 Append。
func (r *Redis) Shutdown() {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		r.cancel()
		r.wg.Wait()
	})
}
