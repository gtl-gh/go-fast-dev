package queue

import (
	"errors"
	"sync"

	"github.com/gtl-gh/go-fast-dev/core/storage"
)

// Memory 是基于内存 Channel 的异步队列实现。
// 并发安全：Shutdown 后立即拒绝新 Append（返回 storage.ErrQueueClosed）并等待所有已入队消息消费完成。
type Memory struct {
	poolSize uint
	mu       sync.RWMutex
	streams  map[string]chan storage.Messager
	funcs    map[string][]storage.ConsumerFunc
	started  bool
	closed   bool
	wg       sync.WaitGroup
}

var _ storage.AdapterQueue = (*Memory)(nil)

// NewMemory 创建指定每流缓冲容量的内存队列。
func NewMemory(poolSize uint) *Memory {
	if poolSize == 0 {
		poolSize = 100
	}
	return &Memory{
		poolSize: poolSize,
		streams:  make(map[string]chan storage.Messager),
		funcs:    make(map[string][]storage.ConsumerFunc),
	}
}

// String 返回适配器标识。
func (m *Memory) String() string { return "memory" }

func (m *Memory) ensureStreamLocked(name string) chan storage.Messager {
	ch, ok := m.streams[name]
	if !ok {
		ch = make(chan storage.Messager, m.poolSize)
		m.streams[name] = ch
	}
	return ch
}

// Append 将消息投入对应流缓冲；队列关闭后返回 storage.ErrQueueClosed，缓冲已满时返回错误。
func (m *Memory) Append(message storage.Messager) error {
	if message == nil {
		return errors.New("queue: nil message")
	}
	stream := message.GetStream()
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return storage.ErrQueueClosed
	}
	ch := m.ensureStreamLocked(stream)
	select {
	case ch <- message:
		m.mu.Unlock()
		return nil
	default:
		m.mu.Unlock()
		return errors.New("queue: memory stream buffer is full")
	}
}

// Register 为指定流注册消费函数；队列启动后若流尚未启动消费则即时启动消费者协程。
func (m *Memory) Register(name string, f storage.ConsumerFunc) {
	if f == nil {
		return
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.funcs[name] = append(m.funcs[name], f)
	ch := m.ensureStreamLocked(name)
	started := m.started
	if started {
		m.startConsumerLocked(ch, f)
	}
	m.mu.Unlock()
}

func (m *Memory) startConsumerLocked(ch chan storage.Messager, f storage.ConsumerFunc) {
	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		for msg := range ch {
			_ = f(msg)
		}
	}()
}

// Run 启动已注册全部消费者的消费协程。
func (m *Memory) Run() {
	m.mu.Lock()
	if m.started || m.closed {
		m.mu.Unlock()
		return
	}
	m.started = true
	for name, list := range m.funcs {
		ch := m.ensureStreamLocked(name)
		for _, f := range list {
			m.startConsumerLocked(ch, f)
		}
	}
	m.mu.Unlock()
}

// Shutdown 幂等关闭队列，拒绝新入队并阻塞等待所有在途及缓冲消息消费结束。
func (m *Memory) Shutdown() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		m.wg.Wait()
		return
	}
	m.closed = true
	for _, ch := range m.streams {
		close(ch)
	}
	m.mu.Unlock()
	m.wg.Wait()
}
