package secbaseline

import (
	"errors"
	"strings"
)

// BaselineConfig 描述生产环境启动期必须通过的安全基线参数。
type BaselineConfig struct {
	Production            bool
	JWTSecret             string
	EncryptEnabled        bool
	EncryptKeyLen         int
	SwaggerEnabled        bool
	UploadSecurityEnabled bool
	CORSAllowCredentials  bool
	CORSAllowedOrigins    []string
}

// CheckSecurityBaseline 在启动阶段 Fail-Fast 拦截常见高危生产配置：
//   - CORS AllowCredentials=true 与 AllowedOrigins 包含 "*" 共存（无论环境均拦截）；
//   - 生产环境禁止默认/弱 JWT 密钥、启用 Swagger 或关闭上传安全检查。
func CheckSecurityBaseline(cfg BaselineConfig) error {
	// 拦截 AllowCredentials=true 与通配 Origin 共存（RYP-WEB-01）。
	if cfg.CORSAllowCredentials {
		for _, o := range cfg.CORSAllowedOrigins {
			if strings.TrimSpace(o) == "*" {
				return errors.New("secbaseline: CORS AllowCredentials=true cannot coexist with wildcard AllowedOrigins '*'")
			}
		}
	}

	if !cfg.Production {
		return nil
	}
	if len([]byte(cfg.JWTSecret)) < 64 {
		return errors.New("secbaseline: production JWT secret must be at least 64 bytes")
	}
	lowerSecret := strings.ToLower(cfg.JWTSecret)
	for _, bad := range []string{"changeme", "default", "example", "test-secret"} {
		if strings.Contains(lowerSecret, bad) {
			return errors.New("secbaseline: insecure default JWT secret forbidden in production")
		}
	}
	if cfg.SwaggerEnabled {
		return errors.New("secbaseline: swagger must be disabled in production")
	}
	if !cfg.UploadSecurityEnabled {
		return errors.New("secbaseline: upload security validation must be enabled in production")
	}
	if cfg.EncryptEnabled && cfg.EncryptKeyLen < 32 {
		return errors.New("secbaseline: encryption master key must be at least 32 bytes in production")
	}
	return nil
}
