package encrypt

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// MinKeyBytes 要求主密钥至少 32 字节（256 位）。
const MinKeyBytes = 32

var keyIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)

var (
	// ErrDisabled 表示加密器未启用。
	ErrDisabled = errors.New("encrypt: encryptor is disabled")
	// ErrInvalidConfig 表示密钥环配置非法。
	ErrInvalidConfig = errors.New("encrypt: invalid keyring config")
	// ErrUnknownKeyID 表示密文引用的 keyID 不在当前密钥环中。
	ErrUnknownKeyID = errors.New("encrypt: unknown key id")
	// ErrInvalidCiphertext 表示密文格式、长度或认证标签非法。
	ErrInvalidCiphertext = errors.New("encrypt: invalid ciphertext or auth tag")
)

// Config 定义多版本密钥环与迁移开关配置。
type Config struct {
	Enabled                bool              `yaml:"enabled" json:"enabled"`
	CurrentKeyID           string            `yaml:"current_key_id" json:"current_key_id"`
	Keys                   map[string][]byte `yaml:"-" json:"-"`
	KeysBase64             map[string]string `yaml:"keys" json:"keys"`
	AllowPlaintextFallback bool              `yaml:"allow_plaintext_fallback" json:"allow_plaintext_fallback"`
}

// SetDefaults 填充默认配置。
func (c *Config) SetDefaults() {}

// Validate 校验启用态下的密钥环有效性，拒绝占位符默认密钥与不足 32 字节的弱密钥。
func (c *Config) Validate() error {
	if !c.Enabled {
		return nil
	}
	if !keyIDRe.MatchString(c.CurrentKeyID) {
		return fmt.Errorf("%w: invalid current_key_id %q", ErrInvalidConfig, c.CurrentKeyID)
	}
	if len(c.Keys) == 0 {
		return fmt.Errorf("%w: empty keyring", ErrInvalidConfig)
	}
	if _, ok := c.Keys[c.CurrentKeyID]; !ok {
		return fmt.Errorf("%w: current_key_id %q missing in keys", ErrInvalidConfig, c.CurrentKeyID)
	}
	for id, key := range c.Keys {
		if !keyIDRe.MatchString(id) {
			return fmt.Errorf("%w: invalid key_id %q", ErrInvalidConfig, id)
		}
		if len(key) < MinKeyBytes {
			return fmt.Errorf("%w: key %q shorter than %d bytes", ErrInvalidConfig, id, MinKeyBytes)
		}
		if isPlaceholderKey(key) {
			return fmt.Errorf("%w: key %q appears to be a weak placeholder", ErrInvalidConfig, id)
		}
	}
	return nil
}

func isPlaceholderKey(k []byte) bool {
	s := strings.ToLower(strings.TrimSpace(string(k)))
	for _, bad := range []string{"changeme", "default", "example", "secret-key", "0000000000"} {
		if strings.Contains(s, bad) {
			return true
		}
	}
	// 全相同字节视为弱密钥。
	if len(k) > 0 && bytes.Count(k, k[:1]) == len(k) {
		return true
	}
	return false
}
