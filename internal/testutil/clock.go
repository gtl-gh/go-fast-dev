package testutil

import (
	"sync"
	"time"
)

// FakeClock 提供并发安全的可控时钟，避免测试中使用 time.Sleep。
// 并发安全：内部由互斥锁保护。
type FakeClock struct {
	mu  sync.RWMutex
	now time.Time
}

// NewFakeClock 使用指定初始时间创建可控时钟。
func NewFakeClock(initial time.Time) *FakeClock {
	return &FakeClock{now: initial}
}

// Now 返回当前模拟时间。
func (c *FakeClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.now
}

// Advance 将模拟时间向前或向后推进指定时长（支持负数模拟时钟回拨）。
func (c *FakeClock) Advance(d time.Duration) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	return c.now
}

// Set 直接设置当前模拟时间。
func (c *FakeClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}
