package file

import (
	"errors"
	"strings"
	"time"
)

// Config 定义文件安全校验与分片上传配置。
type Config struct {
	AllowedExts      []string      `yaml:"allowed_exts" json:"allowed_exts"`
	MaxFileSize      int64         `yaml:"max_file_size" json:"max_file_size"`
	MaxChunkSize     int           `yaml:"max_chunk_size" json:"max_chunk_size"`
	MinChunkSize     int           `yaml:"min_chunk_size" json:"min_chunk_size"`
	MaxParts         int           `yaml:"max_parts" json:"max_parts"`
	DefaultExpireTTL time.Duration `yaml:"default_expire_ttl" json:"default_expire_ttl"`
	ZombieMergeTTL   time.Duration `yaml:"zombie_merge_ttl" json:"zombie_merge_ttl"`
	ZipMaxEntries    int           `yaml:"zip_max_entries" json:"zip_max_entries"`
	ZipMaxTotalBytes int64         `yaml:"zip_max_total_bytes" json:"zip_max_total_bytes"`
	ZipMaxRatio      float64       `yaml:"zip_max_ratio" json:"zip_max_ratio"`
	ZipMaxDepth      int           `yaml:"zip_max_depth" json:"zip_max_depth"`
	extSet           map[string]struct{}
}

// SetDefaults 填充安全默认值。
func (c *Config) SetDefaults() {
	if len(c.AllowedExts) == 0 {
		c.AllowedExts = []string{"jpg", "jpeg", "png", "gif", "webp", "pdf", "txt", "csv", "zip", "docx", "xlsx", "pptx", "mp3", "mp4", "mov"}
	}
	if c.MaxFileSize <= 0 {
		c.MaxFileSize = 512 << 20 // 512 MiB
	}
	if c.MaxChunkSize <= 0 {
		c.MaxChunkSize = 20 << 20 // 20 MiB
	}
	if c.MinChunkSize <= 0 {
		c.MinChunkSize = 1 // 测试与小尾片兼容；生产可设 1MB
	}
	if c.MaxParts <= 0 {
		c.MaxParts = 1000
	}
	if c.DefaultExpireTTL <= 0 {
		c.DefaultExpireTTL = 24 * time.Hour
	}
	if c.ZombieMergeTTL <= 0 {
		c.ZombieMergeTTL = 30 * time.Minute
	}
	if c.ZipMaxEntries <= 0 {
		c.ZipMaxEntries = 2000
	}
	if c.ZipMaxTotalBytes <= 0 {
		c.ZipMaxTotalBytes = 256 << 20 // 256 MiB 解压总预算
	}
	if c.ZipMaxRatio <= 0 {
		c.ZipMaxRatio = 100
	}
	if c.ZipMaxDepth <= 0 {
		c.ZipMaxDepth = 2
	}
	c.rebuildExtSet()
}

// Validate 校验配置有效性。
func (c *Config) Validate() error {
	if c.MaxFileSize <= 0 || c.MaxChunkSize <= 0 || c.MaxParts <= 0 {
		return errors.New("file: size and part limits must be positive")
	}
	if c.MinChunkSize > c.MaxChunkSize {
		return errors.New("file: min_chunk_size cannot exceed max_chunk_size")
	}
	if len(c.AllowedExts) == 0 {
		return errors.New("file: allowed_exts cannot be empty")
	}
	c.rebuildExtSet()
	return nil
}

func (c *Config) rebuildExtSet() {
	set := make(map[string]struct{}, len(c.AllowedExts))
	for _, e := range c.AllowedExts {
		e = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		if e != "" {
			set[e] = struct{}{}
		}
	}
	c.extSet = set
}

// IsExtAllowed 判断小写无点扩展名是否在白名单内。
func (c *Config) IsExtAllowed(ext string) bool {
	if len(c.extSet) == 0 {
		c.rebuildExtSet()
	}
	_, ok := c.extSet[strings.ToLower(strings.TrimPrefix(ext, "."))]
	return ok
}
