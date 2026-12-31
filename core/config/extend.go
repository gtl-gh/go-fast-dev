package config

import (
	"encoding/json"
	"fmt"
	"sync"
	"sync/atomic"
)

type extendSlot interface {
	apply(data json.RawMessage) error
}

type typedExtendSlot[T any] struct {
	current atomic.Pointer[T]
}

func (s *typedExtendSlot[T]) apply(data json.RawMessage) error {
	v := new(T)
	if err := json.Unmarshal(data, v); err != nil {
		return err
	}
	s.current.Store(v)
	return nil
}

var (
	extendMu      sync.RWMutex
	extendTargets = map[string]extendSlot{}
)

// RegisterExtend 声明 extend: 下的一个命名扩展配置节，并返回无锁原子读取函数。
// 每次配置加载/热重载都会生成全新 *T 快照并原子替换，避免数据竞争。
// 约定仅在 init 阶段调用一次；重复注册同一 key 将直接 panic。
func RegisterExtend[T any](key string) func() *T {
	if key == "" {
		panic("config: RegisterExtend called with an empty key")
	}
	slot := &typedExtendSlot[T]{}
	slot.current.Store(new(T))

	extendMu.Lock()
	defer extendMu.Unlock()
	if _, dup := extendTargets[key]; dup {
		panic("config: RegisterExtend called twice for key \"" + key + "\"")
	}
	extendTargets[key] = slot

	return func() *T { return slot.current.Load() }
}

func applyExtendRaw(rawMap map[string]any) error {
	data, err := json.Marshal(rawMap)
	if err != nil {
		return err
	}
	if ExtendConfig != nil {
		if err := json.Unmarshal(data, ExtendConfig); err != nil {
			return err
		}
	}
	extendMu.RLock()
	slots := make(map[string]extendSlot, len(extendTargets))
	for k, v := range extendTargets {
		slots[k] = v
	}
	extendMu.RUnlock()
	if len(slots) == 0 {
		return nil
	}
	var sections map[string]json.RawMessage
	if err := json.Unmarshal(data, &sections); err != nil {
		return nil
	}
	for key, slot := range slots {
		section, ok := sections[key]
		if !ok {
			continue
		}
		if err := slot.apply(section); err != nil {
			return fmt.Errorf("config: extend section %q: %w", key, err)
		}
	}
	return nil
}
