package desensitize

import (
	"net/netip"
	"strconv"
	"strings"
)

// Strategy 表示内置脱敏策略类型。
type Strategy string

const (
	StrategyMobile     Strategy = "mobile"
	StrategyIDCard     Strategy = "id_card"
	StrategyName       Strategy = "name"
	StrategyEmail      Strategy = "email"
	StrategyBankCard   Strategy = "bank_card"
	StrategyPassword   Strategy = "password"
	StrategyFixedPhone Strategy = "fixed_phone"
	StrategyCarLicense Strategy = "car_license"
	StrategyFixedMask  Strategy = "fixed_mask"
	StrategySecret     Strategy = "secret"
	StrategyClear      Strategy = "clear"
	StrategyIPv4       Strategy = "ipv4"
	StrategyIPv6       Strategy = "ipv6"
	StrategySlider     Strategy = "slider"
)

// TagSpec 表示解析后的 Struct Tag 脱敏规则。
type TagSpec struct {
	Strategy Strategy
	Prefix   int
	Suffix   int
	Perms    []string
	Roles    []string
}

// IsNonExemptable 返回该策略是否属于强制不可豁免的高敏字段。
func (s TagSpec) IsNonExemptable() bool {
	return s.Strategy == StrategyPassword || s.Strategy == StrategySecret || s.Strategy == StrategyClear
}

// ParseTag 解析如 "mobile,perm=sys:user:phone,role=auditor" 或 "slider:3,4" 的标签。
func ParseTag(raw string) (TagSpec, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "-" {
		return TagSpec{}, false
	}
	// 先解析前缀策略（slider:p,s 中逗号属于策略参数，需优先消费）。
	var spec TagSpec
	rest := ""
	if strings.HasPrefix(raw, "slider:") {
		spec.Strategy = StrategySlider
		after := raw[len("slider:"):]
		parts := strings.Split(after, ",")
		if len(parts) >= 2 {
			spec.Prefix = parseNonNegInt(parts[0])
			spec.Suffix = parseNonNegInt(parts[1])
			if len(parts) > 2 {
				rest = strings.Join(parts[2:], ",")
			}
		} else if len(parts) == 1 {
			spec.Prefix = parseNonNegInt(parts[0])
		}
	} else {
		head, tail, found := strings.Cut(raw, ",")
		spec.Strategy = Strategy(strings.TrimSpace(head))
		if found {
			rest = tail
		}
	}

	if rest != "" {
		for _, seg := range strings.Split(rest, ",") {
			seg = strings.TrimSpace(seg)
			if strings.HasPrefix(seg, "perm=") {
				spec.Perms = splitNonEmpty(seg[len("perm="):], "|")
			} else if strings.HasPrefix(seg, "role=") {
				spec.Roles = splitNonEmpty(seg[len("role="):], "|")
			}
		}
	}
	return spec, spec.Strategy != ""
}

// Apply 按策略对字符串执行 []rune 安全脱敏。
func Apply(spec TagSpec, value string) string {
	switch spec.Strategy {
	case StrategyClear:
		return ""
	case StrategyPassword, StrategyFixedMask:
		if value == "" {
			return ""
		}
		return "******"
	case StrategySecret:
		if value == "" {
			return ""
		}
		p, s := spec.Prefix, spec.Suffix
		if p == 0 && s == 0 {
			p, s = 2, 2
		}
		// 短秘钥强制统一固定掩码，防止暴露过高比例原文（如 4 位秘钥露 50%）。
		if len([]rune(value)) <= p+s+4 {
			return "******"
		}
		return MaskSlider(value, p, s)
	case StrategyMobile:
		return MaskMobile(value)
	case StrategyIDCard:
		return MaskIDCard(value)
	case StrategyName:
		return MaskName(value)
	case StrategyEmail:
		return MaskEmail(value)
	case StrategyBankCard:
		return MaskBankCard(value)
	case StrategyFixedPhone:
		return MaskFixedPhone(value)
	case StrategyCarLicense:
		return MaskCarLicense(value)
	case StrategyIPv4:
		return MaskIPv4(value)
	case StrategyIPv6:
		return MaskIPv6(value)
	case StrategySlider:
		return MaskSlider(value, spec.Prefix, spec.Suffix)
	default:
		return MaskSlider(value, 1, 1)
	}
}

