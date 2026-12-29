package desensitize

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

type plainDTO struct {
	ID    int64
	Title string
	Count int
}

type customJSON string

func (c customJSON) MarshalJSON() ([]byte, error) {
	return json.Marshal("custom:" + string(c))
}

type userDTO struct {
	Phone     string     `json:"user_phone" desensitize:"mobile,perm=sys:user:phone,role=auditor"`
	IDCard    string     `desensitize:"id_card"`
	Name      string     `desensitize:"name"`
	Email     string     `desensitize:"email"`
	BankCard  string     `desensitize:"bank_card"`
	Password  string     `desensitize:"password,role=auditor"`
	Secret    string     `desensitize:"secret,perm=sys:all"`
	ShortSec  string     `desensitize:"secret"`
	ClearVal  string     `desensitize:"clear,role=auditor"`
	FixedPh   string     `desensitize:"fixed_phone"`
	Plate     string     `desensitize:"car_license"`
	Fixed     string     `desensitize:"fixed_mask"`
	IPv4      string     `desensitize:"ipv4"`
	IPv6      string     `desensitize:"ipv6"`
	Slider    string     `desensitize:"slider:2,2"`
	OptPhone  *string    `desensitize:"mobile"`
	CreatedAt time.Time  `json:"created_at"`
	Meta      customJSON `json:"meta"`
	unexp     string
}

