// Package queue 提供内存与 Redis Stream 两种 AdapterQueue 实现。
package queue

import (
	"sync"

	"github.com/gtl-gh/go-fast-dev/core/storage"
)

// Message 是 storage.Messager 的并发安全默认实现。
type Message struct {
	ID         string
	Stream     string
	Values     map[string]any
	ErrorCount int
	mu         sync.RWMutex
}

var _ storage.Messager = (*Message)(nil)

// GetID 返回消息 ID。
func (m *Message) GetID() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ID
}

// SetID 设置消息 ID。
func (m *Message) SetID(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ID = id
}

// GetStream 返回消息流/主题名。
func (m *Message) GetStream() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.Stream
}

// SetStream 设置消息流/主题名。
func (m *Message) SetStream(stream string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Stream = stream
}

// GetValues 返回消息载荷。
func (m *Message) GetValues() map[string]any {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.Values
}

// SetValues 设置消息载荷。
func (m *Message) SetValues(values map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Values = values
}

// GetPrefix 读取消息前缀元数据。
func (m *Message) GetPrefix() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.Values == nil {
		return ""
	}
	p, _ := m.Values[storage.PrefixKey].(string)
	return p
}

// SetPrefix 设置消息前缀元数据。
func (m *Message) SetPrefix(prefix string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.Values == nil {
		m.Values = make(map[string]any)
	}
	m.Values[storage.PrefixKey] = prefix
}

// SetErrorCount 设置重试错误次数。
func (m *Message) SetErrorCount(count int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.ErrorCount = count
}

// GetErrorCount 返回重试错误次数。
func (m *Message) GetErrorCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ErrorCount
}
