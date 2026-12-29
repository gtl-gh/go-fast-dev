package web

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// RouteLevel 描述声明式匿名/访问路由分级。
type RouteLevel string

const (
	// LevelStatic 静态资源级别（默认 120/60s）。
	LevelStatic RouteLevel = "STATIC"
	// LevelRead 公开只读级别（默认 60/60s + 强制分页上限）。
	LevelRead RouteLevel = "READ"
	// LevelStandard 标准级别（默认 30/60s）。
	LevelStandard RouteLevel = "STANDARD"
	// LevelLogin 登录级别（默认 10/60s）。
	LevelLogin RouteLevel = "LOGIN"
	// LevelSendCode 发码级别（默认 10/60s）。
	LevelSendCode RouteLevel = "SEND_CODE"
)

// PageSizePolicy 描述 READ 路由分页越界时的处理策略。
type PageSizePolicy string

const (
	// PageSizeReject 拒绝非法或超限分页并返回 400。
	PageSizeReject PageSizePolicy = "REJECT"
	// PageSizeClamp 将超限值钳位至 [1, MaxPageSize]（<=0 或非整数仍拒绝）。
	PageSizeClamp PageSizePolicy = "CLAMP"
)

// Config 定义 web 包基础配置。
type Config struct {
	TrustedProxies       []string       `yaml:"trusted_proxies" json:"trusted_proxies"`
	DefaultMaxBodyBytes  int64          `yaml:"default_max_body_bytes" json:"default_max_body_bytes"`
	DefaultMaxPageSize   int            `yaml:"default_max_page_size" json:"default_max_page_size"`
	DefaultPageSizeMode  PageSizePolicy `yaml:"default_page_size_mode" json:"default_page_size_mode"`
	OperLogMaxBodyRunes  int            `yaml:"oper_log_max_body_runes" json:"oper_log_max_body_runes"`
	OperLogQueueSize     int            `yaml:"oper_log_queue_size" json:"oper_log_queue_size"`
	OperLogRecordResp    bool           `yaml:"oper_log_record_resp" json:"oper_log_record_resp"`
	parsedTrustedProxies []netip.Prefix
}

// SetDefaults 填充安全默认值。
func (c *Config) SetDefaults() {
	if c.DefaultMaxBodyBytes <= 0 {
		c.DefaultMaxBodyBytes = 4 << 20 // 4 MiB
	}
	if c.DefaultMaxPageSize <= 0 {
		c.DefaultMaxPageSize = 50
	}
	if c.DefaultPageSizeMode == "" {
		c.DefaultPageSizeMode = PageSizeReject
	}
	if c.OperLogMaxBodyRunes <= 0 {
		c.OperLogMaxBodyRunes = 2000
	}
	if c.OperLogQueueSize <= 0 {
		c.OperLogQueueSize = 1024
	}
}

// Validate 校验并解析可信代理 CIDR 前缀。
func (c *Config) Validate() error {
	c.parsedTrustedProxies = nil
	for _, raw := range c.TrustedProxies {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		pfx, err := netip.ParsePrefix(raw)
		if err != nil {
			// 允许单个 IP 自动补 /32 或 /128。
			addr, err2 := netip.ParseAddr(raw)
			if err2 != nil {
				return fmt.Errorf("web: invalid trusted proxy %q: %w", raw, err)
			}
			pfx = netip.PrefixFrom(addr.Unmap(), addr.Unmap().BitLen())
		}
		c.parsedTrustedProxies = append(c.parsedTrustedProxies, pfx)
	}
	if c.DefaultMaxBodyBytes <= 0 {
		return errors.New("web: default_max_body_bytes must be positive")
	}
	if c.DefaultMaxPageSize <= 0 {
		return errors.New("web: default_max_page_size must be positive")
	}
	return nil
}

// IPRateLimitRule 描述某路由分级的默认 IP 限流参数。
type IPRateLimitRule struct {
	Rate   int
	Window time.Duration
	Burst  int
}

// DefaultLevelRule 返回各路由分级的默认 IP 兜底限流规则。
func DefaultLevelRule(level RouteLevel) (IPRateLimitRule, bool) {
	switch level {
	case LevelStatic:
		return IPRateLimitRule{Rate: 120, Window: time.Minute, Burst: 120}, true
	case LevelRead:
		return IPRateLimitRule{Rate: 60, Window: time.Minute, Burst: 60}, true
	case LevelStandard:
		return IPRateLimitRule{Rate: 30, Window: time.Minute, Burst: 30}, true
	case LevelLogin:
		return IPRateLimitRule{Rate: 10, Window: time.Minute, Burst: 10}, true
	case LevelSendCode:
		return IPRateLimitRule{Rate: 10, Window: time.Minute, Burst: 10}, true
	default:
		return IPRateLimitRule{}, false
	}
}

// IPRateLimiter 解耦 web 与具体限流器实现（通常由 protection.RateLimiter 满足）。
type IPRateLimiter interface {
	Allow(ctx context.Context, key string, rate int, window time.Duration, burst int) (allowed bool, retryAfter time.Duration, err error)
}
