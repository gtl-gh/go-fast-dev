package redisx

import (
	"context"
	"errors"
	"sync"

	goredis "github.com/redis/go-redis/v9"
)

// Subscribe 订阅指定频道并返回幂等的退订句柄 unsubscribe，调用后保证后台消费协程干净退出。
// 调用方负责在停机时调用返回的 unsubscribe 函数。
func Subscribe(ctx context.Context, client goredis.UniversalClient, channels []string, handler func(channel, payload string)) (func() error, error) {
	if client == nil {
		return nil, errors.New("redisx: nil redis client")
	}
	if len(channels) == 0 {
		return nil, errors.New("redisx: empty subscribe channels")
	}
	if handler == nil {
		return nil, errors.New("redisx: nil subscribe handler")
	}

	ps := client.Subscribe(ctx, channels...)
	// 等待服务端确认订阅就绪，避免调用方返回后立即发布的首条消息丢失。
	if _, err := ps.Receive(ctx); err != nil {
		_ = ps.Close()
		return nil, err
	}

	done := make(chan struct{})
	ch := ps.Channel()
	go func() {
		defer close(done)
		for {
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-ch:
				if !ok {
					return
				}
				handler(msg.Channel, msg.Payload)
			}
		}
	}()

	var (
		once     sync.Once
		closeErr error
	)
	unsubscribe := func() error {
		once.Do(func() {
			closeErr = ps.Close()
			<-done
		})
		return closeErr
	}
	return unsubscribe, nil
}
