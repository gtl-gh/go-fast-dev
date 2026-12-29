package excel

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/go-playground/validator/v10"
)

// 全局单例校验器，消除每行新建导致的内存泄漏。
var defaultValidator = validator.New()

// DefaultMaxReportRows 定义常规报表模式默认最大行数上限（防 OOM）。
const DefaultMaxReportRows = 20000

// RowError 描述导入校验失败的结构化单行错误（严禁拼 <br/> HTML）。
type RowError struct {
	Row     int    `json:"row"`
	Column  string `json:"column,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

// Column 描述导出或导入的一列元数据。
type Column struct {
	Field    string
	Header   string
	Required bool
	Comment  string
	DictType string
	Width    float64
}

// SanitizeExcelFormula 防御 CSV/Excel 公式注入（对 =、+、-、@、\t、\r 开头的值前置单引号）。
func SanitizeExcelFormula(val string) string {
	if val == "" {
		return ""
	}
	first := val[0]
	if first == '=' || first == '+' || first == '-' || first == '@' || first == '\t' || first == '\r' {
		return "'" + val
	}
	return val
}

// SanitizeSheetName 清洗非法 Sheet 字符并截断至 Excel 规范的 31 个字符以内。
func SanitizeSheetName(name string) string {
	r := strings.NewReplacer("\\", "_", "/", "_", "?", "_", "*", "_", "[", "_", "]", "_", ":", "_")
	clean := strings.TrimSpace(r.Replace(name))
	if clean == "" {
		return "Sheet1"
	}
	runes := []rune(clean)
	if len(runes) > 31 {
		clean = string(runes[:31])
	}
	return clean
}

// ApplyDownloadHeaders 写入 RFC 5987 文件名编码与防缓存/Expose-Headers 响应头。
func ApplyDownloadHeaders(h http.Header, filename, contentType string) {
	if contentType == "" {
		contentType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	}
	h.Set("Content-Type", contentType)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Access-Control-Expose-Headers", "Content-Disposition")
	if !utf8.ValidString(filename) || filename == "" {
		filename = "export.xlsx"
	}
	var ascii strings.Builder
	for _, r := range filename {
		if r >= 0x20 && r <= 0x7E && r != '"' && r != '\\' && r != ';' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	enc := strings.ReplaceAll(url.PathEscape(filename), "+", "%20")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"; filename*=UTF-8''%s`, ascii.String(), enc))
}

// FilterColumns 按 IncludeFields / ExcludeFields 动态裁剪导出列。
func FilterColumns(cols []Column, include, exclude []string) []Column {
	inc := toSet(include)
	exc := toSet(exclude)
	out := make([]Column, 0, len(cols))
	for _, c := range cols {
		if len(inc) > 0 {
			if _, ok := inc[c.Field]; !ok {
				continue
			}
		}
		if _, banned := exc[c.Field]; banned {
			continue
		}
		out = append(out, c)
	}
	return out
}

// Validator 返回包级单例 validator.Validate。
func Validator() *validator.Validate {
	return defaultValidator
}

func toSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	m := make(map[string]struct{}, len(items))
	for _, s := range items {
		if s != "" {
			m[s] = struct{}{}
		}
	}
	return m
}
