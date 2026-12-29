package file

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// inlineSafeTypes 仅允许绝对安全的非脚本化媒体类型内联预览（严禁 html/svg/xml）。
var inlineSafeTypes = map[string]bool{
	"image/jpeg":      true,
	"image/png":       true,
	"image/gif":       true,
	"image/webp":      true,
	"application/pdf": true,
	"audio/mpeg":      true,
	"video/mp4":       true,
	"video/quicktime": true,
}

// ApplySafeResponseHeaders 强制注入下载/预览沙箱安全头与 RFC 5987 文件名编码。
func ApplySafeResponseHeaders(h http.Header, filename, contentType string, inline bool) {
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Access-Control-Expose-Headers", "Content-Disposition")

	baseCT := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	disposition := "attachment"
	if inline && inlineSafeTypes[baseCT] {
		disposition = "inline"
	} else if baseCT == "" || baseCT == "text/html" || baseCT == "image/svg+xml" || strings.Contains(baseCT, "xml") {
		contentType = "application/octet-stream"
	}
	if contentType != "" {
		h.Set("Content-Type", contentType)
	}

	safeASCII := asciiFallback(filename)
	encoded := url.PathEscape(filename)
	encoded = strings.ReplaceAll(encoded, "+", "%20")
	h.Set("Content-Disposition", fmt.Sprintf(`%s; filename="%s"; filename*=UTF-8''%s`, disposition, safeASCII, encoded))
}

func asciiFallback(name string) string {
	var b strings.Builder
	for _, r := range name {
		if r >= 0x20 && r <= 0x7E && r != '"' && r != '\\' && r != ';' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "download"
	}
	return b.String()
}
