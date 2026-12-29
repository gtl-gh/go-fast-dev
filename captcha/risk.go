package captcha

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// RiskLevel 表示请求异常行为风险等级。
type RiskLevel int

const (
	// RiskLow 正常低风险（仅轻量无感 PoW 或直接放行）。
	RiskLow RiskLevel = iota
	// RiskMedium 中风险（弹出行为验证 + 提难 PoW）。
	RiskMedium
	// RiskHigh 高风险（直接冷却返回 429）。
	RiskHigh
)

// String 返回可读风险等级名称。
func (r RiskLevel) String() string {
	switch r {
	case RiskLow:
		return "LOW"
	case RiskMedium:
		return "MEDIUM"
	case RiskHigh:
		return "HIGH"
	default:
		return "UNKNOWN"
	}
}

// ipAccountTrackScript 在有界 Redis Set（上限 16）内记录同 IP 短时尝试过的账号哈希，防内存膨胀。
// KEYS[1]: risk:ip_accts:{clientIP}
// ARGV[1]: lowerAccountHash
// ARGV[2]: ttlSec
// ARGV[3]: maxSize (默认 16)
// 返回值：当前 Set 基数。
var ipAccountTrackScript = goredis.NewScript(`
local cnt = redis.call('SCARD', KEYS[1])
if cnt < tonumber(ARGV[3]) then
  redis.call('SADD', KEYS[1], ARGV[1])
  cnt = redis.call('SCARD', KEYS[1])
end
if redis.call('TTL', KEYS[1]) < 0 then
  redis.call('EXPIRE', KEYS[1], tonumber(ARGV[2]))
end
return cnt
`)

// RiskInput 描述一次风险评估输入信号。
type RiskInput struct {
	ClientIP      string
	Account       string
	AccountFails  int64
	SensitivePath bool // 发短信/发邮件/注册/找回密码等高成本入口
}

// RiskConfig 定义轻量异常行为风控参数。
type RiskConfig struct {
	Prefix           string        `yaml:"prefix" json:"prefix"`
	Window           time.Duration `yaml:"window" json:"window"`
	MaxTrackedPerIP  int64         `yaml:"max_tracked_per_ip" json:"max_tracked_per_ip"`
	MediumFails      int64         `yaml:"medium_fails" json:"medium_fails"`
	HighFails        int64         `yaml:"high_fails" json:"high_fails"`
	MediumIPAccounts int64         `yaml:"medium_ip_accounts" json:"medium_ip_accounts"`
	HighIPAccounts   int64         `yaml:"high_ip_accounts" json:"high_ip_accounts"`
}

// SetDefaults 填充默认阈值。
func (c *RiskConfig) SetDefaults() {
	if c.Prefix == "" {
		c.Prefix = "risk:ip_accts"
	}
	if c.Window <= 0 {
		c.Window = 5 * time.Minute
	}
	if c.MaxTrackedPerIP <= 0 || c.MaxTrackedPerIP > 16 {
		c.MaxTrackedPerIP = 16
	}
	if c.MediumFails <= 0 {
		c.MediumFails = 2
	}
	if c.HighFails <= 0 {
		c.HighFails = 5
	}
	if c.MediumIPAccounts <= 0 {
		c.MediumIPAccounts = 4
	}
	if c.HighIPAccounts <= 0 {
		c.HighIPAccounts = 10
	}
}

// Validate 校验配置有效性。
func (c *RiskConfig) Validate() error {
	if c.Window <= 0 || c.MaxTrackedPerIP < 1 {
		return errors.New("captcha: invalid risk config")
	}
	return nil
}

// RiskAssessor 综合账号失败次数、有界 IP 撞库集合与入口敏感度评估风险等级。
// 并发安全：内部无可变状态。
type RiskAssessor struct {
	client goredis.UniversalClient
	cfg    RiskConfig
	hooks  Hooks
}

// NewRiskAssessor 创建轻量行为风控评估器。
func NewRiskAssessor(client goredis.UniversalClient, cfg RiskConfig, hooks Hooks) (*RiskAssessor, error) {
	if client == nil {
		return nil, errors.New("captcha: nil redis client")
	}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &RiskAssessor{client: client, cfg: cfg, hooks: hooks}, nil
}

// Assess 计算风险等级并在升级时触发可选 Hook。
func (a *RiskAssessor) Assess(ctx context.Context, in RiskInput) (RiskLevel, error) {
	level := RiskLow
	if in.SensitivePath {
		level = RiskMedium
	}
	if in.AccountFails >= a.cfg.HighFails {
		level = RiskHigh
	} else if in.AccountFails >= a.cfg.MediumFails && level < RiskMedium {
		level = RiskMedium
	}

	if in.ClientIP != "" && in.Account != "" {
		norm := strings.ToLower(strings.TrimSpace(in.Account))
		sum := sha256.Sum256([]byte(norm))
		ipKey := a.cfg.Prefix + ":" + strings.TrimSpace(in.ClientIP)
		cnt, err := ipAccountTrackScript.Run(ctx, a.client, []string{ipKey},
			hex.EncodeToString(sum[:8]), int64(a.cfg.Window.Seconds()), a.cfg.MaxTrackedPerIP,
		).Int64()
		if err != nil {
			return level, err
		}
		if cnt >= a.cfg.HighIPAccounts {
			level = RiskHigh
		} else if cnt >= a.cfg.MediumIPAccounts && level < RiskMedium {
			level = RiskMedium
		}
	}

	if level > RiskLow && a.hooks.OnRiskElevated != nil {
		a.hooks.OnRiskElevated(level, in.ClientIP)
	}
	return level, nil
}
