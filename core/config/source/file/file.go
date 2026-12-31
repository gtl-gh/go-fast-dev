// Package file 提供基于本地磁盘文件的配置源实现。
package file

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gtl-gh/go-fast-dev/core/config/source"
)

type fileSource struct {
	path string
}

// Option 是配置 fileSource 的函数选项。
type Option func(*fileSource)

// WithPath 指定配置文件路径。
func WithPath(p string) Option {
	return func(s *fileSource) { s.path = p }
}

// NewSource 创建文件配置源。
func NewSource(opts ...Option) source.Source {
	s := &fileSource{}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

func (s *fileSource) Read() (*source.ChangeSet, error) {
	b, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(s.path)), ".")
	if ext == "" {
		ext = "yaml"
	}
	return &source.ChangeSet{
		Data:      b,
		Format:    ext,
		Source:    s.path,
		Timestamp: time.Now(),
	}, nil
}

func (s *fileSource) String() string { return "file:" + s.path }
