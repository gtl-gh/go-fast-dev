package protection

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/errx"
)

var sigTokenRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// SecretProvider 按 appID 查询签名密钥；不存在时返回 "", false, nil。
type SecretProvider func(ctx context.Context, appID string) (secret string, ok bool, err error)

// SignatureInput 描述一次签名校验所需的全要素输入。
type SignatureInput struct {
	Method   string
	RawPath  string
	RawQuery string
	RawBody  []byte
	AppID    string
	TSMillis string
	Nonce    string
	SignHex  string
}

// SignatureVerifier 执行七要素 HMAC-SHA256 验签与“先验签后占 Nonce”防重放。
// 并发安全：内部仅持有只读配置与并发安全依赖。
type SignatureVerifier struct {
	client goredis.UniversalClient
	cfg    SignatureConfig
	secret SecretProvider
	clock  func() time.Time
	hooks  Hooks
}

// NewSignatureVerifier 创建 API 签名校验器。
func NewSignatureVerifier(client goredis.UniversalClient, cfg SignatureConfig, provider SecretProvider, clock func() time.Time, hooks Hooks) (*SignatureVerifier, error) {
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if provider == nil {
		return nil, errors.New("protection: nil secret provider")
	}
	if clock == nil {
		clock = time.Now
	}
	return &SignatureVerifier{
		client: client,
		cfg:    cfg,
		secret: provider,
		clock:  clock,
		hooks:  hooks,
	}, nil
}

// BuildCanonicalString 按 docs/03 规范拼接七要素签名原文（\n 分隔，RFC 3986 排序 Query，任意 Content-Type Body 摘要）。
func BuildCanonicalString(in SignatureInput) string {
	cleanPath := path.Clean("/" + strings.TrimSpace(in.RawPath))
	bodySum := sha256.Sum256(in.RawBody)
	return strings.Join([]string{
		strings.ToUpper(strings.TrimSpace(in.Method)),
		cleanPath,
		canonicalQuery(in.RawQuery),
		hex.EncodeToString(bodySum[:]),
		in.AppID,
		in.TSMillis,
		in.Nonce,
	}, "\n")
}

// ComputeSignature 使用 HMAC-SHA256 计算规范化原文的小写十六进制签名。
func ComputeSignature(in SignatureInput, secret string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(BuildCanonicalString(in)))
	return hex.EncodeToString(mac.Sum(nil))
}

// Verify 严格按“格式/时间戳 -> 查 Secret -> hmac.Equal 验签 -> 验签通过后再 SET NX PX Nonce”顺序执行。
// 任意失败（含 appId 不存在、错签、重放）均返回完全一致的 ErrSignatureInvalid，防止 appId 枚举。
func (v *SignatureVerifier) Verify(ctx context.Context, in SignatureInput) error {
	if !v.validateHeaders(in) {
		return errx.ErrSignatureInvalid
	}
	tsMs, err := strconv.ParseInt(in.TSMillis, 10, 64)
	if err != nil {
		return errx.ErrSignatureInvalid
	}
	nowMs := v.clock().UnixMilli()
	maxDeltaMs := v.cfg.TimeWindow.Milliseconds() + v.cfg.ClockSkew.Milliseconds()
	delta := nowMs - tsMs
	if delta < 0 {
		delta = -delta
	}
	if delta > maxDeltaMs {
		return errx.ErrSignatureInvalid
	}

	secret, ok, err := v.secret(ctx, in.AppID)
	if err != nil || !ok || secret == "" {
		return errx.ErrSignatureInvalid
	}

	expected := ComputeSignature(in, secret)
	if !hmac.Equal([]byte(expected), []byte(strings.ToLower(in.SignHex))) {
		return errx.ErrSignatureInvalid
	}

	// 先验签通过再写 Nonce，避免未认证请求放大 Redis 写入或短暂锁死合法请求 Nonce。
	if v.client == nil {
		return errx.ErrSignatureInvalid
	}
	nonceTTL := 2*v.cfg.TimeWindow + v.cfg.ClockSkew
	nonceKey := v.cfg.KeyPrefix + ":" + in.AppID + ":" + in.Nonce
	stored, err := v.client.SetNX(ctx, nonceKey, "1", nonceTTL).Result()
	if err != nil || !stored {
		return errx.ErrSignatureInvalid
	}
	return nil
}

func (v *SignatureVerifier) validateHeaders(in SignatureInput) bool {
	if in.AppID == "" || len(in.AppID) > v.cfg.MaxAppIDLen || !sigTokenRe.MatchString(in.AppID) {
		return false
	}
	if in.Nonce == "" || len(in.Nonce) > v.cfg.MaxNonceLen || !sigTokenRe.MatchString(in.Nonce) {
		return false
	}
	if in.TSMillis == "" || in.SignHex == "" || len(in.SignHex) != 64 {
		return false
	}
	return true
}

func canonicalQuery(rawQuery string) string {
	if rawQuery == "" {
		return ""
	}
	vals, err := url.ParseQuery(rawQuery)
	if err != nil {
		return ""
	}
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	pairs := make([]string, 0, len(keys))
	for _, k := range keys {
		ek := rfc3986Escape(k)
		vs := vals[k]
		sort.Strings(vs)
		for _, val := range vs {
			pairs = append(pairs, ek+"="+rfc3986Escape(val))
		}
	}
	return strings.Join(pairs, "&")
}

func rfc3986Escape(s string) string {
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}
