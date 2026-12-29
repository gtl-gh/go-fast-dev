package secbaseline

import (
	"strings"
	"testing"
)

func TestCheckSecurityBaseline(t *testing.T) {
	// 非生产环境也必须拦截 CORS 凭据 + "*"。
	if err := CheckSecurityBaseline(BaselineConfig{
		CORSAllowCredentials: true,
		CORSAllowedOrigins:   []string{"https://ok.com", "*"},
	}); err == nil {
		t.Fatalf("expected CORS credentials + wildcard rejected")
	}

	// 非生产环境常规配置允许通过。
	if err := CheckSecurityBaseline(BaselineConfig{Production: false, SwaggerEnabled: true}); err != nil {
		t.Fatalf("dev baseline should pass, got %v", err)
	}

	// 生产环境全合规通过。
	good := BaselineConfig{
		Production:            true,
		JWTSecret:             strings.Repeat("k", 64),
		EncryptEnabled:        true,
		EncryptKeyLen:         32,
		SwaggerEnabled:        false,
		UploadSecurityEnabled: true,
		CORSAllowCredentials:  true,
		CORSAllowedOrigins:    []string{"https://app.example.com"},
	}
	if err := CheckSecurityBaseline(good); err != nil {
		t.Fatalf("expected valid prod baseline to pass, got %v", err)
	}

	badCases := []struct {
		name string
		cfg  BaselineConfig
	}{
		{"short jwt secret", func() BaselineConfig { c := good; c.JWTSecret = "short"; return c }()},
		{"default jwt secret", func() BaselineConfig { c := good; c.JWTSecret = strings.Repeat("default-", 10); return c }()},
		{"swagger enabled", func() BaselineConfig { c := good; c.SwaggerEnabled = true; return c }()},
		{"upload security disabled", func() BaselineConfig { c := good; c.UploadSecurityEnabled = false; return c }()},
		{"short encrypt key", func() BaselineConfig { c := good; c.EncryptKeyLen = 16; return c }()},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			if err := CheckSecurityBaseline(tc.cfg); err == nil {
				t.Fatalf("expected baseline rejection for %s", tc.name)
			}
		})
	}
}