func TestDesensitizerFastPathZeroAlloc(t *testing.T) {
	d := NewDefault()
	in := &plainDTO{ID: 42, Title: "hello", Count: 7}
	ctx := context.Background()
	// 预热类型元数据缓存
	_ = d.Process(ctx, in)

	allocs := testing.AllocsPerRun(100, func() {
		res := d.Process(ctx, in)
		if res != in {
			t.Fatalf("expected pointer identity fast path")
		}
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs on no-tag DTO fast path, got %v", allocs)
	}
}

func TestDesensitizerStrategiesAndCoW(t *testing.T) {
	now := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	opt := "13912345678"
	orig := &userDTO{
		Phone:     "13800138000",
		IDCard:    "110101199001011234",
		Name:      "张😀三",
		Email:     "alice@example.com",
		BankCard:  "6222021234567890",
		Password:  "s3cr3t!",
		Secret:    "ak_1234567890abcdef",
		ShortSec:  "abcd",
		ClearVal:  "must-hide",
		FixedPh:   "010-88886666",
		Plate:     "京A12345",
		Fixed:     "hello",
		IPv4:      "192.168.1.25",
		IPv6:      "2001:db8::1",
		Slider:    "你好世界啊",
		OptPhone:  &opt,
		CreatedAt: now,
		Meta:      customJSON("keep"),
		unexp:     "internal",
	}

	// 未注入 ExemptChecker 时必须 Fail-Closed 全部脱敏。
	d := NewDefault()
	got := d.Process(context.Background(), orig).(*userDTO)
	if got.Phone != "138****8000" {
		t.Fatalf("mobile mismatch: %q", got.Phone)
	}
	if orig.Phone != "13800138000" {
		t.Fatalf("CoW mutated original struct!")
	}
	if got.IDCard != "1101**********1234" {
		t.Fatalf("id_card mismatch: %q", got.IDCard)
	}
	if got.Name != "张*三" {
		t.Fatalf("emoji name mismatch: %q", got.Name)
	}
	if got.Email != "a****e@example.com" {
		t.Fatalf("email mismatch: %q", got.Email)
	}
	if got.BankCard != "6222********7890" {
		t.Fatalf("bank card mismatch: %q", got.BankCard)
	}
	if got.Password != "******" || got.ShortSec != "******" || got.ClearVal != "" {
		t.Fatalf("non-exemptable mask mismatch: pw=%q short=%q clear=%q", got.Password, got.ShortSec, got.ClearVal)
	}
	if got.Secret != "ak***************ef" {
		t.Fatalf("secret mismatch: %q", got.Secret)
	}
	if got.FixedPh != "010-******66" || got.Plate != "京A****5" || got.Fixed != "******" {
		t.Fatalf("misc mismatch: ph=%q plate=%q fixed=%q", got.FixedPh, got.Plate, got.Fixed)
	}
	if got.IPv4 != "192.168.*.*" || got.IPv6 != "2001:0db8:*:*"+":*" {
		t.Fatalf("ip mismatch: v4=%q v6=%q", got.IPv4, got.IPv6)
	}
	if got.Slider != "你好*界啊" {
		t.Fatalf("rune slider mismatch: %q", got.Slider)
	}
	if got.OptPhone == nil || *got.OptPhone != "139****5678" || *orig.OptPhone != "13912345678" {
		t.Fatalf("pointer string CoW mismatch")
	}
	// time.Time 与自定义 json.Marshaler 叶子节点必须完整保留。
	if !got.CreatedAt.Equal(now) {
		t.Fatalf("time.Time lost after CoW: got %v want %v", got.CreatedAt, now)
	}
	if got.Meta != customJSON("keep") {
		t.Fatalf("custom json.Marshaler lost after CoW: got %q", got.Meta)
	}
	if got.unexp != "internal" {
		t.Fatalf("unexported field lost after CoW")
	}

	// 豁免命中：Phone 可放行，但 password/secret/clear 仍强制不可豁免。
	dExempt := New(Config{
		Enabled: true,
		ExemptChecker: func(ctx context.Context, roles, perms []string) bool {
			return true
		},
	})
	ex := dExempt.Process(context.Background(), orig).(*userDTO)
	if ex.Phone != "13800138000" {
		t.Fatalf("expected phone exempted, got %q", ex.Phone)
	}
	if ex.Password != "******" || ex.Secret != "ak***************ef" || ex.ClearVal != "" {
		t.Fatalf("non-exemptable fields must never be exempted!")
	}

	// WithIgnore 跳过脱敏且不影响外层。
	ignored := d.Process(WithIgnore(context.Background()), orig).(*userDTO)
	if ignored.Phone != "13800138000" {
		t.Fatalf("WithIgnore failed: %q", ignored.Phone)
	}
}

func TestMaskCollectionsAndDirtyInputs(t *testing.T) {
	d := NewDefault()
	list := []userDTO{{Phone: "13800138000"}, {Phone: "13900139000"}}
	outList := d.Process(context.Background(), list).([]userDTO)
	if outList[0].Phone != "138****8000" || list[0].Phone != "13800138000" {
		t.Fatalf("slice CoW mismatch")
	}
	m := map[string]userDTO{"a": {Phone: "13800138000"}}
	outMap := d.Process(context.Background(), m).(map[string]userDTO)
	if outMap["a"].Phone != "138****8000" || m["a"].Phone != "13800138000" {
		t.Fatalf("map CoW mismatch")
	}
	arr := [1]userDTO{{Phone: "13800138000"}}
	outArr := d.Process(context.Background(), arr).([1]userDTO)
	if outArr[0].Phone != "138****8000" {
		t.Fatalf("array CoW mismatch")
	}
	if MaskEmail("not-an-email") == "not-an-email" {
		t.Fatalf("dirty email without @ leaked plaintext")
	}
	if d.Process(context.Background(), nil) != nil {
		t.Fatalf("nil input should return nil")
	}
}

func TestMaskLogPreservesContext(t *testing.T) {
	raw := "user=alice@example.com phone=13800138000 ts=1735440000123 id=110101199001011234 done"
	masked := MaskLog(raw)
	if !strings.Contains(masked, "user=a****e@example.com") {
		t.Fatalf("email masking broke context: %q", masked)
	}
	if !strings.Contains(masked, "phone=138****8000") {
		t.Fatalf("phone not masked: %q", masked)
	}
	if !strings.Contains(masked, "ts=1735440000123") {
		t.Fatalf("13-digit timestamp falsely masked: %q", masked)
	}
	if !strings.Contains(masked, "id=1101**********1234") {
		t.Fatalf("id_card not masked: %q", masked)
	}
	if !strings.Contains(masked, "done") {
		t.Fatalf("trailing log context lost: %q", masked)
	}
}
