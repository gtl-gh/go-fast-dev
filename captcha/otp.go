package captcha

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/errx"
)

// HumanVerifier 是统一的人机校验抽象接口（由 POWService 或 captcha/behavior 实现）。
type HumanVerifier interface {
	Verify(ctx context.Context, token string, clientIP string) error
}

// Hooks 提供零强依赖的可观测回调。
type Hooks struct {
	OnRiskElevated func(level RiskLevel, clientIP string)
	OnPOWResult    func(passed bool)
}

// otpVerifyScript 实现原子 OTP 校验：
// KEYS[1]: otp:{scene}:{normalizedTarget}
// ARGV[1]: submitted_code
// ARGV[2]: max_attempts
// 返回值：1 校验成功并销毁；0 错码或不存在/过期（未达上限保留原码防单次 DoS）；-1 超过重试上限已作废。
var otpVerifyScript = goredis.NewScript(`
local stored = redis.call('HGET', KEYS[1], 'code')
if not stored then return 0 end
if stored == ARGV[1] then
  redis.call('DEL', KEYS[1])
  return 1
end
local attempts = redis.call('HINCRBY', KEYS[1], 'attempts', 1)
if attempts >= tonumber(ARGV[2]) then
  redis.call('DEL', KEYS[1])
  return -1
end
return 0
`)

// OTPConfig 定义短信/邮箱一次性验证码配置。
type OTPConfig struct {
	Prefix        string          `yaml:"prefix" json:"prefix"`
	CodeLen       int             `yaml:"code_len" json:"code_len"`
	TTL           time.Duration   `yaml:"ttl" json:"ttl"`
	MaxAttempts   int64           `yaml:"max_attempts" json:"max_attempts"`
	AllowedScenes map[string]bool `yaml:"-" json:"-"`
}

// SetDefaults 填充默认配置。
func (c *OTPConfig) SetDefaults() {
	if c.Prefix == "" {
		c.Prefix = "otp"
	}
	if c.CodeLen <= 0 {
		c.CodeLen = 6
	}
	if c.TTL <= 0 {
		c.TTL = 5 * time.Minute
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 5
	}
	if len(c.AllowedScenes) == 0 {
		c.AllowedScenes = map[string]bool{"login": true, "register": true, "reset_pwd": true, "bind": true}
	}
}

// Validate 校验配置有效性。
func (c *OTPConfig) Validate() error {
	if c.CodeLen < 4 || c.CodeLen > 10 {
		return errors.New("captcha: otp code_len must be within [4, 10]")
	}
	if c.TTL <= 0 || c.MaxAttempts < 1 {
		return errors.New("captcha: invalid otp ttl or max_attempts")
	}
	return nil
}

// OTPService 管理基于 crypto/rand 与 Redis Lua 原子销毁的一次性验证码。
// 并发安全：内部无可变状态。
type OTPService struct {
	client goredis.UniversalClient
	cfg    OTPConfig
}

// NewOTPService 创建 OTP 服务。
func NewOTPService(client goredis.UniversalClient, cfg OTPConfig) (*OTPService, error) {
	if client == nil {
		return nil, errors.New("captcha: nil redis client")
	}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &OTPService{client: client, cfg: cfg}, nil
}

func (s *OTPService) key(scene, target string) (string, error) {
	scene = strings.ToLower(strings.TrimSpace(scene))
	target = strings.ToLower(strings.TrimSpace(target))
	if target == "" || !s.cfg.AllowedScenes[scene] {
		return "", errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("验证码场景或目标不合法")
	}
	sum := sha256.Sum256([]byte(target))
	return fmt.Sprintf("%s:%s:%s", s.cfg.Prefix, scene, hex.EncodeToString(sum[:16])), nil
}

// Issue 使用 crypto/rand 生成数字 OTP 并存入 Redis Hash。
func (s *OTPService) Issue(ctx context.Context, scene, target string) (string, error) {
	k, err := s.key(scene, target)
	if err != nil {
		return "", err
	}
	code, err := randomDigits(s.cfg.CodeLen)
	if err != nil {
		return "", err
	}
	pipe := s.client.TxPipeline()
	pipe.HSet(ctx, k, "code", code, "attempts", 0)
	pipe.Expire(ctx, k, s.cfg.TTL)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", err
	}
	return code, nil
}

// Verify 原子核验 OTP：空码必拒，成功即删，错码计数未达限前保留以防单次错码 DoS。
func (s *OTPService) Verify(ctx context.Context, scene, target, submittedCode string) error {
	submittedCode = strings.TrimSpace(submittedCode)
	if submittedCode == "" {
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("验证码不能为空")
	}
	k, err := s.key(scene, target)
	if err != nil {
		return err
	}
	res, err := otpVerifyScript.Run(ctx, s.client, []string{k}, submittedCode, s.cfg.MaxAttempts).Int64()
	if err != nil {
		return errx.ErrInternal.WithCause(err)
	}
	switch res {
	case 1:
		return nil
	case -1:
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaExhausted).WithMessage("验证码错误次数过多，请重新获取")
	default:
		return errx.ErrBadRequest.WithCode(errx.CodeCaptchaInvalid).WithMessage("验证码错误或已过期")
	}
}

func randomDigits(n int) (string, error) {
	var b strings.Builder
	b.Grow(n)
	ten := big.NewInt(10)
	for i := 0; i < n; i++ {
		num, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return "", err
		}
		b.WriteByte(byte('0' + num.Int64()))
	}
	return b.String(), nil
}
