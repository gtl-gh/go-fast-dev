package encrypt

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/gtl-gh/go-fast-dev/internal/testutil"
)

func mustRandomKey(t *testing.T) []byte {
	t.Helper()
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	return k
}

func TestEncryptValidationAndAntiFalsePositive(t *testing.T) {
	k1 := mustRandomKey(t)
	if _, err := New(Config{Enabled: true, CurrentKeyID: "k1", Keys: map[string][]byte{"k1": []byte("short")}}, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected short key rejected, got %v", err)
	}
	if _, err := New(Config{Enabled: true, CurrentKeyID: "k1", Keys: map[string][]byte{"k1": []byte("changeme-placeholder-key-1234567890")}}, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected placeholder key rejected, got %v", err)
	}
	if _, err := New(Config{Enabled: true, CurrentKeyID: "k1", Keys: map[string][]byte{"k1": bytes.Repeat([]byte{0x42}, 32)}}, nil); !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected repeated-byte key rejected, got %v", err)
	}

	b64 := base64.StdEncoding.EncodeToString(k1)
	enc, err := New(Config{Enabled: true, CurrentKeyID: "k1", KeysBase64: map[string]string{"k1": b64}}, nil)
	if err != nil {
		t.Fatalf("New with base64 key failed: %v", err)
	}

	// "vip:13800138000" 绝不能被误判为密文而明文落库。
	plain := "vip:13800138000"
	ct, err := enc.Encrypt("sys_user", "phone", plain)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}
	if !strings.HasPrefix(ct, "ENC$k1$") || ct == plain {
		t.Fatalf("expected ENC$k1$ envelope, got %q", ct)
	}
	got, err := enc.Decrypt("sys_user", "phone", ct)
	if err != nil || got != plain {
		t.Fatalf("Decrypt failed: got=%q err=%v", got, err)
	}

	// 跨列移植因 AAD 不匹配必须失败。
	if _, err := enc.Decrypt("sys_user", "email", ct); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected AAD mismatch error, got %v", err)
	}

	// 非法截断密文必报错。
	if _, err := enc.Decrypt("sys_user", "phone", "ENC$k1$AAAA"); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected invalid ciphertext for truncated payload, got %v", err)
	}
}

func TestKeyRotationBlindIndexAndFallback(t *testing.T) {
	k1 := mustRandomKey(t)
	k2 := mustRandomKey(t)

	encV1, err := New(Config{Enabled: true, CurrentKeyID: "v1", Keys: map[string][]byte{"v1": k1}}, nil)
	if err != nil {
		t.Fatalf("New v1: %v", err)
	}
	ctV1, err := encV1.Encrypt("sys_user", "phone", "13800138000")
	if err != nil {
		t.Fatalf("Encrypt v1: %v", err)
	}
	idxV1, err := encV1.BlindIndex("sys_user", "phone", " 13800138000 ")
	if err != nil {
		t.Fatalf("BlindIndex v1: %v", err)
	}

	// 切换至 v2，但保留 v1 用于解密历史数据与双哈希查询。
	encV2, err := New(Config{
		Enabled:                true,
		CurrentKeyID:           "v2",
		Keys:                   map[string][]byte{"v1": k1, "v2": k2},
		AllowPlaintextFallback: true,
	}, nil)
	if err != nil {
		t.Fatalf("New v2: %v", err)
	}
	got, err := encV2.Decrypt("sys_user", "phone", ctV1)
	if err != nil || got != "13800138000" {
		t.Fatalf("Decrypt old key failed: %q err=%v", got, err)
	}
	cands, err := encV2.BlindIndexCandidates("sys_user", "phone", "13800138000")
	if err != nil || len(cands) != 2 || cands[0] != idxV1 {
		t.Fatalf("unexpected blind index candidates: %v err=%v", cands, err)
	}
	// 迁移模式放行历史明文。
	if p, err := encV2.Decrypt("sys_user", "phone", "legacy-plain"); err != nil || p != "legacy-plain" {
		t.Fatalf("expected plaintext fallback, got %q err=%v", p, err)
	}
	// 未知 keyID 必报错。
	if _, err := encV1.Decrypt("sys_user", "phone", strings.Replace(ctV1, "$v1$", "$v9$", 1)); !errors.Is(err, ErrUnknownKeyID) {
		t.Fatalf("expected ErrUnknownKeyID, got %v", err)
	}
}

