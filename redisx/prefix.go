package redisx

import "strings"

// KeyPrefix 提供可选的全局 Redis Key 前缀隔离辅助。
// 并发安全：值不可变。
type KeyPrefix struct {
	prefix string
}

// NewKeyPrefix 创建带前缀隔离的 Key 构造器（自动去除多余尾部冒号）。
func NewKeyPrefix(prefix string) KeyPrefix {
	return KeyPrefix{prefix: strings.TrimRight(strings.TrimSpace(prefix), ":")}
}

// Apply 为原始 key 附加统一前缀；若前缀为空则原样返回。
func (p KeyPrefix) Apply(key string) string {
	if p.prefix == "" {
		return key
	}
	return p.prefix + ":" + key
}
