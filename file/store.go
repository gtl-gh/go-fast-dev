package file

import (
	"context"
	"io"
)

// ObjectMeta 描述对象元数据。
type ObjectMeta struct {
	Key         string
	Size        int64
	ETag        string
	ContentType string
}

// ObjectStore 定义文件存储后端通用接口（由 LocalStore 与 file/s3store 实现）。
type ObjectStore interface {
	Put(ctx context.Context, key string, r io.Reader, size int64, contentType string) (etag string, err error)
	Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error)
	Delete(ctx context.Context, key string) error
}