func TestGORMSerializerIntegration(t *testing.T) {
	k1 := mustRandomKey(t)
	enc, err := New(Config{Enabled: true, CurrentKeyID: "v1", Keys: map[string][]byte{"v1": k1}}, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	RegisterGORMSerializer("enc_test", enc)

	type encUser struct {
		ID    int64  `gorm:"primaryKey"`
		Phone string `gorm:"column:phone;size:256;serializer:enc_test"`
		Email string `gorm:"column:email;size:256;serializer:enc_test"`
	}
	db := testutil.NewSQLiteDB(t)
	if err := db.AutoMigrate(&encUser{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if err := db.Create(&encUser{ID: 1, Phone: "vip:13800138000", Email: "a@b.com"}).Error; err != nil {
		t.Fatalf("create: %v", err)
	}

	// 验证底层 DB 实际存储的是 ENC$v1$ 密文。
	var rawPhone string
	if err := db.Raw("SELECT phone FROM enc_users WHERE id = 1").Scan(&rawPhone).Error; err != nil {
		t.Fatalf("raw select: %v", err)
	}
	if !strings.HasPrefix(rawPhone, "ENC$v1$") {
		t.Fatalf("expected encrypted DB value, got %q", rawPhone)
	}

	// 正常读取应透明解密还原。
	var loaded encUser
	if err := db.First(&loaded, 1).Error; err != nil {
		t.Fatalf("select: %v", err)
	}
	if loaded.Phone != "vip:13800138000" || loaded.Email != "a@b.com" {
		t.Fatalf("unexpected decrypted row: %+v", loaded)
	}

	// 将 phone 列密文跨列拷贝到 email 列后读取必须失败（AAD 校验阻断）。
	if err := db.Exec("UPDATE enc_users SET email = phone WHERE id = 1").Error; err != nil {
		t.Fatalf("tamper update: %v", err)
	}
	var tampered encUser
	if err := db.First(&tampered, 1).Error; !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("expected AAD failure after cross-column copy, got %v", err)
	}
}

func TestEncryptExtraBranches(t *testing.T) {
	var cfg Config
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("disabled config should validate: %v", err)
	}

	disabled, err := New(Config{Enabled: false}, nil)
	if err != nil {
		t.Fatalf("New disabled: %v", err)
	}
	if out, err := disabled.Encrypt("t", "c", "plain"); err != nil || out != "plain" {
		t.Fatalf("disabled Encrypt mismatch: %q %v", out, err)
	}
	if out, err := disabled.Decrypt("t", "c", "plain"); err != nil || out != "plain" {
		t.Fatalf("disabled Decrypt mismatch: %q %v", out, err)
	}
	if h, err := disabled.BlindIndex("t", "c", "plain"); err != nil || h != "" {
		t.Fatalf("disabled BlindIndex mismatch: %q %v", h, err)
	}
	if cs, err := disabled.BlindIndexCandidates("t", "c", "plain"); err != nil || cs != nil {
		t.Fatalf("disabled BlindIndexCandidates mismatch: %v %v", cs, err)
	}

	k := mustRandomKey(t)
	badCfgs := []Config{
		{Enabled: true, CurrentKeyID: "bad id!", Keys: map[string][]byte{"bad id!": k}},
		{Enabled: true, CurrentKeyID: "k1"},
		{Enabled: true, CurrentKeyID: "k2", Keys: map[string][]byte{"k1": k}},
		{Enabled: true, CurrentKeyID: "k1", Keys: map[string][]byte{"k1": k, "bad$": k}},
		{Enabled: true, CurrentKeyID: "k1", KeysBase64: map[string]string{"k1": "!!!not-base64!!!"}},
	}
	for i, bc := range badCfgs {
		if _, err := New(bc, nil); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("case %d expected ErrInvalidConfig, got %v", i, err)
		}
	}

	enc, _ := New(Config{Enabled: true, CurrentKeyID: "v1", Keys: map[string][]byte{"v1": k}}, nil)
	ct, _ := enc.Encrypt("t", "c", "hello")
	ct2, err := enc.Encrypt("t", "c", ct)
	if err != nil || ct2 != ct {
		t.Fatalf("double encrypt altered envelope: %q vs %q err=%v", ct2, ct, err)
	}
	if _, err := enc.Decrypt("t", "c", "raw-plain"); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("strict mode must reject non-envelope plaintext, got %v", err)
	}
	if _, err := (AES256GCMSuite{}).Open(k, []byte("short"), nil, "info"); !errors.Is(err, ErrInvalidCiphertext) {
		t.Fatalf("short payload must fail Open")
	}

	var nilSer *GORMSerializer
	zeroVal := reflect.Value{}
	if _, err := nilSer.Value(nil, nil, zeroVal, "x"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("nil serializer Value should return ErrDisabled")
	}
	if err := nilSer.Scan(nil, nil, zeroVal, "x"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("nil serializer Scan should return ErrDisabled")
	}
	ser := NewGORMSerializer(enc)
	if v, err := ser.Value(nil, nil, zeroVal, nil); err != nil || v != nil {
		t.Fatalf("nil Value mismatch: %v %v", v, err)
	}
	if _, err := ser.Value(nil, nil, zeroVal, 12345); err == nil {
		t.Fatalf("non-string Value must fail")
	}
	if err := ser.Scan(nil, nil, zeroVal, nil); err != nil {
		t.Fatalf("nil Scan should succeed: %v", err)
	}
	if err := ser.Scan(nil, nil, zeroVal, 12345); err == nil {
		t.Fatalf("non-string Scan must fail")
	}
	pStr := "hi"
	if s, ok := extractStringValue(&pStr); !ok || s != "hi" {
		t.Fatalf("pointer string extraction failed")
	}
	var nilPStr *string
	if s, ok := extractStringValue(nilPStr); !ok || s != "" {
		t.Fatalf("nil pointer string extraction failed")
	}
}
