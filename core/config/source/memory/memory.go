// Package memory 提供基于内存字节切片的配置源实现（如 go:embed 默认配置模板）。
package memory

import (
	"time"

	"github.com/gtl-gh/go-fast-dev/core/config/source"
)

type memorySource struct {
	data   []byte
	format string
}

// Option 是配置 memorySource 的函数选项。
type Option func(*memorySource)

// WithYAML 设置 YAML 格式内存配置内容。
func WithYAML(d []byte) Option {
	return func(s *memorySource) {
		s.data = append([]byte(nil), d...)
		s.format = "yaml"
	}
}

// WithJSON 设置 JSON 格式内存配置内容。
func WithJSON(d []byte) Option {
	return func(s *memorySource) {
		s.data = append([]byte(nil), d...)
		s.format = "json"
	}
}

// NewSource 创建内存配置源。
func NewSource(opts ...Option) source.Source {
	s := &memorySource{format: "yaml"}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

func (s *memorySource) Read() (*source.ChangeSet, error) {
	return &source.ChangeSet{
		Data:      append([]byte(nil), s.data...),
		Format:    s.format,
		Source:    "memory",
		Timestamp: time.Now(),
	}, nil
}

func (s *memorySource) String() string { return "memory" }
