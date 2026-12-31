// Package source 定义配置源接口（文件源、内存源等）。
package source

import "time"

// ChangeSet 描述一次配置读取快照。
type ChangeSet struct {
	Data      []byte
	Format    string
	Source    string
	Timestamp time.Time
}

// Source 定义配置源读取契约。
type Source interface {
	Read() (*ChangeSet, error)
	String() string
}
