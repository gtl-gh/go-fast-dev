package desensitize

import "regexp"

// RE2 安全正则：
// - 邮箱禁止使用 ^...$ 锚定，防止抹毁整行日志；
// - 手机与身份证使用前后非数字捕获组边界，避免误伤 13 位时间戳或长数字 ID。
var (
	logEmailRe  = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	logMobileRe = regexp.MustCompile(`(^|[^0-9])(1[3-9][0-9]{9})([^0-9]|$)`)
	logIDCardRe = regexp.MustCompile(`(^|[^0-9])([1-9][0-9]{5}(?:19|20)[0-9]{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12][0-9]|3[01])[0-9]{3}[0-9Xx])([^0-9A-Za-z]|$)`)
)

// MaskLog 对任意日志文本中的邮箱、中国大陆手机号与身份证号执行 RE2 安全脱敏，保留完整上下文。
func MaskLog(s string) string {
	if s == "" {
		return ""
	}
	s = logEmailRe.ReplaceAllStringFunc(s, MaskEmail)
	s = logIDCardRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := logIDCardRe.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		return sub[1] + MaskIDCard(sub[2]) + sub[3]
	})
	s = logMobileRe.ReplaceAllStringFunc(s, func(match string) string {
		sub := logMobileRe.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		return sub[1] + MaskMobile(sub[2]) + sub[3]
	})
	return s
}
