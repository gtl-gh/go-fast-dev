package file

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// InitChunkRequest 描述初始化分片上传会话的参数。
type InitChunkRequest struct {
	TenantID       int64
	UploaderID     int64
	FileName       string
	FileSize       int64
	ChunkSize      int
	ExpectedSHA256 string
	ExpireTTL      time.Duration
}

// MergeResult 描述分片合并成功后的最终对象信息。
type MergeResult struct {
	FileID     string `json:"file_id"`
	StorageKey string `json:"storage_key"`
	FileName   string `json:"file_name"`
	Size       int64  `json:"size"`
	SHA256     string `json:"sha256"`
	ETag       string `json:"etag"`
}

// ChunkUploadOrchestrator 提供并发安全的流式分片编排（创建即 UPLOADING、联合主键 UPSERT、CAS 合并、归属鉴权与安全核验）。
// 并发安全：合并与状态流转由数据库 CAS 保障，零内存态竞争。
type ChunkUploadOrchestrator struct {
	db    *gorm.DB
	store ObjectStore
	cfg   Config
	clock func() time.Time
}

// NewChunkUploadOrchestrator 创建分片上传编排器。
func NewChunkUploadOrchestrator(db *gorm.DB, store ObjectStore, cfg Config, clock func() time.Time) (*ChunkUploadOrchestrator, error) {
	if db == nil || store == nil {
		return nil, errors.New("file: db and store are required")
	}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if clock == nil {
		clock = time.Now
	}
	return &ChunkUploadOrchestrator{db: db, store: store, cfg: cfg, clock: clock}, nil
}

// Init 校验文件名/白名单扩展名/大小/分片数边界并创建处于 UPLOADING 状态的会话。
func (o *ChunkUploadOrchestrator) Init(ctx context.Context, req InitChunkRequest) (*UploadSession, error) {
	if req.UploaderID <= 0 {
		return nil, errx.ErrForbidden
	}
	cleanName, ext, err := SanitizeFilename(req.FileName, &o.cfg)
	if err != nil {
		return nil, err
	}
	if req.FileSize <= 0 || req.FileSize > o.cfg.MaxFileSize {
		return nil, errx.ErrPayloadTooLarge.WithCode(errx.CodeFileTooLarge).WithMessage("文件大小非法或超过上限")
	}
	if req.ChunkSize < o.cfg.MinChunkSize || req.ChunkSize > o.cfg.MaxChunkSize {
		return nil, errx.ErrBadRequest.WithMessage("分片大小超出允许范围")
	}
	totalParts := int(math.Ceil(float64(req.FileSize) / float64(req.ChunkSize)))
	if totalParts < 1 || totalParts > o.cfg.MaxParts {
		return nil, errx.ErrBadRequest.WithMessage("分片总数超出允许范围")
	}
	expireTTL := req.ExpireTTL
	if expireTTL <= 0 {
		expireTTL = o.cfg.DefaultExpireTTL
	}
	now := o.clock()
	sess := &UploadSession{
		UploadID:       dbx.NewUUIDv7(),
		TenantID:       req.TenantID,
		UploaderID:     req.UploaderID,
		FileName:       cleanName,
		StorageExt:     ext,
		FileSize:       req.FileSize,
		ChunkSize:      req.ChunkSize,
		TotalParts:     totalParts,
		ExpectedSHA256: strings.ToLower(strings.TrimSpace(req.ExpectedSHA256)),
		Status:         StatusUploading,
		ExpireAt:       now.Add(expireTTL),
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if err := o.db.WithContext(ctx).Create(sess).Error; err != nil {
		return nil, err
	}
	return sess, nil
}

// UploadPart 校验归属权、会话状态与分片精确大小后流式落盘并原子 UPSERT 分片记录。
func (o *ChunkUploadOrchestrator) UploadPart(ctx context.Context, tenantID, uploaderID int64, uploadID string, partNumber int, partSize int64, r io.Reader) error {
	sess, err := o.loadOwnedSession(ctx, tenantID, uploaderID, uploadID)
	if err != nil {
		return err
	}
	if sess.Status != StatusUploading {
		return errx.ErrConflict.WithCode(errx.CodeFileChunkConflict).WithMessage("当前会话状态不允许上传分片")
	}
	if partNumber < 1 || partNumber > sess.TotalParts {
		return errx.ErrBadRequest.WithMessage("分片序号越界")
	}
	// 非尾片必须严格等于 ChunkSize，尾片在 [1, ChunkSize] 且精确匹配总大小余数。
	expectedSize := int64(sess.ChunkSize)
	if partNumber == sess.TotalParts {
		rem := sess.FileSize - int64(sess.TotalParts-1)*int64(sess.ChunkSize)
		expectedSize = rem
	}
	if partSize != expectedSize {
		return errx.ErrBadRequest.WithMessage("分片大小与预期不符")
	}

	tmp, err := os.CreateTemp("", "gfd-part-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	h := sha256.New()
	written, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r, expectedSize+1))
	if err != nil {
		_ = tmp.Close()
		return err
	}
	if written != expectedSize {
		_ = tmp.Close()
		return errx.ErrBadRequest.WithMessage("实际分片字节数与声明不符")
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		_ = tmp.Close()
		return err
	}

	partKey := fmt.Sprintf("chunks/%s/%06d.part", uploadID, partNumber)
	etag, err := o.store.Put(ctx, partKey, tmp, expectedSize, "application/octet-stream")
	_ = tmp.Close()
	if err != nil {
		return err
	}

	part := &UploadSessionPart{
		UploadID:   uploadID,
		PartNumber: partNumber,
		PartSize:   int(expectedSize),
		SHA256:     hex.EncodeToString(h.Sum(nil)),
		ETag:       etag,
		StorageKey: partKey,
		CreatedAt:  o.clock(),
	}
	return o.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "upload_id"}, {Name: "part_number"}},
		DoUpdates: clause.AssignmentColumns([]string{"part_size", "sha256", "etag", "storage_key", "created_at"}),
	}).Create(part).Error
}

