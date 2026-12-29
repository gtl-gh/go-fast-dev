package file

import "time"

// UploadStatus 表示精简后的分片上传状态机（创建即 UPLOADING，无冗余 INIT）。
const (
	StatusUploading = "UPLOADING"
	StatusMerging   = "MERGING"
	StatusCompleted = "COMPLETED"
	StatusFailed    = "FAILED"
	StatusCancelled = "CANCELLED"
)

// UploadSession 是分片上传会话表模型。
type UploadSession struct {
	UploadID       string     `gorm:"primaryKey;size:64" json:"upload_id"`
	TenantID       int64      `gorm:"not null;default:0;index:idx_uploader" json:"tenant_id"`
	UploaderID     int64      `gorm:"not null;index:idx_uploader" json:"uploader_id"`
	FileName       string     `gorm:"size:255;not null" json:"file_name"`
	StorageExt     string     `gorm:"size:16;not null" json:"storage_ext"`
	FileSize       int64      `gorm:"not null" json:"file_size"`
	ChunkSize      int        `gorm:"not null" json:"chunk_size"`
	TotalParts     int        `gorm:"not null" json:"total_parts"`
	ExpectedSHA256 string     `gorm:"column:expected_sha256;size:64" json:"expected_sha256,omitempty"`
	Status         string     `gorm:"size:16;not null;index:idx_status_expire" json:"status"`
	Version        int64      `gorm:"not null;default:0" json:"version"`
	MergeStartedAt *time.Time `json:"merge_started_at,omitempty"`
	ExpireAt       time.Time  `gorm:"not null;index:idx_status_expire" json:"expire_at"`
	FinalFileID    string     `gorm:"size:64" json:"final_file_id,omitempty"`
	CreatedAt      time.Time  `gorm:"not null" json:"created_at"`
	UpdatedAt      time.Time  `gorm:"not null" json:"updated_at"`
}

// TableName 固定表名以匹配参考 DDL。
func (UploadSession) TableName() string { return "upload_session" }

// UploadSessionPart 使用联合主键 (upload_id, part_number)，支持并发无锁 UPSERT 与整型排序合并。
type UploadSessionPart struct {
	UploadID   string    `gorm:"primaryKey;size:64" json:"upload_id"`
	PartNumber int       `gorm:"primaryKey;autoIncrement:false" json:"part_number"`
	PartSize   int       `gorm:"not null" json:"part_size"`
	SHA256     string    `gorm:"column:sha256;size:64;not null" json:"sha256"`
	ETag       string    `gorm:"column:etag;size:128;not null" json:"etag"`
	StorageKey string    `gorm:"size:512;not null" json:"storage_key"`
	CreatedAt  time.Time `gorm:"not null" json:"created_at"`
}

// TableName 固定表名以匹配参考 DDL。
func (UploadSessionPart) TableName() string { return "upload_session_part" }
