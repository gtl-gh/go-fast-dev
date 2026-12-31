// Package storage 定义缓存与异步队列适配器契约及通用错误。
package storage

import (
	"errors"
	"time"
)

// PrefixKey 是消息体中用于携带前缀元数据的保留键名。
const PrefixKey = "__host"

var (
	// ErrQueueAlreadyStarted 表示队列已启动后拒绝再注册新消费者。
	ErrQueueAlreadyStarted = errors.New("storage: queue already started")
	// ErrQueueClosed 表示队列已关闭后拒绝再写入新消息。
	ErrQueueClosed = errors.New("storage: queue closed")
	// ErrNoHandler 表示目标队列流尚未注册消费者处理器。
	ErrNoHandler = errors.New("storage: no handler registered")
)

// AdapterCache 定义统一缓存适配器接口。
type AdapterCache interface {
	String() string
	Get(key string) (string, error)
	Set(key string, val any, expire int) error
	Del(key string) error
	HashGet(hk, key string) (string, error)
	HashDel(hk, key string) error
	Increase(key string) error
	Decrease(key string) error
	Expire(key string, dur time.Duration) error
}

// AdapterQueue 定义异步队列适配器接口。
type AdapterQueue interface {
	String() string
	Append(message Messager) error
	Register(name string, f ConsumerFunc)
	Run()
	Shutdown()
}

// Messager 定义异步队列消息接口。
type Messager interface {
	SetID(string)
	SetStream(string)
	SetValues(map[string]any)
	GetID() string
	GetStream() string
	GetValues() map[string]any
	GetPrefix() string
	SetPrefix(string)
	SetErrorCount(count int)
	GetErrorCount() int
}

// ConsumerFunc 定义队列消息消费回调函数。
type ConsumerFunc func(Messager) error
