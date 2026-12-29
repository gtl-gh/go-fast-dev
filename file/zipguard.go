package file

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path"
	"strings"

	"github.com/gtl-gh/go-fast-dev/errx"
)

// InspectArchive 基于 Central Directory 检查压缩包 ZipBomb 与 ZipSlip 风险。
// 共享全局解压预算，拒绝对路径、'..' 与 Unix 符号链接（os.ModeSymlink）。
func InspectArchive(ra io.ReaderAt, size int64, cfg Config) error {
	cfg.SetDefaults()
	var budget int64
	entries := 0
	return inspectZipRecursive(ra, size, cfg, 1, &entries, &budget)
}

func inspectZipRecursive(ra io.ReaderAt, size int64, cfg Config, depth int, entries *int, budget *int64) error {
	if depth > cfg.ZipMaxDepth {
		return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包嵌套层级超过上限")
	}
	zr, err := zip.NewReader(ra, size)
	if err != nil {
		return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("无效压缩包结构")
	}
	for _, f := range zr.File {
		*entries++
		if *entries > cfg.ZipMaxEntries {
			return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包条目数量超过上限")
		}
		if err := validateZipEntryName(f.Name); err != nil {
			return err
		}
		// 拒绝 Unix 符号链接防止解压逃逸。
		if f.Mode()&os.ModeSymlink != 0 {
			return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包禁止包含符号链接")
		}

		// 流式核验实际解压字节数并累计全局预算，不信任头部伪造的 UncompressedSize64。
		rc, err := f.Open()
		if err != nil {
			return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包条目无法读取")
		}
		remain := cfg.ZipMaxTotalBytes - *budget + 1
		if remain < 1 {
			_ = rc.Close()
			return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包解压总大小超过上限")
		}
		actual, copyErr := io.Copy(io.Discard, io.LimitReader(rc, remain))
		_ = rc.Close()
		if copyErr != nil {
			return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包条目解压失败")
		}
		*budget += actual
		if *budget > cfg.ZipMaxTotalBytes {
			return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包解压总大小超过上限")
		}
		// 小于 1MB 的合法文本/XML 条目免检压缩比，避免误杀正常 Office 文档。
		if actual >= (1<<20) && f.CompressedSize64 > 0 {
			ratio := float64(actual) / float64(f.CompressedSize64)
			if ratio > cfg.ZipMaxRatio {
				return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包压缩比异常")
			}
		}

		// 对嵌套 ZIP 按真实魔数检查（不仅靠 .zip 后缀）。
		if depth < cfg.ZipMaxDepth && actual > 0 && actual <= (16<<20) {
			rc2, err := f.Open()
			if err != nil {
				continue
			}
			var head [4]byte
			n, _ := io.ReadFull(rc2, head[:])
			if n == 4 && (bytes.HasPrefix(head[:], []byte{0x50, 0x4B, 0x03, 0x04}) || bytes.HasPrefix(head[:], []byte{0x50, 0x4B, 0x05, 0x06})) {
				nested, readErr := io.ReadAll(io.LimitReader(io.MultiReader(bytes.NewReader(head[:n]), rc2), 16<<20))
				_ = rc2.Close()
				if readErr == nil {
					if err := inspectZipRecursive(bytes.NewReader(nested), int64(len(nested)), cfg, depth+1, entries, budget); err != nil {
						return err
					}
				}
			} else {
				_ = rc2.Close()
			}
		}
	}
	return nil
}

func validateZipEntryName(name string) error {
	if name == "" || strings.ContainsRune(name, '\x00') {
		return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包条目名称非法")
	}
	// 统一按 POSIX 分隔符检查 Windows 与 Unix 双重路径穿越。
	norm := strings.ReplaceAll(name, "\\", "/")
	if strings.HasPrefix(norm, "/") || (len(norm) >= 2 && norm[1] == ':') {
		return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包禁止包含绝对路径")
	}
	cleaned := path.Clean(norm)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(norm, "/../") || strings.HasPrefix(norm, "../") {
		return errx.ErrBadRequest.WithCode(errx.CodeFileArchiveUnsafe).WithMessage("压缩包存在路径穿越风险")
	}
	return nil
}
