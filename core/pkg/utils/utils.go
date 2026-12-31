// Package utils 提供文件类型识别与目录创建等常用辅助函数。
package utils

import (
	"os"
	"strings"
)

// IsNotExistMkDir 当目录不存在时递归创建。
func IsNotExistMkDir(src string) error {
	if _, err := os.Stat(src); os.IsNotExist(err) {
		return os.MkdirAll(src, 0o750)
	}
	return nil
}

// GetType 根据扩展名返回文件类别标识。
func GetType(p string) (string, error) {
	idx := strings.LastIndexByte(p, '.')
	if idx < 0 || idx == len(p)-1 {
		return "", nil
	}
	ext := strings.ToLower(p[idx+1:])
	switch ext {
	case "jpg", "jpeg", "png", "gif", "bmp", "webp", "svg":
		return "image", nil
	case "mp4", "avi", "mov", "mkv", "webm":
		return "video", nil
	case "mp3", "wav", "ogg", "flac":
		return "audio", nil
	default:
		return ext, nil
	}
}
