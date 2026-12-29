package file

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gtl-gh/go-fast-dev/errx"
	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

func makeTestZip(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		fw, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := fw.Write(content); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestFilenameMagicZipGuardAndHeaders(t *testing.T) {
	var cfg Config
	cfg.SetDefaults()

	// 拒绝双换行符、Windows 保留名（CON.a.jpg）、BiDi 字符与不支持扩展名。
	badNames := []string{
		"a\n../../evil.txt\nb",
		"CON.a.jpg",
		"NUL .png",
		"bad\u202Egpj.exe",
		"shell.html",
		"trailing. ",
		"noext",
	}
	for _, name := range badNames {
		if _, _, err := SanitizeFilename(name, &cfg); err == nil {
			t.Fatalf("expected filename %q rejected", name)
		}
	}
	clean, ext, err := SanitizeFilename("报告_2026.PDF", &cfg)
	if err != nil || ext != "pdf" || clean != "报告_2026.PDF" {
		t.Fatalf("unexpected valid filename result: clean=%q ext=%q err=%v", clean, ext, err)
	}
	key := GenerateStorageKey("files", "PDF")
	if !strings.HasPrefix(key, "files/") || !strings.HasSuffix(key, ".pdf") {
		t.Fatalf("unexpected storage key: %q", key)
	}

	// 魔数校验：假 PNG 必拒，真 PNG 放行；OOXML 假 docx 必拒，含 [Content_Types].xml 放行。
	fakePNG := []byte("not-a-png-file-content")
	if err := ValidateHeader(bytes.NewReader(fakePNG), int64(len(fakePNG)), "png", &cfg); err == nil {
		t.Fatalf("expected fake png rejected")
	}
	realPNG := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A, 0x00, 0x00}
	if err := ValidateHeader(bytes.NewReader(realPNG), int64(len(realPNG)), "png", &cfg); err != nil {
		t.Fatalf("expected real png accepted: %v", err)
	}
	fakeDocx := makeTestZip(t, map[string][]byte{"META-INF/MANIFEST.MF": []byte("jar")})
	if err := ValidateHeader(bytes.NewReader(fakeDocx), int64(len(fakeDocx)), "docx", &cfg); err == nil {
		t.Fatalf("expected jar disguised as docx rejected")
	}
	realDocx := makeTestZip(t, map[string][]byte{"[Content_Types].xml": []byte("<Types/>")})
	if err := ValidateHeader(bytes.NewReader(realDocx), int64(len(realDocx)), "docx", &cfg); err != nil {
		t.Fatalf("expected valid docx accepted: %v", err)
	}

	// ZipSlip 必须被拒绝。
	slipZip := makeTestZip(t, map[string][]byte{"../evil.txt": []byte("pwn")})
	if err := InspectArchive(bytes.NewReader(slipZip), int64(len(slipZip)), cfg); err == nil {
		t.Fatalf("expected zip slip rejected")
	}
	// ZipBomb（超出总解压预算）必须被拒绝。
	smallCfg := cfg
	smallCfg.ZipMaxTotalBytes = 1024
	bombZip := makeTestZip(t, map[string][]byte{"big.txt": bytes.Repeat([]byte("A"), 4096)})
	if err := InspectArchive(bytes.NewReader(bombZip), int64(len(bombZip)), smallCfg); err == nil {
		t.Fatalf("expected zip bomb rejected")
	}

	// 预览响应头沙箱：html/svg 禁止 inline 且强制 nosniff + sandbox CSP。
	h := make(http.Header)
	ApplySafeResponseHeaders(h, "测试.svg", "image/svg+xml", true)
	if h.Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(h.Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("missing security headers: %v", h)
	}
	if !strings.HasPrefix(h.Get("Content-Disposition"), "attachment;") {
		t.Fatalf("svg must never be served inline: %s", h.Get("Content-Disposition"))
	}
	if h.Get("Access-Control-Expose-Headers") != "Content-Disposition" {
		t.Fatalf("missing Expose-Headers")
	}
}

