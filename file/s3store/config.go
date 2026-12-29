package s3store

import (
	"errors"
	"strings"
)

// AccessPolicy 定义对象桶默认访问策略（严禁默认公有读写）。
type AccessPolicy string

const (
	// AccessPrivate 默认私有桶。
	AccessPrivate AccessPolicy = "PRIVATE"
	// AccessPublicRead 公有读桶。
	AccessPublicRead AccessPolicy = "PUBLIC_READ"
)

// Config 定义单个 S3 协议兼容存储实例配置（阿里云 OSS/MinIO/七牛/AWS S3 统一接入）。
type Config struct {
	Endpoint       string       `yaml:"endpoint" json:"endpoint"`
	Region         string       `yaml:"region" json:"region"`
	Bucket         string       `yaml:"bucket" json:"bucket"`
	AccessKey      string       `yaml:"access_key" json:"access_key"`
	SecretKey      string       `yaml:"secret_key" json:"secret_key"`
	ForcePathStyle bool         `yaml:"force_path_style" json:"force_path_style"`
	AccessPolicy   AccessPolicy `yaml:"access_policy" json:"access_policy"`
	CustomDomain   string       `yaml:"custom_domain" json:"custom_domain"`
}

// SetDefaults 填充安全默认值（默认 PRIVATE 私有桶与 us-east-1 占位区域）。
func (c *Config) SetDefaults() {
	if c.Region == "" {
		c.Region = "us-east-1"
	}
	if c.AccessPolicy == "" {
		c.AccessPolicy = AccessPrivate
	}
}

// Validate 校验 S3 配置必填字段与访问策略枚举。
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Bucket) == "" {
		return errors.New("s3store: bucket is required")
	}
	if strings.TrimSpace(c.AccessKey) == "" || strings.TrimSpace(c.SecretKey) == "" {
		return errors.New("s3store: access_key and secret_key are required")
	}
	switch c.AccessPolicy {
	case AccessPrivate, AccessPublicRead:
	default:
		return errors.New("s3store: invalid access_policy")
	}
	return nil
}
