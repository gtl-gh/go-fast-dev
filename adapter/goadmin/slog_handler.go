package goadmin

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	corelogger "github.com/go-admin-team/go-admin-core/v2/logger"
)

// SlogHandler 将标准库 log/slog 记录桥接到 go-admin-core/v2/logger.Logger。
// 并发安全：attrs/groups 复制生成不可变子 Handler。
type SlogHandler struct {
	target corelogger.Logger
	level  slog.Leveler
	attrs  []slog.Attr
	groups []string
}

// NewSlogHandler 创建桥接至 go-admin-core logger 的 slog.Handler。
func NewSlogHandler(target corelogger.Logger, level slog.Leveler) *SlogHandler {
	if level == nil {
		level = slog.LevelInfo
	}
	return &SlogHandler{target: target, level: level}
}

// Enabled 判断指定日志级别是否开启。
func (h *SlogHandler) Enabled(_ context.Context, lvl slog.Level) bool {
	return h.target != nil && lvl >= h.level.Level()
}

// Handle 格式化结构化属性并转发至 go-admin-core logger。
func (h *SlogHandler) Handle(_ context.Context, r slog.Record) error {
	if h.target == nil {
		return nil
	}
	fields := make(map[string]any, len(h.attrs)+r.NumAttrs())
	prefix := ""
	if len(h.groups) > 0 {
		prefix = strings.Join(h.groups, ".") + "."
	}
	for _, a := range h.attrs {
		fields[prefix+a.Key] = a.Value.Any()
	}
	r.Attrs(func(a slog.Attr) bool {
		fields[prefix+a.Key] = a.Value.Any()
		return true
	})

	var lvl corelogger.Level
	switch {
	case r.Level >= slog.LevelError:
		lvl = corelogger.ErrorLevel
	case r.Level >= slog.LevelWarn:
		lvl = corelogger.WarnLevel
	case r.Level >= slog.LevelInfo:
		lvl = corelogger.InfoLevel
	default:
		lvl = corelogger.DebugLevel
	}
	h.target.Fields(fields).Log(lvl, fmt.Sprint(r.Message))
	return nil
}

// WithAttrs 返回附加了预设属性的新 Handler 副本。
func (h *SlogHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cp := *h
	cp.attrs = append(append([]slog.Attr(nil), h.attrs...), attrs...)
	return &cp
}

// WithGroup 返回附加了分组前缀的新 Handler 副本。
func (h *SlogHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	cp := *h
	cp.groups = append(append([]string(nil), h.groups...), name)
	return &cp
}
