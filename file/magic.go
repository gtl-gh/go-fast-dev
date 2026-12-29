package file

import (
	"archive/zip"
	"bytes"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/gtl-gh/go-fast-dev/errx"
)

const magicReadSize = 4096

// ValidateHeader 执行大小硬上限与前 4KB 魔数校验（未知类型默认 Fail-Closed）。
// 对 OOXML（docx/xlsx/pptx）额外验证 ZIP Central Directory 包含 [Content_Types].xml，防 .jar/.war 改名伪造。
func ValidateHeader(r io.ReadSeeker, size int64, ext string, cfg *Config) error {
	ext = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(ext), "."))
	if cfg != nil {
		if !cfg.IsExtAllowed(ext) {
			return errx.ErrBadRequest.WithCode(errx.CodeFileInvalidType).WithMessage("不支持的文件扩展名")
		}
		if size <= 0 || size > cfg.MaxFileSize {
			return errx.ErrPayloadTooLarge.WithCode(errx.CodeFileTooLarge).WithMessage("文件大小超过允许上限")
		}
	} else if size <= 0 {
		return errx.ErrBadRequest.WithCode(errx.CodeFileInvalidType).WithMessage("文件不能为空")
	}

	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return err
	}
	buf := make([]byte, magicReadSize)
	n, err := io.ReadFull(r, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return err
	}
	head := buf[:n]
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return err
	}

	if !matchMagic(ext, head) {
		return errx.ErrBadRequest.WithCode(errx.CodeFileInvalidType).WithMessage("文件内容与扩展名不匹配")
	}

	// OOXML 结构校验：必须存在 [Content_Types].xml 条目。
	if ext == "docx" || ext == "xlsx" || ext == "pptx" {
		ra, ok := r.(io.ReaderAt)
		if !ok {
			data, readErr := io.ReadAll(io.LimitReader(r, cfg.MaxFileSize))
			if readErr != nil {
				return readErr
			}
			ra = bytes.NewReader(data)
			size = int64(len(data))
		}
		if !hasOOXMLContentTypes(ra, size) {
			return errx.ErrBadRequest.WithCode(errx.CodeFileInvalidType).WithMessage("非法 Office 文档结构")
		}
	}
	return nil
}

func matchMagic(ext string, head []byte) bool {
	switch ext {
	case "jpg", "jpeg":
		return len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF
	case "png":
		return bytes.HasPrefix(head, []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A})
	case "gif":
		return bytes.HasPrefix(head, []byte("GIF87a")) || bytes.HasPrefix(head, []byte("GIF89a"))
	case "webp":
		return len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP"
	case "pdf":
		return bytes.HasPrefix(head, []byte("%PDF-"))
	case "zip", "docx", "xlsx", "pptx":
		return bytes.HasPrefix(head, []byte{0x50, 0x4B, 0x03, 0x04}) ||
			bytes.HasPrefix(head, []byte{0x50, 0x4B, 0x05, 0x06}) ||
			bytes.HasPrefix(head, []byte{0x50, 0x4B, 0x07, 0x08})
	case "mp3":
		return bytes.HasPrefix(head, []byte("ID3")) ||
			(len(head) >= 2 && head[0] == 0xFF && (head[1]&0xE0) == 0xE0)
	case "mp4", "mov":
		// MP4/MOV 以 4 字节 big-endian box size + "ftyp" 开头。
		return len(head) >= 12 && string(head[4:8]) == "ftyp"
	case "txt", "csv":
		// 文本类要求合法 UTF-8 且不含 NUL 二进制字节。
		return utf8.Valid(head) && bytes.IndexByte(head, 0) == -1
	default:
		// 未知扩展名默认 Fail-Closed 拒绝。
		return false
	}
}

func hasOOXMLContentTypes(ra io.ReaderAt, size int64) bool {
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return false
	}
	for _, f := range zr.File {
		if f.Name == "[Content_Types].xml" {
			return true
		}
	}
	return false
}
