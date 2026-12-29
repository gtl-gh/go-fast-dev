package desensitize

import "context"

// ExemptChecker 判断当前请求主体是否满足指定角色或权限集合从而豁免脱敏。
// 严格 Fail-Closed：未配置 Checker、ctx 无主体或返回 false 时一律强制脱敏。
type ExemptChecker func(ctx context.Context, roles, perms []string) bool

// Config 定义脱敏器配置。
type Config struct {
	Enabled       bool          `yaml:"enabled" json:"enabled"`
	ExemptChecker ExemptChecker `yaml:"-" json:"-"`
}

// SetDefaults 填充默认配置（默认启用脱敏）。
func (c *Config) SetDefaults() {
	// Enabled 为 bool，调用方未显式构建时由 DefaultConfig 设为 true。
}

// Validate 校验配置有效性。
func (c *Config) Validate() error {
	return nil
}

// DefaultConfig 返回默认启用的脱敏配置。
func DefaultConfig() Config {
	return Config{Enabled: true}
}

type ignoreCtxKey struct{}

// WithIgnore 返回跳过脱敏的子 context，生命周期覆盖完整响应写出并天然支持嵌套。
func WithIgnore(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ignoreCtxKey{}, true)
}

// IsIgnore 判断 ctx 是否显式跳过脱敏。
func IsIgnore(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ignoreCtxKey{}).(bool)
	return v
}
