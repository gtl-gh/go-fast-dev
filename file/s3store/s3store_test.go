package s3store

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
)

func TestStorePutGetDeletePresignAndRegistryHotReload(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	var mu sync.Mutex
	objs := make(map[string][]byte)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			objs[r.URL.Path] = body
			w.Header().Set("ETag", `"etag-123"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			data, ok := objs[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(data)
		case http.MethodDelete:
			delete(objs, r.URL.Path)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	cfg := Config{
		Endpoint:       srv.URL,
		Region:         "us-east-1",
		Bucket:         "demo",
		AccessKey:      "ak-test",
		SecretKey:      "sk-test-secret",
		ForcePathStyle: true,
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	if store.Config().AccessPolicy != AccessPrivate {
		t.Fatalf("default AccessPolicy must be PRIVATE")
	}

	ctx := context.Background()
	etag, err := store.Put(ctx, "a/b.txt", bytes.NewReader([]byte("hello-s3")), 8, "text/plain")
	if err != nil || etag != "etag-123" {
		t.Fatalf("Put failed: etag=%q err=%v", etag, err)
	}
	rc, meta, err := store.Get(ctx, "a/b.txt")
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "hello-s3" || meta.Size != 8 {
		t.Fatalf("Get mismatch: %q meta=%+v", string(got), meta)
	}
	if err := store.Delete(ctx, "a/b.txt"); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}

	// 验证自定义域名无桶名预签名与 PostPolicy 条件锁定。
	cfgCustom := cfg
	cfgCustom.CustomDomain = "https://cdn.example.com"
	cs, _ := NewStore(cfgCustom)
	presigned, err := cs.PresignGet(ctx, "files/report.pdf", 5*time.Minute)
	if err != nil || !strings.HasPrefix(presigned, "https://cdn.example.com/files/report.pdf") || !strings.Contains(presigned, "X-Amz-Signature=") {
		t.Fatalf("unexpected custom domain presigned URL: %q err=%v", presigned, err)
	}
	if strings.Contains(presigned, "/demo/") {
		t.Fatalf("custom domain presign must not inject bucket name: %q", presigned)
	}

	pp, err := cs.PresignPostPolicy("files/u1.png", "image/png", 1, 1024, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignPostPolicy: %v", err)
	}
	rawPolicy, err := base64.StdEncoding.DecodeString(pp.Fields["policy"])
	if err != nil {
		t.Fatalf("decode policy: %v", err)
	}
	var doc map[string]any
	_ = json.Unmarshal(rawPolicy, &doc)
	if !strings.Contains(string(rawPolicy), "content-length-range") || !strings.Contains(string(rawPolicy), "image/png") {
		t.Fatalf("policy missing required locks: %s", string(rawPolicy))
	}

	// ClientRegistry 热切换不中断在途请求。
	version := 0
	reg, err := NewClientRegistry(func(_ context.Context, key string) (Config, error) {
		version++
		return cfg, nil
	})
	if err != nil {
		t.Fatalf("NewClientRegistry: %v", err)
	}
	s1, rel1, err := reg.Acquire(ctx, "default")
	if err != nil || s1 == nil {
		t.Fatalf("Acquire 1 failed: %v", err)
	}
	reg.Invalidate("default")
	s2, rel2, err := reg.Acquire(ctx, "default")
	if err != nil || s2 == nil || version != 2 {
		t.Fatalf("Acquire 2 after invalidate failed: err=%v version=%d", err, version)
	}
	// 旧句柄在 release 前仍可完成工作。
	if _, err := s1.Put(ctx, "inflight.txt", strings.NewReader("ok"), 2, "text/plain"); err != nil {
		t.Fatalf("inflight request on old client failed: %v", err)
	}
	rel1()
	rel2()
	if err := reg.Close(ctx); err != nil {
		t.Fatalf("registry Close: %v", err)
	}
	srv.CloseClientConnections()
}
