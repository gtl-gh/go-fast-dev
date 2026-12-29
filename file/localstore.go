package file

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// LocalStore 是基于安全根目录的纯 Go 本地对象存储驱动（严格防御路径穿越）。
// 并发安全：每个对象独立临时文件原子 Rename。
type LocalStore struct {
	baseDir string
}

// NewLocalStore 创建本地对象存储实例并确保根目录存在。
func NewLocalStore(baseDir string) (*LocalStore, error) {
	abs, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o750); err != nil {
		return nil, err
	}
	return &LocalStore{baseDir: abs}, nil
}

func (s *LocalStore) resolvePath(key string) (string, error) {
	if key == "" || strings.ContainsRune(key, '\x00') {
		return "", errors.New("file: empty or invalid storage key")
	}
	clean := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(key, "/")))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("file: storage key escapes base directory")
	}
	full := filepath.Join(s.baseDir, clean)
	rel, err := filepath.Rel(s.baseDir, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", errors.New("file: storage key escapes base directory")
	}
	return full, nil
}

// Put 流式写入对象并返回 SHA-256 ETag（原子 Rename）。
func (s *LocalStore) Put(_ context.Context, key string, r io.Reader, size int64, _ string) (string, error) {
	target, err := s.resolvePath(key)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".upload-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	h := sha256.New()
	reader := r
	if size > 0 {
		reader = io.LimitReader(r, size)
	}
	if _, err := io.Copy(io.MultiWriter(tmp, h), reader); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmpName, target); err != nil {
		return "", err
	}
	cleanup = false
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Get 打开本地对象流，调用方负责关闭返回流。
func (s *LocalStore) Get(_ context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	target, err := s.resolvePath(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	st, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, ObjectMeta{}, err
	}
	return f, ObjectMeta{Key: key, Size: st.Size()}, nil
}

// Delete 删除本地对象；不存在时返回 nil 保持幂等。
func (s *LocalStore) Delete(_ context.Context, key string) error {
	target, err := s.resolvePath(key)
	if err != nil {
		return err
	}
	err = os.Remove(target)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
