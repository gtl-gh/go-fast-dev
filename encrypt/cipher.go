package encrypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"io"

	"golang.org/x/crypto/hkdf"
)

// CipherSuite 定义可插拔的字段级加解密与盲索引算法套件接口（零外部依赖）。
// 默认实现为 AES256GCMSuite；如需国密套件，可在业务侧独立实现并注入。
type CipherSuite interface {
	Seal(masterKey []byte, plaintext, aad []byte, info string) ([]byte, error)
	Open(masterKey []byte, payload, aad []byte, info string) ([]byte, error)
	BlindIndex(masterKey []byte, data []byte, info string) ([]byte, error)
}

// AES256GCMSuite 使用 HKDF-SHA256 派生子密钥并执行 AES-256-GCM AEAD 加解密。
// 并发安全：无内部可变状态。
type AES256GCMSuite struct{}

const (
	gcmNonceSize = 12
	gcmTagSize   = 16
	minAEADBytes = gcmNonceSize + gcmTagSize
)

// Seal 派生 32 字节加密子密钥并输出 nonce12 || ciphertext || tag16。
func (AES256GCMSuite) Seal(masterKey, plaintext, aad []byte, info string) ([]byte, error) {
	subKey, err := deriveSubKey(masterKey, info)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(subKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, err
	}
	return aead.Seal(nonce, nonce, plaintext, aad), nil
}

// Open 校验最小密文长度 >= 28 并执行 AEAD 认证解密。
func (AES256GCMSuite) Open(masterKey, payload, aad []byte, info string) ([]byte, error) {
	if len(payload) < minAEADBytes {
		return nil, ErrInvalidCiphertext
	}
	subKey, err := deriveSubKey(masterKey, info)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(subKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonceSize := aead.NonceSize()
	if len(payload) < nonceSize+aead.Overhead() {
		return nil, ErrInvalidCiphertext
	}
	plain, err := aead.Open(nil, payload[:nonceSize], payload[nonceSize:], aad)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidCiphertext, err)
	}
	return plain, nil
}

// BlindIndex 派生独立盲索引子密钥并计算 HMAC-SHA256 摘要。
func (AES256GCMSuite) BlindIndex(masterKey, data []byte, info string) ([]byte, error) {
	subKey, err := deriveSubKey(masterKey, info)
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, subKey)
	mac.Write(data)
	return mac.Sum(nil), nil
}

func deriveSubKey(masterKey []byte, info string) ([]byte, error) {
	r := hkdf.New(sha256.New, masterKey, nil, []byte(info))
	key := make([]byte, 32)
	if _, err := io.ReadFull(r, key); err != nil {
		return nil, err
	}
	return key, nil
}
