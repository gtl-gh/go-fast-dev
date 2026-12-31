// Package cache 提供内存与 Redis 两种 AdapterCache 实现。
package cache

import (
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/gtl-gh/go-fast-dev/core/storage"
)

type memItem struct {
	val       string
	expiresAt time.Time
}

func (it memItem) expired(now time.Time) bool {
	return !it.expiresAt.IsZero() && now.After(it.expiresAt)
}

// Memory 是并发安全的进程内缓存实现。
type Memory struct {
	mu    sync.RWMutex
	items map[string]memItem
}

var _ storage.AdapterCache = (*Memory)(nil)

// NewMemory 创建内存缓存实例。
func NewMemory() *Memory {
	return &Memory{items: make(map[string]memItem)}
}

// String 返回适配器标识。
func (m *Memory) String() string { return "memory" }

func (m *Memory) hashKey(hk, key string) string { return hk + ":" + key }

// Get 读取键值，不存在或已过期时返回空字符串与 nil。
func (m *Memory) Get(key string) (string, error) {
	now := time.Now()
	m.mu.RLock()
	it, ok := m.items[key]
	m.mu.RUnlock()
	if !ok {
		return "", nil
	}
	if it.expired(now) {
		m.mu.Lock()
		delete(m.items, key)
		m.mu.Unlock()
		return "", nil
	}
	return it.val, nil
}

// Set 写入键值；expire 单位为秒，小于等于 0 表示永不过期。
func (m *Memory) Set(key string, val any, expire int) error {
	var exp time.Time
	if expire > 0 {
		exp = time.Now().Add(time.Duration(expire) * time.Second)
	}
	m.mu.Lock()
	m.items[key] = memItem{val: fmt.Sprint(val), expiresAt: exp}
	m.mu.Unlock()
	return nil
}

// Del 删除指定键。
func (m *Memory) Del(key string) error {
	m.mu.Lock()
	delete(m.items, key)
	m.mu.Unlock()
	return nil
}

// HashGet 读取哈希字段值。
func (m *Memory) HashGet(hk, key string) (string, error) {
	return m.Get(m.hashKey(hk, key))
}

// HashDel 删除哈希字段。
func (m *Memory) HashDel(hk, key string) error {
	return m.Del(m.hashKey(hk, key))
}

// Increase 对整数值自增 1。
func (m *Memory) Increase(key string) error {
	return m.add(key, 1)
}

// Decrease 对整数值自减 1。
func (m *Memory) Decrease(key string) error {
	return m.add(key, -1)
}

func (m *Memory) add(key string, delta int64) error {
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[key]
	var cur int64
	var exp time.Time
	if ok && !it.expired(now) {
		cur, _ = strconv.ParseInt(it.val, 10, 64)
		exp = it.expiresAt
	}
	m.items[key] = memItem{val: strconv.FormatInt(cur+delta, 10), expiresAt: exp}
	return nil
}

// Expire 更新指定键过期时长。
func (m *Memory) Expire(key string, dur time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	it, ok := m.items[key]
	if !ok {
		return nil
	}
	if dur <= 0 {
		delete(m.items, key)
		return nil
	}
	it.expiresAt = time.Now().Add(dur)
	m.items[key] = it
	return nil
}