// Merge 使用 DB CAS 切换为 MERGING，按整型 part_number 升序流式拼入临时文件，
// 同步校验 SHA-256、前 4KB 魔数与压缩包安全性后再写入正式对象。
func (o *ChunkUploadOrchestrator) Merge(ctx context.Context, tenantID, uploaderID int64, uploadID string) (*MergeResult, error) {
	sess, err := o.loadOwnedSession(ctx, tenantID, uploaderID, uploadID)
	if err != nil {
		return nil, err
	}

	now := o.clock()
	res := o.db.WithContext(ctx).Model(&UploadSession{}).
		Where("upload_id = ? AND tenant_id = ? AND uploader_id = ? AND status = ?", uploadID, tenantID, uploaderID, StatusUploading).
		Updates(map[string]any{
			"status":           StatusMerging,
			"merge_started_at": now,
			"updated_at":       now,
			"version":          gorm.Expr("version + 1"),
		})
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected != 1 {
		return nil, errx.ErrConflict.WithCode(errx.CodeFileChunkConflict).WithMessage("分片正在合并或已完成")
	}

	fail := func(cause error) (*MergeResult, error) {
		_ = o.db.WithContext(ctx).Model(&UploadSession{}).
			Where("upload_id = ?", uploadID).
			Updates(map[string]any{"status": StatusFailed, "updated_at": o.clock()}).Error
		return nil, cause
	}

	// 按整型 part_number 升序读取，杜绝字典序将 10 排在 2 之前。
	var parts []UploadSessionPart
	if err := o.db.WithContext(ctx).
		Where("upload_id = ?", uploadID).
		Order("part_number ASC").
		Find(&parts).Error; err != nil {
		return fail(err)
	}
	if len(parts) != sess.TotalParts {
		return fail(errx.ErrBadRequest.WithCode(errx.CodeFileChunkConflict).WithMessage("分片未全部上传完成"))
	}
	for i, p := range parts {
		if p.PartNumber != i+1 {
			return fail(errx.ErrBadRequest.WithCode(errx.CodeFileChunkConflict).WithMessage("分片序列不连续"))
		}
	}

	tmp, err := os.CreateTemp("", "gfd-merge-*")
	if err != nil {
		return fail(err)
	}
	tmpName := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}()

	buf := make([]byte, 32*1024)
	hasher := sha256.New()
	var totalBytes int64
	for _, p := range parts {
		rc, _, err := o.store.Get(ctx, p.StorageKey)
		if err != nil {
			return fail(err)
		}
		n, copyErr := io.CopyBuffer(io.MultiWriter(tmp, hasher), rc, buf)
		_ = rc.Close()
		if copyErr != nil {
			return fail(copyErr)
		}
		totalBytes += n
	}

	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if totalBytes != sess.FileSize {
		return fail(errx.ErrBadRequest.WithCode(errx.CodeFileHashMismatch).WithMessage("合并后文件大小不匹配"))
	}
	if sess.ExpectedSHA256 != "" && !strings.EqualFold(sess.ExpectedSHA256, gotSHA) {
		return fail(errx.ErrBadRequest.WithCode(errx.CodeFileHashMismatch).WithMessage("合并后文件校验和不匹配"))
	}

	// 合并后统一执行全量魔数校验与压缩包安全检查，防止跨分片拆分恶意载荷绕过。
	if err := ValidateHeader(tmp, totalBytes, sess.StorageExt, &o.cfg); err != nil {
		return fail(err)
	}
	if sess.StorageExt == "zip" {
		if err := InspectArchive(tmp, totalBytes, o.cfg); err != nil {
			return fail(err)
		}
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return fail(err)
	}

	finalKey := GenerateStorageKey("files", sess.StorageExt)
	etag, err := o.store.Put(ctx, finalKey, tmp, totalBytes, "application/octet-stream")
	if err != nil {
		return fail(err)
	}
	finalID := dbx.NewUUIDv7()
	if err := o.db.WithContext(ctx).Model(&UploadSession{}).
		Where("upload_id = ?", uploadID).
		Updates(map[string]any{
			"status":        StatusCompleted,
			"final_file_id": finalID,
			"updated_at":    o.clock(),
		}).Error; err != nil {
		return fail(err)
	}

	for _, p := range parts {
		_ = o.store.Delete(ctx, p.StorageKey)
	}
	return &MergeResult{
		FileID:     finalID,
		StorageKey: finalKey,
		FileName:   sess.FileName,
		Size:       totalBytes,
		SHA256:     gotSHA,
		ETag:       etag,
	}, nil
}