func TestChunkUpload12PartsConcurrentIDORAndCleanup(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&UploadSession{}, &UploadSessionPart{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	var cfg Config
	cfg.SetDefaults()

	orch, err := NewChunkUploadOrchestrator(db, store, cfg, clk.Now)
	if err != nil {
		t.Fatalf("NewChunkUploadOrchestrator: %v", err)
	}
	ctx := context.Background()

	// 构造 12 分片 PDF（验证整型排序不按字典序把 10 排在 2 前面）。
	payload := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("0123456789ABCDEF"), 7)...)
	// 让每片字节唯一以便检测乱序拼错。
	for i := 9; i < len(payload); i++ {
		payload[i] = byte('A' + (i % 26))
	}
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	const chunkSize = 10
	sess, err := orch.Init(ctx, InitChunkRequest{
		TenantID:       1,
		UploaderID:     10,
		FileName:       "doc.pdf",
		FileSize:       int64(len(payload)),
		ChunkSize:      chunkSize,
		ExpectedSHA256: wantSHA,
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	if sess.TotalParts != 13 || sess.Status != StatusUploading {
		t.Fatalf("unexpected init session: %+v", sess)
	}

	// IDOR：他人操作分片与合并必须返回 403。
	if err := orch.UploadPart(ctx, 1, 999, sess.UploadID, 1, chunkSize, bytes.NewReader(payload[:chunkSize])); !errors.Is(err, errx.ErrForbidden) {
		t.Fatalf("expected 403 on IDOR UploadPart, got %v", err)
	}
	if _, err := orch.Merge(ctx, 1, 999, sess.UploadID); !errors.Is(err, errx.ErrForbidden) {
		t.Fatalf("expected 403 on IDOR Merge, got %v", err)
	}

	// 并发倒序上传全部 13 分片。
	var wg sync.WaitGroup
	for p := sess.TotalParts; p >= 1; p-- {
		wg.Add(1)
		go func(partNum int) {
			defer wg.Done()
			start := (partNum - 1) * chunkSize
			end := start + chunkSize
			if end > len(payload) {
				end = len(payload)
			}
			chunk := payload[start:end]
			if err := orch.UploadPart(ctx, 1, 10, sess.UploadID, partNum, int64(len(chunk)), bytes.NewReader(chunk)); err != nil {
				t.Errorf("UploadPart %d failed: %v", partNum, err)
			}
		}(p)
	}
	wg.Wait()

	merged, err := orch.Merge(ctx, 1, 10, sess.UploadID)
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if merged.SHA256 != wantSHA || merged.Size != int64(len(payload)) {
		t.Fatalf("merged sha/size mismatch: got %+v wantSHA=%s", merged, wantSHA)
	}

	// 重复合并必须因 CAS 失败返回冲突。
	if _, err := orch.Merge(ctx, 1, 10, sess.UploadID); err == nil {
		t.Fatalf("duplicate merge should fail CAS")
	}

	// Cleanup 不得误删活跃 MERGING，但会清理过期 UPLOADING 与超时僵尸 MERGING。
	activeMerge, _ := orch.Init(ctx, InitChunkRequest{TenantID: 1, UploaderID: 10, FileName: "m.txt", FileSize: 5, ChunkSize: 5})
	now := clk.Now()
	db.Model(&UploadSession{}).Where("upload_id = ?", activeMerge.UploadID).Updates(map[string]any{
		"status": StatusMerging, "merge_started_at": now, "expire_at": now.Add(-time.Hour),
	})
	expiredSess, _ := orch.Init(ctx, InitChunkRequest{TenantID: 1, UploaderID: 10, FileName: "e.txt", FileSize: 5, ChunkSize: 5, ExpireTTL: time.Minute})
	_ = orch.UploadPart(ctx, 1, 10, expiredSess.UploadID, 1, 5, strings.NewReader("hello"))

	clk.Advance(5 * time.Minute)
	cleaned, err := orch.CleanupExpired(ctx)
	if err != nil || cleaned != 1 {
		t.Fatalf("expected 1 expired session cleaned (active MERGING kept), got %d err=%v", cleaned, err)
	}
	var stillThere UploadSession
	if err := db.Where("upload_id = ?", activeMerge.UploadID).First(&stillThere).Error; err != nil {
		t.Fatalf("active MERGING session was wrongly deleted!")
	}
	_ = fmt.Sprint(merged.FileID)
}

func TestFileConfigMagicLocalStoreAndZipBoundaries(t *testing.T) {
	var cfg Config
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should validate: %v", err)
	}
	if (&Config{MaxFileSize: 0, MaxChunkSize: 1, MaxParts: 1, AllowedExts: []string{"txt"}}).Validate() == nil {
		t.Fatalf("zero MaxFileSize must fail")
	}
	if (&Config{MaxFileSize: 10, MinChunkSize: 20, MaxChunkSize: 10, MaxParts: 1, AllowedExts: []string{"txt"}}).Validate() == nil {
		t.Fatalf("min > max chunk size must fail")
	}
	if (&Config{MaxFileSize: 10, MaxChunkSize: 10, MaxParts: 1}).Validate() == nil {
		t.Fatalf("empty AllowedExts must fail")
	}

	samples := []struct {
		ext  string
		data []byte
	}{
		{"jpg", []byte{0xFF, 0xD8, 0xFF, 0xE0}},
		{"gif", []byte("GIF89a1234")},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBP")},
		{"mp3", []byte("ID3\x04\x00\x00")},
		{"mp4", []byte("\x00\x00\x00\x18ftypisom")},
		{"txt", []byte("hello utf-8 中文")},
	}
	for _, s := range samples {
		if err := ValidateHeader(bytes.NewReader(s.data), int64(len(s.data)), s.ext, &cfg); err != nil {
			t.Fatalf("expected %s magic accepted, got %v", s.ext, err)
		}
	}
	if err := ValidateHeader(bytes.NewReader([]byte("x")), 1, "exe", &cfg); err == nil {
		t.Fatalf("disallowed ext must fail")
	}

	ls, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	if _, err := ls.Put(context.Background(), "../escape.txt", strings.NewReader("x"), 1, "text/plain"); err == nil {
		t.Fatalf("path traversal put must fail")
	}
	if _, _, err := ls.Get(context.Background(), "../escape.txt"); err == nil {
		t.Fatalf("path traversal get must fail")
	}
	if err := ls.Delete(context.Background(), "not-exist.txt"); err != nil {
		t.Fatalf("idempotent delete failed: %v", err)
	}

	h := make(http.Header)
	ApplySafeResponseHeaders(h, "pic.png", "image/png", true)
	if !strings.HasPrefix(h.Get("Content-Disposition"), "inline;") {
		t.Fatalf("safe png should allow inline: %s", h.Get("Content-Disposition"))
	}
	if err := InspectArchive(bytes.NewReader([]byte("not-a-zip")), 9, cfg); err == nil {
		t.Fatalf("corrupt zip must fail")
	}
	absZip := makeTestZip(t, map[string][]byte{"/etc/passwd": []byte("x")})
	if err := InspectArchive(bytes.NewReader(absZip), int64(len(absZip)), cfg); err == nil {
		t.Fatalf("absolute zip entry must fail")
	}

	// 嵌套 ZIP 与超最大条目数拦截。
	innerZip := makeTestZip(t, map[string][]byte{"../escape.txt": []byte("x")})
	outerZip := makeTestZip(t, map[string][]byte{"nested.bin": innerZip})
	if err := InspectArchive(bytes.NewReader(outerZip), int64(len(outerZip)), cfg); err == nil {
		t.Fatalf("nested zip slip must be caught by magic inspection")
	}
	tinyEntries := cfg
	tinyEntries.ZipMaxEntries = 1
	twoEntries := makeTestZip(t, map[string][]byte{"a.txt": []byte("a"), "b.txt": []byte("b")})
	if err := InspectArchive(bytes.NewReader(twoEntries), int64(len(twoEntries)), tinyEntries); err == nil {
		t.Fatalf("exceeding ZipMaxEntries must fail")
	}
}

