package captcha

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/errx"
)

// POWConfig 定义动态难度 ALTCHA PoW 配置。
type POWConfig struct {
	HMACKey         string        `yaml:"hmac_key" json:"hmac_key"`
	Prefix          string        `yaml:"prefix" json:"prefix"`
	TTL             time.Duration `yaml:"ttl" json:"ttl"`
	LowMaxNumber    int64         `yaml:"low_max_number" json:"low_max_number"`
	MediumMaxNumber int64         `yaml:"medium_max_number" json:"medium_max_number"`
	HighMaxNumber   int64         `yaml:"high_max_number" json:"high_max_number"`
}

// SetDefaults 填充默认难度参数（Low 轻量 ~100ms，Medium 提难 10x+）。
func (c *POWConfig) SetDefaults() {
	if c.Prefix == "" {
		c.Prefix = "pow:used"
	}
	if c.TTL <= 0 {
		c.TTL = 2 * time.Minute
	}
	if c.LowMaxNumber <= 0 {
		c.LowMaxNumber = 5000
	}
	if c.MediumMaxNumber <= 0 {
		c.MediumMaxNumber = 80000
	}
	if c.HighMaxNumber <= 0 {
		c.HighMaxNumber = 200000
	}
}

// Validate 校验 HMAC 密钥与参数。
func (c *POWConfig) Validate() error {
	if len([]byte(c.HMACKey)) < 16 {
		return errors.New("captcha: pow hmac_key must be at least 16 bytes")
	}
	if c.TTL <= 0 || c.LowMaxNumber < 10 || c.MediumMaxNumber < c.LowMaxNumber {
		return errors.New("captcha: invalid pow difficulty config")
	}
	return nil
}

// POWChallenge 是签发给前端的自托管 ALTCHA 挑战载荷（签发期零 Redis 写入）。
type POWChallenge struct {
	Algorithm string `json:"algorithm"`
	Challenge string `json:"challenge"`
	Salt      string `json:"salt"`
	MaxNumber int64  `json:"maxNumber"`
	Signature string `json:"signature"`
}

// POWSolution 是前端提交的 PoW 解。
type POWSolution struct {
	Algorithm string `json:"algorithm"`
	Challenge string `json:"challenge"`
	Salt      string `json:"salt"`
	Number    int64  `json:"number"`
	Signature string `json:"signature"`
}

// POWService 实现纯 Go 标准库的动态难度 ALTCHA PoW。
// 严格执行“先验过期 + hmac.Equal + sha256 全部通过后，再写 Redis SET NX 防重放”。
// 并发安全：内部无可变状态。
type POWService struct {
	client goredis.UniversalClient
	cfg    POWConfig
	clock  func() time.Time
	hooks  Hooks
}

// NewPOWService 创建动态难度 ALTCHA PoW 服务。
func NewPOWService(client goredis.UniversalClient, cfg POWConfig, clock func() time.Time, hooks Hooks) (*POWService, error) {
	if client == nil {
		return nil, errors.New("captcha: nil redis client")
	}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if clock == nil {
		clock = time.Now
	}
	return &POWService{client: client, cfg: cfg, clock: clock, hooks: hooks}, nil
}

// Issue 根据风险等级动态签发挑战（不写 Redis）。
func (p *POWService) Issue(level RiskLevel) (*POWChallenge, int64, error) {
	maxNum := p.cfg.LowMaxNumber
	switch level {
	case RiskMedium:
		maxNum = p.cfg.MediumMaxNumber
	case RiskHigh:
		maxNum = p.cfg.HighMaxNumber
	}

	var rawSalt [16]byte
	if _, err := rand.Read(rawSalt[:]); err != nil {
		return nil, 0, err
	}
	expUnix := p.clock().Add(p.cfg.TTL).Unix()
	salt := fmt.Sprintf("%s?expires=%d", hex.EncodeToString(rawSalt[:]), expUnix)

	secretBig, err := rand.Int(rand.Reader, big.NewInt(maxNum+1))
	if err != nil {
		return nil, 0, err
	}
	secret := secretBig.Int64()
	challenge := hashSaltNumber(salt, secret)
	sig := p.sign(challenge)
	return &POWChallenge{
		Algorithm: "SHA-256",
		Challenge: challenge,
		Salt:      salt,
		MaxNumber: maxNum,
		Signature: sig,
	}, secret, nil
}

// Verify 先校验过期时间、HMAC 签名与 SHA-256 原像，全部通过后再写 Redis SET NX 防止未认证写放大。
func (p *POWService) Verify(ctx context.Context, sol POWSolution) error {
	fail := func() error {
		if p.hooks.OnPOWResult != nil {
			p.hooks.OnPOWResult(false)
		}
		return errx.ErrBadRequest.WithCode(errx.CodePOWInvalid).WithMessage("安全验证失败，请重试")
	}
	if sol.Algorithm != "SHA-256" || sol.Salt == "" || sol.Challenge == "" || sol.Signature == "" || sol.Number < 0 {
		return fail()
	}
	expUnix, ok := parseSaltExpires(sol.Salt)
	if !ok {
		return fail()
	}
	remain := time.Until(time.Unix(expUnix, 0))
	if p.clock != nil {
		remain = time.Unix(expUnix, 0).Sub(p.clock())
	}
	if remain <= 0 {
		return fail()
	}

	// 1. 恒定时间验证签名防伪造挑战。
	expectedSig := p.sign(sol.Challenge)
	if !hmac.Equal([]byte(expectedSig), []byte(strings.ToLower(sol.Signature))) {
		return fail()
	}
	// 2. 校验 SHA-256(salt + number) == challenge。
	if !hmac.Equal([]byte(hashSaltNumber(sol.Salt, sol.Number)), []byte(strings.ToLower(sol.Challenge))) {
		return fail()
	}

	// 3. 全部验算通过后再写入 Redis 防重放。
	saltHash := sha256.Sum256([]byte(sol.Salt))
	usedKey := p.cfg.Prefix + ":" + hex.EncodeToString(saltHash[:16])
	okSet, err := p.client.SetNX(ctx, usedKey, "1", remain+time.Second).Result()
	if err != nil || !okSet {
		return fail()
	}
	if p.hooks.OnPOWResult != nil {
		p.hooks.OnPOWResult(true)
	}
	return nil
}

func (p *POWService) sign(challenge string) string {
	mac := hmac.New(sha256.New, []byte(p.cfg.HMACKey))
	mac.Write([]byte(challenge))
	return hex.EncodeToString(mac.Sum(nil))
}

func hashSaltNumber(salt string, n int64) string {
	sum := sha256.Sum256([]byte(salt + strconv.FormatInt(n, 10)))
	return hex.EncodeToString(sum[:])
}

func parseSaltExpires(salt string) (int64, bool) {
	_, q, ok := strings.Cut(salt, "?expires=")
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseInt(q, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}
