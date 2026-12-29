package file

import (
	"fmt"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/gtl-gh/go-fast-dev/dbx"
	"github.com/gtl-gh/go-fast-dev/errx"
)

var windowsReservedNames = map[string]struct{}{
	"CON": {}, "PRN": {}, "AUX": {}, "NUL": {},
	"COM1": {}, "COM2": {}, "COM3": {}, "COM4": {}, "COM5": {}, "COM6": {}, "COM7": {}, "COM8": {}, "COM9": {},
	"LPT1": {}, "LPT2": {}, "LPT3": {}, "LPT4": {}, "LPT5": {}, "LPT6": {}, "LPT7": {}, "LPT8": {}, "LPT9": {},
}

// SanitizeFilename 对展示文件名执行 UTF-8/NFKC 校验、控制符/BiDi/路径符拦截与首段 Windows 保留名检查，
// 返回清洗后的展示名与小写无点扩展名。
func SanitizeFilename(raw string, cfg *Config) (cleanName string, ext string, err error) {
	if !utf8.ValidString(raw) {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名包含非法 UTF-8 字节")
	}
	if strings.ContainsAny(raw, "\x00\r\n/\\") {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名包含非法控制字符或路径分隔符")
	}
	normalized := norm.NFKC.String(raw)
	for _, r := range normalized {
		if unicode.IsControl(r) || isBiDiOverride(r) {
			return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名包含非法不可见字符")
		}
		if r == '/' || r == '\\' || r == ':' || r == '*' || r == '?' || r == '"' || r == '<' || r == '>' || r == '|' {
			return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名包含非法字符")
		}
	}

	// 拒绝尾随空格与点以及路径穿越片段。
	if normalized == "" || normalized == "." || normalized == ".." || strings.Contains(normalized, "..") {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名不合法")
	}
	if strings.HasSuffix(normalized, " ") || strings.HasSuffix(normalized, ".") {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名不能以空格或点结尾")
	}
	if len([]rune(normalized)) > 200 {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名过长")
	}

	// 校验首个 '.' 前的主名（去除尾空格），拦截 CON.a.jpg / "NUL .txt" 等 Windows 保留名绕过。
	firstSeg, _, _ := strings.Cut(normalized, ".")
	baseUpper := strings.ToUpper(strings.TrimRight(firstSeg, " "))
	if _, reserved := windowsReservedNames[baseUpper]; reserved {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidName).WithMessage("文件名使用了系统保留名称")
	}

	rawExt := strings.ToLower(strings.TrimPrefix(filepath.Ext(normalized), "."))
	if rawExt == "" {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidType).WithMessage("文件缺少扩展名")
	}
	if cfg != nil && !cfg.IsExtAllowed(rawExt) {
		return "", "", errx.ErrBadRequest.WithCode(errx.CodeFileInvalidType).WithMessage("不支持的文件类型")
	}
	return normalized, rawExt, nil
}

// GenerateStorageKey 生成基于单调 UUID v7 + 小写白名单后缀的隔离存储对象键。
func GenerateStorageKey(prefix, ext string) string {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	name := dbx.NewUUIDv7() + "." + ext
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" {
		return name
	}
	return fmt.Sprintf("%s/%s", prefix, name)
}

func isBiDiOverride(r rune) bool {
	return (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) || r == 0x200E || r == 0x200F
}