// MaskSlider 按 []rune Unicode 字符安全执行前 prefix 后 suffix 保留的脱敏。
func MaskSlider(s string, prefixKeep, suffixKeep int) string {
	if s == "" {
		return ""
	}
	if prefixKeep < 0 {
		prefixKeep = 0
	}
	if suffixKeep < 0 {
		suffixKeep = 0
	}
	runes := []rune(s)
	n := len(runes)
	if n <= prefixKeep+suffixKeep {
		return strings.Repeat("*", n)
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(string(runes[:prefixKeep]))
	b.WriteString(strings.Repeat("*", n-prefixKeep-suffixKeep))
	b.WriteString(string(runes[n-suffixKeep:]))
	return b.String()
}

// MaskMobile 脱敏手机号（保留前 3 后 4）。
func MaskMobile(s string) string {
	runes := []rune(s)
	if len(runes) < 7 {
		return MaskSlider(s, 1, 1)
	}
	return MaskSlider(s, 3, 4)
}

// MaskIDCard 脱敏身份证号（保留前 4 后 4）。
func MaskIDCard(s string) string {
	runes := []rune(s)
	if len(runes) <= 8 {
		return MaskSlider(s, 1, 1)
	}
	return MaskSlider(s, 4, 4)
}

// MaskName 脱敏姓名（支持中文、生僻字与 Emoji）。
func MaskName(s string) string {
	runes := []rune(s)
	switch len(runes) {
	case 0:
		return ""
	case 1:
		return "*"
	case 2:
		return string(runes[0]) + "*"
	default:
		return string(runes[0]) + strings.Repeat("*", len(runes)-2) + string(runes[len(runes)-1])
	}
}

// MaskEmail 按最后一个 '@' 拆分脱敏邮箱；无 '@' 的脏数据回退滑窗兜底绝不直出明文。
func MaskEmail(s string) string {
	if s == "" {
		return ""
	}
	at := strings.LastIndexByte(s, '@')
	if at <= 0 {
		return MaskSlider(s, 1, 1)
	}
	local := []rune(s[:at])
	domain := s[at:]
	if len(local) <= 1 {
		return "*" + domain
	}
	if len(local) == 2 {
		return string(local[0]) + "*" + domain
	}
	return string(local[0]) + "****" + string(local[len(local)-1]) + domain
}

// MaskBankCard 脱敏银行卡号（保留前 4 后 4）。
func MaskBankCard(s string) string {
	return MaskSlider(s, 4, 4)
}

// MaskFixedPhone 脱敏固定电话（保留区号前段与后 2 位）。
func MaskFixedPhone(s string) string {
	if idx := strings.IndexByte(s, '-'); idx > 0 && idx < len(s)-2 {
		return s[:idx+1] + MaskSlider(s[idx+1:], 0, 2)
	}
	return MaskSlider(s, 3, 2)
}

// MaskCarLicense 脱敏车牌号（保留前 2 后 1）。
func MaskCarLicense(s string) string {
	return MaskSlider(s, 2, 1)
}

// MaskIPv4 脱敏 IPv4 地址（保留前两段）。
func MaskIPv4(s string) string {
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is4() {
		return MaskSlider(s, 1, 1)
	}
	parts := strings.Split(addr.String(), ".")
	if len(parts) != 4 {
		return "*.*.*.*"
	}
	return parts[0] + "." + parts[1] + ".*.*"
}

// MaskIPv6 脱敏 IPv6 地址（保留前两组）。
func MaskIPv6(s string) string {
	addr, err := netip.ParseAddr(s)
	if err != nil || !addr.Is6() {
		return MaskSlider(s, 1, 1)
	}
	expanded := addr.StringExpanded()
	parts := strings.Split(expanded, ":")
	if len(parts) < 2 {
		return "****:****::"
	}
	return parts[0] + ":" + parts[1] + ":*:*:*"
}

func parseNonNegInt(s string) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func splitNonEmpty(s, sep string) []string {
	var out []string
	for _, item := range strings.Split(s, sep) {
		item = strings.TrimSpace(item)
		if item != "" {
			out = append(out, item)
		}
	}
	return out
}