func TestChunkUploadFailureBoundariesAndZombieCleanup(t *testing.T) {
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&UploadSession{}, &UploadSessionPart{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store, err := NewLocalStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	var cfg Config
	cfg.SetDefaults()
	cfg.MaxParts = 5
	cfg.MaxFileSize = 100

	orch, err := NewChunkUploadOrchestrator(db, store, cfg, clk.Now)
	if err != nil {
		t.Fatalf("NewChunkUploadOrchestrator: %v", err)
	}
	if _, err := NewChunkUploadOrchestrator(nil, store, cfg, nil); err == nil {
		t.Fatalf("nil db must fail")
	}
	ctx := context.Background()

	// Init 边界校验。
	if _, err := orch.Init(ctx, InitChunkRequest{UploaderID: 0, FileName: "a.txt", FileSize: 10, ChunkSize: 5}); err == nil {
		t.Fatalf("invalid uploader must fail")
	}
	if _, err := orch.Init(ctx, InitChunkRequest{UploaderID: 1, FileName: "a.txt", FileSize: 200, ChunkSize: 50}); err == nil {
		t.Fatalf("oversized file must fail")
	}
	if _, err := orch.Init(ctx, InitChunkRequest{UploaderID: 1, FileName: "a.txt", FileSize: 50, ChunkSize: 5}); err == nil {
		t.Fatalf("too many parts must fail")
	}

	// UploadPart 越界、大小不符与实际字节不足。
	s1, err := orch.Init(ctx, InitChunkRequest{TenantID: 1, UploaderID: 1, FileName: "b.txt", FileSize: 10, ChunkSize: 6})
	if err != nil {
		t.Fatalf("Init b.txt: %v", err)
	}
	if err := orch.UploadPart(ctx, 1, 1, s1.UploadID, 0, 6, strings.NewReader("123456")); err == nil {
		t.Fatalf("part 0 must fail")
	}
	if err := orch.UploadPart(ctx, 1, 1, s1.UploadID, 3, 6, strings.NewReader("123456")); err == nil {
		t.Fatalf("part > TotalParts must fail")
	}
	if err := orch.UploadPart(ctx, 1, 1, s1.UploadID, 1, 5, strings.NewReader("12345")); err == nil {
		t.Fatalf("wrong declared part size must fail")
	}
	if err := orch.UploadPart(ctx, 1, 1, s1.UploadID, 1, 6, strings.NewReader("123")); err == nil {
		t.Fatalf("short reader body must fail")
	}

	// 缺失分片时 Merge 失败并置 FAILED。
	if _, err := orch.Merge(ctx, 1, 1, s1.UploadID); err == nil {
		t.Fatalf("merge with missing parts must fail")
	}
	if err := orch.UploadPart(ctx, 1, 1, s1.UploadID, 1, 6, strings.NewReader("123456")); err == nil {
		t.Fatalf("upload after FAILED status must fail")
	}

	// SHA-256 不匹配时 Merge 失败。
	s2, _ := orch.Init(ctx, InitChunkRequest{
		TenantID: 1, UploaderID: 1, FileName: "c.txt", FileSize: 5, ChunkSize: 5, ExpectedSHA256: strings.Repeat("0", 64),
	})
	if err := orch.UploadPart(ctx, 1, 1, s2.UploadID, 1, 5, strings.NewReader("hello")); err != nil {
		t.Fatalf("upload part c.txt: %v", err)
	}
	if _, err := orch.Merge(ctx, 1, 1, s2.UploadID); err == nil {
		t.Fatalf("merge with mismatched sha256 must fail")
	}

	// 合并后魔数非法（假 PNG）必须失败。
	s3, _ := orch.Init(ctx, InitChunkRequest{TenantID: 1, UploaderID: 1, FileName: "fake.png", FileSize: 5, ChunkSize: 5})
	_ = orch.UploadPart(ctx, 1, 1, s3.UploadID, 1, 5, strings.NewReader("hello"))
	if _, err := orch.Merge(ctx, 1, 1, s3.UploadID); err == nil {
		t.Fatalf("merge with fake png magic must fail")
	}

	// 僵尸 MERGING（>30m）应被 CleanupExpired 回收。
	zombie, _ := orch.Init(ctx, InitChunkRequest{TenantID: 1, UploaderID: 1, FileName: "z.txt", FileSize: 5, ChunkSize: 5})
	past := clk.Now().Add(-time.Hour)
	db.Model(&UploadSession{}).Where("upload_id = ?", zombie.UploadID).Updates(map[string]any{
		"status": StatusMerging, "merge_started_at": past,
	})
	cleaned, err := orch.CleanupExpired(ctx)
	if err != nil || cleaned < 1 {
		t.Fatalf("expected zombie MERGING session cleaned, got %d err=%v", cleaned, err)
	}

	// 不存在的会话返回 NotFound。
	if _, err := orch.Merge(ctx, 1, 1, "no-such-upload-id"); !errors.Is(err, errx.ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
