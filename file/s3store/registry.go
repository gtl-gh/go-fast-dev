package s3store

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"golang.org/x/sync/singleflight"
)

// ConfigLoader 按配置键加载最新 S3 配置（通常读加密后的 sys_oss_config）。
type ConfigLoader func(ctx context.Context, configKey string) (Config, error)

type managedStore struct {
	store *Store
	refs  sync.WaitGroup
}

// ClientRegistry 管理多配置 S3 客户端热切换。
// 使用 atomic.Pointer + singleflight 防并发建连；切换时保留旧句柄直到在途请求 drain 完成，绝不强关大文件流。
// 并发安全：全部方法并发安全；停机时调用 Close(ctx) 等待所有在途请求结束。
type ClientRegistry struct {
	loader  ConfigLoader
	mu      sync.RWMutex
	entries map[string]*atomic.Pointer[managedStore]
	retired []*managedStore
	sf      singleflight.Group
}

// NewClientRegistry 创建动态 S3 客户端注册表。
func NewClientRegistry(loader ConfigLoader) (*ClientRegistry, error) {
	if loader == nil {
		return nil, errors.New("s3store: nil config loader")
	}
	return &ClientRegistry{
		loader:  loader,
		entries: make(map[string]*atomic.Pointer[managedStore]),
	}, nil
}

// Acquire 获取指定 configKey 的 Store 句柄及配套 release 回调，保证切换期间在途读写安全。
func (r *ClientRegistry) Acquire(ctx context.Context, configKey string) (*Store, func(), error) {
	ptr := r.getSlot(configKey)
	if ms := ptr.Load(); ms != nil {
		ms.refs.Add(1)
		return ms.store, ms.refs.Done, nil
	}

	val, err, _ := r.sf.Do(configKey, func() (any, error) {
		if existing := ptr.Load(); existing != nil {
			return existing, nil
		}
		cfg, err := r.loader(ctx, configKey)
		if err != nil {
			return nil, err
		}
		store, err := NewStore(cfg)
		if err != nil {
			return nil, err
		}
		ms := &managedStore{store: store}
		ptr.Store(ms)
		return ms, nil
	})
	if err != nil {
		return nil, nil, err
	}
	ms := val.(*managedStore)
	ms.refs.Add(1)
	return ms.store, ms.refs.Done, nil
}

// Invalidate 使指定 configKey 的缓存句柄失效（旧句柄转入 retired 等待在途请求 drain）。
func (r *ClientRegistry) Invalidate(configKey string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if ptr, ok := r.entries[configKey]; ok {
		if old := ptr.Swap(nil); old != nil {
			r.retired = append(r.retired, old)
		}
	}
}

// Close 等待所有活跃及已退役句柄的在途请求 drain 完成，或 ctx 超时返回。
func (r *ClientRegistry) Close(ctx context.Context) error {
	r.mu.Lock()
	all := make([]*managedStore, 0, len(r.retired)+len(r.entries))
	all = append(all, r.retired...)
	r.retired = nil
	for _, ptr := range r.entries {
		if ms := ptr.Swap(nil); ms != nil {
			all = append(all, ms)
		}
	}
	r.mu.Unlock()

	done := make(chan struct{})
	go func() {
		for _, ms := range all {
			ms.refs.Wait()
		}
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *ClientRegistry) getSlot(configKey string) *atomic.Pointer[managedStore] {
	r.mu.RLock()
	ptr, ok := r.entries[configKey]
	r.mu.RUnlock()
	if ok {
		return ptr
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if ptr, ok = r.entries[configKey]; ok {
		return ptr
	}
	ptr = &atomic.Pointer[managedStore]{}
	r.entries[configKey] = ptr
	return ptr
}
