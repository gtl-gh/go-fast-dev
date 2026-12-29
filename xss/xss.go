package xss

import "github.com/microcosm-cc/bluemonday"

var (
	ugcPolicy    = bluemonday.UGCPolicy()
	strictPolicy = bluemonday.StrictPolicy()
)

// Sanitizer 封装可复用的 bluemonday 策略。
// 并发安全：底层 Policy 在创建后只读。
type Sanitizer struct {
	policy *bluemonday.Policy
}

// NewSanitizer 基于自定义 bluemonday.Policy 创建清洗器；policy 为 nil 时默认使用 UGCPolicy。
func NewSanitizer(policy *bluemonday.Policy) *Sanitizer {
	if policy == nil {
		policy = ugcPolicy
	}
	return &Sanitizer{policy: policy}
}

// Sanitize 清洗输入富文本 HTML。
func (s *Sanitizer) Sanitize(html string) string {
	if s == nil || s.policy == nil {
		return ugcPolicy.Sanitize(html)
	}
	return s.policy.Sanitize(html)
}

// SanitizeHTML 使用 UGC 策略清洗富文本字段（清除脚本、事件属性、javascript: URI，保留安全排版标签）。
func SanitizeHTML(html string) string {
	return ugcPolicy.Sanitize(html)
}

// SanitizeStrict 使用严格策略剥离全部 HTML 标签，仅保留纯文本。
func SanitizeStrict(html string) string {
	return strictPolicy.Sanitize(html)
}