// CleanupExpired 清理过期会话与超时僵尸合并（排除活跃 MERGING），确认底层对象删除后再删 DB 记录。
func (o *ChunkUploadOrchestrator) CleanupExpired(ctx context.Context) (int, error) {
	now := o.clock()
	zombieBefore := now.Add(-o.cfg.ZombieMergeTTL)
	var expired []UploadSession
	if err := o.db.WithContext(ctx).
		Where("(expire_at < ? AND status IN ?) OR (status = ? AND merge_started_at < ?)",
			now, []string{StatusUploading, StatusFailed, StatusCancelled}, StatusMerging, zombieBefore).
		Find(&expired).Error; err != nil {
		return 0, err
	}

	cleaned := 0
	for _, sess := range expired {
		var parts []UploadSessionPart
		if err := o.db.WithContext(ctx).Where("upload_id = ?", sess.UploadID).Find(&parts).Error; err != nil {
			continue
		}
		allDeleted := true
		for _, p := range parts {
			if err := o.store.Delete(ctx, p.StorageKey); err != nil {
				allDeleted = false
				break
			}
		}
		if !allDeleted {
			continue
		}
		if err := o.db.WithContext(ctx).Where("upload_id = ?", sess.UploadID).Delete(&UploadSessionPart{}).Error; err != nil {
			continue
		}
		if err := o.db.WithContext(ctx).Where("upload_id = ?", sess.UploadID).Delete(&UploadSession{}).Error; err != nil {
			continue
		}
		cleaned++
	}
	return cleaned, nil
}

func (o *ChunkUploadOrchestrator) loadOwnedSession(ctx context.Context, tenantID, uploaderID int64, uploadID string) (*UploadSession, error) {
	var sess UploadSession
	err := o.db.WithContext(ctx).Where("upload_id = ?", uploadID).First(&sess).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, errx.ErrNotFound
		}
		return nil, err
	}
	if sess.TenantID != tenantID || sess.UploaderID != uploaderID {
		return nil, errx.ErrForbidden.WithMessage("无权操作他人上传会话")
	}
	return &sess, nil
}
