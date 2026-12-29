package token

import (
	"errors"
	"net/http"
	"strings"
	"time"
)

// MinHS512SecretBytes 规定 HS512 签名密钥最小字节长度（512 位 = 64 字节）。
const MinHS512SecretBytes = 64

// Config 定义双令牌与会话管理配置。
type Config struct {
	Secret          string        `yaml:"secret" json:"secret"`
	Issuer          string        `yaml:"issuer" json:"issuer"`
	Audience        string        `yaml:"audience" json:"audience"`
	AccessTTL       time.Duration `yaml:"access_ttl" json:"access_ttl"`
	RefreshTTL      time.Duration `yaml:"refresh_ttl" json:"refresh_ttl"`
	AutoRefresh     time.Duration `yaml:"auto_refresh" json:"auto_refresh"`
	AccessGrace     time.Duration `yaml:"access_grace" json:"access_grace"`
	RefreshGrace    time.Duration `yaml:"refresh_grace" json:"refresh_grace"`
	MaxDevices      int           `yaml:"max_devices" json:"max_devices"`
	IdleTouchEvery  time.Duration `yaml:"idle_touch_every" json:"idle_touch_every"`
	Leeway          time.Duration `yaml:"leeway" json:"leeway"`
	Production      bool          `yaml:"production" json:"production"`
	AllowQueryToken bool          `yaml:"allow_query_token" json:"allow_query_token"`
	Cookie          CookieConfig  `yaml:"cookie" json:"cookie"`
}

// CookieConfig 定义 Refresh Token Cookie 单一权威配置。
type CookieConfig struct {
	Name     string        `yaml:"name" json:"name"`
	Path     string        `yaml:"path" json:"path"`
	Domain   string        `yaml:"domain" json:"domain"`
	Secure   bool          `yaml:"secure" json:"secure"`
	SameSite http.SameSite `yaml:"same_site" json:"same_site"`
}

// SetDefaults 填充安全默认值。
func (c *Config) SetDefaults() {
	if c.Issuer == "" {
		c.Issuer = "go-fast-dev"
	}
	if c.Audience == "" {
		c.Audience = "go-fast-dev-api"
	}
	if c.AccessTTL <= 0 {
		c.AccessTTL = 30 * time.Minute
	}
	if c.RefreshTTL <= 0 {
		c.RefreshTTL = 7 * 24 * time.Hour
	}
	if c.AutoRefresh == 0 {
		c.AutoRefresh = 10 * time.Minute
	}
	if c.AccessGrace <= 0 {
		c.AccessGrace = 20 * time.Second
	}
	if c.RefreshGrace <= 0 {
		c.RefreshGrace = 10 * time.Second
	}
	if c.MaxDevices <= 0 {
		c.MaxDevices = 5
	}
	if c.IdleTouchEvery <= 0 {
		c.IdleTouchEvery = 60 * time.Second
	}
	if c.Leeway <= 0 {
		c.Leeway = 30 * time.Second
	}
	if c.Cookie.Name == "" {
		c.Cookie.Name = "gfd_refresh_token"
	}
	if c.Cookie.Path == "" {
		c.Cookie.Path = "/api/v1/auth"
	}
	if c.Cookie.SameSite == 0 {
		c.Cookie.SameSite = http.SameSiteLaxMode
	}
}

// Validate 同步 Fail-Fast 校验密钥强度、TTL 大小关系与 Cookie 属性。
func (c *Config) Validate() error {
	if len([]byte(c.Secret)) < MinHS512SecretBytes {
		return errors.New("token: HS512 secret must be at least 64 bytes")
	}
	if c.Production {
		lower := strings.ToLower(c.Secret)
		for _, bad := range []string{"changeme", "default", "example", "test-secret"} {
			if strings.Contains(lower, bad) {
				return errors.New("token: insecure default secret forbidden in production")
			}
		}
	}
	if c.AccessTTL <= 0 || c.RefreshTTL <= c.AccessTTL {
		return errors.New("token: require 0 < AccessTTL < RefreshTTL")
	}
	if c.AutoRefresh < 0 || c.AutoRefresh >= c.AccessTTL {
		return errors.New("token: require 0 <= AutoRefresh < AccessTTL")
	}
	if c.MaxDevices < 1 {
		return errors.New("token: max_devices must be >= 1")
	}
	if c.Cookie.SameSite == http.SameSiteNoneMode && !c.Cookie.Secure {
		return errors.New("token: SameSite=None requires Secure=true")
	}
	return nil
}
