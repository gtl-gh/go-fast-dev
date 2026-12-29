package encrypt

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

const envelopePrefix = "ENC$"

// Encryptor 管理多版本密钥环并执行带 AAD 绑定的字段级加解密与盲索引计算。
// 并发安全：构建时深拷贝密钥环，之后仅执行只读访问。
type Encryptor struct {
	enabled                bool
	currentKeyID           string
	keys                   map[string][]byte
	allowPlaintextFallback bool
	suite                  CipherSuite
}

// New 创建并同步校验 Encryptor；suite 为 nil 时默认使用 AES256GCMSuite。
func New(cfg Config, suite CipherSuite) (*Encryptor, error) {
	if len(cfg.KeysBase64) > 0 && len(cfg.Keys) == 0 {
		cfg.Keys = make(map[string][]byte, len(cfg.KeysBase64))
		for id, b64 := range cfg.KeysBase64 {
			raw, err := base64.StdEncoding.DecodeString(b64)
			if err != nil {
				return nil, fmt.Errorf("%w: decode base64 key %q: %v", ErrInvalidConfig, id, err)
			}
			cfg.Keys[id] = raw
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if suite == nil {
		suite = AES256GCMSuite{}
	}
	keysCopy := make(map[string][]byte, len(cfg.Keys))
	for id, k := range cfg.Keys {
		cp := make([]byte, len(k))
		copy(cp, k)
		keysCopy[id] = cp
	}
	return &Encryptor{
		enabled:                cfg.Enabled,
		currentKeyID:           cfg.CurrentKeyID,
		keys:                   keysCopy,
		allowPlaintextFallback: cfg.AllowPlaintextFallback,
		suite:                  suite,
	}, nil
}

// IsEnvelope 严格判定输入是否满足 ENC$<keyID>$<base64url> 信封格式与最小解码长度，
// 避免 "vip:13800138000" 等业务文本被误判为已加密。
func IsEnvelope(s string) (keyID string, payload []byte, ok bool) {
	if !strings.HasPrefix(s, envelopePrefix) {
		return "", nil, false
	}
	rest := s[len(envelopePrefix):]
	id, b64, found := strings.Cut(rest, "$")
	if !found || !keyIDRe.MatchString(id) || b64 == "" {
		return "", nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(b64)
	if err != nil || len(raw) < minAEADBytes {
		return "", nil, false
	}
	return id, raw, true
}

// Encrypt 使用当前版本密钥加密明文并绑定 AAD = keyID|table.col。
// 若输入已是合法信封则直接返回避免双重加密；加密失败必报错绝不退回明文。
func (e *Encryptor) Encrypt(table, col, plaintext string) (string, error) {
	if !e.enabled || plaintext == "" {
		return plaintext, nil
	}
	if keyID, _, ok := IsEnvelope(plaintext); ok {
		if _, exists := e.keys[keyID]; exists {
			return plaintext, nil
		}
	}
	key := e.keys[e.currentKeyID]
	aad := buildAAD(e.currentKeyID, table, col)
	info := "enc:" + table + ":" + col
	sealed, err := e.suite.Seal(key, []byte(plaintext), aad, info)
	if err != nil {
		return "", err
	}
	return envelopePrefix + e.currentKeyID + "$" + base64.RawURLEncoding.EncodeToString(sealed), nil
}

// Decrypt 解密信封密文并核验 AAD = keyID|table.col。
// 非信封明文仅在 AllowPlaintextFallback=true 迁移模式下原样放行，否则返回 ErrInvalidCiphertext。
func (e *Encryptor) Decrypt(table, col, ciphertext string) (string, error) {
	if !e.enabled || ciphertext == "" {
		return ciphertext, nil
	}
	keyID, payload, ok := IsEnvelope(ciphertext)
	if !ok {
		if e.allowPlaintextFallback {
			return ciphertext, nil
		}
		return "", ErrInvalidCiphertext
	}
	key, exists := e.keys[keyID]
	if !exists {
		return "", fmt.Errorf("%w: %s", ErrUnknownKeyID, keyID)
	}
	aad := buildAAD(keyID, table, col)
	info := "enc:" + table + ":" + col
	plain, err := e.suite.Open(key, payload, aad, info)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// BlindIndex 使用当前版本密钥与独立 HKDF info 计算可等值检索的 HMAC-SHA256 盲索引（十六进制）。
func (e *Encryptor) BlindIndex(table, col, plaintext string) (string, error) {
	if !e.enabled || plaintext == "" {
		return "", nil
	}
	return e.blindIndexWithKey(e.currentKeyID, e.keys[e.currentKeyID], table, col, plaintext)
}

// BlindIndexCandidates 返回密钥环全部版本生成的盲索引列表（供轮换期 SQL IN 查询）。
func (e *Encryptor) BlindIndexCandidates(table, col, plaintext string) ([]string, error) {
	if !e.enabled || plaintext == "" {
		return nil, nil
	}
	ids := make([]string, 0, len(e.keys))
	for id := range e.keys {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	out := make([]string, 0, len(ids))
	for _, id := range ids {
		h, err := e.blindIndexWithKey(id, e.keys[id], table, col, plaintext)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

func (e *Encryptor) blindIndexWithKey(keyID string, key []byte, table, col, plaintext string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(plaintext))
	info := "blind-index:" + table + ":" + col
	digest, err := e.suite.BlindIndex(key, []byte(normalized), info)
	if err != nil {
		return "", err
	}
	return keyID + "$" + hex.EncodeToString(digest), nil
}

func buildAAD(keyID, table, col string) []byte {
	return []byte(keyID + "|" + table + "." + col)
}
