package protection

import (
	"errors"
	"time"
)

// FailureMode 定义 Redis 异常时限流器的降级策略。
type FailureMode string

const (
	// FailureClosed Redis 异常时拒绝请求（Fail-Closed 默认安全策略）。
	FailureClosed FailureMode = "FAIL_CLOSED"
	// FailureOpen Redis 异常时放行请求。
	FailureOpen FailureMode = "FAIL_OPEN"
	// FailureFallbackLocal Redis 异常时降级至有界内存 LRU 本地限流器。
	FailureFallbackLocal FailureMode = "FALLBACK_LOCAL"
)

// Hooks 提供零强依赖的可观测性回调（默认为 nil，零运行时开销）。
type Hooks struct {
	OnRateLimited        func(scope, routeID string)
	OnIdempotentConflict func(routeID string)
	OnSignatureInvalid   func(routeID string)
	OnLockFailed         func(key string)
}

// RateLimitConfig 定义 GCRA 限流器配置。
type RateLimitConfig struct {
	KeyPrefix        string      `yaml:"key_prefix" json:"key_prefix"`
	FailureMode      FailureMode `yaml:"failure_mode" json:"failure_mode"`
	LocalCacheMaxLen int         `yaml:"local_cache_max_len" json:"local_cache_max_len"`
}

// SetDefaults 填充默认配置。
func (c *RateLimitConfig) SetDefaults() {
	if c.KeyPrefix == "" {
		c.KeyPrefix = "rl"
	}
	if c.FailureMode == "" {
		c.FailureMode = FailureClosed
	}
	if c.LocalCacheMaxLen <= 0 {
		c.LocalCacheMaxLen = 4096
	}
}

// Validate 校验配置有效性。
func (c *RateLimitConfig) Validate() error {
	switch c.FailureMode {
	case FailureClosed, FailureOpen, FailureFallbackLocal:
	default:
		return errors.New("protection: invalid failure mode")
	}
	if c.LocalCacheMaxLen <= 0 {
		return errors.New("protection: local_cache_max_len must be positive")
	}
	return nil
}

// SignatureConfig 定义 HMAC-SHA256 API 签名校验配置。
type SignatureConfig struct {
	KeyPrefix   string        `yaml:"key_prefix" json:"key_prefix"`
	TimeWindow  time.Duration `yaml:"time_window" json:"time_window"`
	ClockSkew   time.Duration `yaml:"clock_skew" json:"clock_skew"`
	MaxNonceLen int           `yaml:"max_nonce_len" json:"max_nonce_len"`
	MaxAppIDLen int           `yaml:"max_app_id_len" json:"max_app_id_len"`
	HeaderAppID string        `yaml:"header_app_id" json:"header_app_id"`
	HeaderTS    string        `yaml:"header_ts" json:"header_ts"`
	HeaderNonce string        `yaml:"header_nonce" json:"header_nonce"`
	HeaderSign  string        `yaml:"header_sign" json:"header_sign"`
}

// SetDefaults 填充默认配置。
func (c *SignatureConfig) SetDefaults() {
	if c.KeyPrefix == "" {
		c.KeyPrefix = "sig:nonce"
	}
	if c.TimeWindow <= 0 {
		c.TimeWindow = 5 * time.Minute
	}
	if c.ClockSkew < 0 {
		c.ClockSkew = 30 * time.Second
	}
	if c.MaxNonceLen <= 0 {
		c.MaxNonceLen = 128
	}
	if c.MaxAppIDLen <= 0 {
		c.MaxAppIDLen = 64
	}
	if c.HeaderAppID == "" {
		c.HeaderAppID = "X-App-Id"
	}
	if c.HeaderTS == "" {
		c.HeaderTS = "X-Timestamp"
	}
	if c.HeaderNonce == "" {
		c.HeaderNonce = "X-Nonce"
	}
	if c.HeaderSign == "" {
		c.HeaderSign = "X-Signature"
	}
}

// Validate 校验配置有效性。
func (c *SignatureConfig) Validate() error {
	if c.TimeWindow <= 0 {
		return errors.New("protection: time_window must be positive")
	}
	if c.MaxNonceLen < 8 || c.MaxAppIDLen < 4 {
		return errors.New("protection: invalid max header lengths")
	}
	return nil
}
