package logger

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"strings"
	"sync"
)

// Level 定义日志级别。
type Level int8

const (
	// TraceLevel 表示比 Debug 更细粒度的追踪日志。
	TraceLevel Level = iota - 2
	// DebugLevel 表示调试日志。
	DebugLevel
	// InfoLevel 表示常规运行信息日志。
	InfoLevel
	// WarnLevel 表示需关注的告警日志。
	WarnLevel
	// ErrorLevel 表示错误日志。
	ErrorLevel
	// FatalLevel 表示致命错误日志（包级 Fatal/Fatalf 会退出进程）。
	FatalLevel
)

// String 返回日志级别名称。
func (l Level) String() string {
	switch l {
	case TraceLevel:
		return "trace"
	case DebugLevel:
		return "debug"
	case InfoLevel:
		return "info"
	case WarnLevel:
		return "warn"
	case ErrorLevel:
		return "error"
	case FatalLevel:
		return "fatal"
	default:
		return ""
	}
}

// LevelForGorm 将 Level 映射为 gorm/logger.LogLevel 数值。
func (l Level) LevelForGorm() int {
	switch l {
	case FatalLevel, ErrorLevel:
		return 2
	case WarnLevel:
		return 3
	case InfoLevel, DebugLevel, TraceLevel:
		return 4
	default:
		return 1
	}
}

// Enabled 判断目标级别是否达到当前输出阈值。
func (l Level) Enabled(lvl Level) bool {
	return lvl >= l
}

// GetLevel 将字符串解析为 Level，未知字符串默认回退为 InfoLevel 并返回错误。
func GetLevel(levelStr string) (Level, error) {
	switch strings.ToLower(strings.TrimSpace(levelStr)) {
	case TraceLevel.String():
		return TraceLevel, nil
	case DebugLevel.String():
		return DebugLevel, nil
	case InfoLevel.String():
		return InfoLevel, nil
	case WarnLevel.String():
		return WarnLevel, nil
	case ErrorLevel.String():
		return ErrorLevel, nil
	case FatalLevel.String():
		return FatalLevel, nil
	default:
		return InfoLevel, fmt.Errorf("unknown level string %q, defaulting to InfoLevel", levelStr)
	}
}

// Options 保存 Logger 配置选项。
type Options struct {
	Level   Level
	Fields  map[string]any
	Out     io.Writer
	Context context.Context
}

// Option 是配置 Logger Options 的函数选项。
type Option func(*Options)

// WithLevel 设置日志级别。
func WithLevel(level Level) Option {
	return func(o *Options) {
		o.Level = level
	}
}

// WithOutput 设置日志输出目标。
func WithOutput(out io.Writer) Option {
	return func(o *Options) {
		o.Out = out
	}
}

// WithFields 设置默认结构化字段。
func WithFields(fields map[string]any) Option {
	return func(o *Options) {
		o.Fields = maps.Clone(fields)
	}
}

// WithContext 设置关联上下文。
func WithContext(ctx context.Context) Option {
	return func(o *Options) {
		o.Context = ctx
	}
}

// Logger 定义统一日志接口。
type Logger interface {
	Init(options ...Option) error
	Options() Options
	Fields(fields map[string]any) Logger
	Log(level Level, v ...any)
	Logf(level Level, format string, v ...any)
	String() string
}

// DefaultLogger 是全局默认日志实例，基于标准库 log/slog。
var DefaultLogger Logger = NewLogger()

type slogLogger struct {
	mu     sync.RWMutex
	opts   Options
	slog   *slog.Logger
	fields map[string]any
}

// NewLogger 创建基于标准库 log/slog 的 Logger 实例。
func NewLogger(opts ...Option) Logger {
	l := &slogLogger{
		opts: Options{
			Level: InfoLevel,
			Out:   os.Stdout,
		},
	}
	_ = l.Init(opts...)
	return l
}

func toSlogLevel(l Level) slog.Level {
	switch l {
	case TraceLevel, DebugLevel:
		return slog.LevelDebug
	case InfoLevel:
		return slog.LevelInfo
	case WarnLevel:
		return slog.LevelWarn
	case ErrorLevel, FatalLevel:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func (l *slogLogger) Init(options ...Option) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, opt := range options {
		if opt != nil {
			opt(&l.opts)
		}
	}
	if l.opts.Out == nil {
		l.opts.Out = os.Stdout
	}
	if l.opts.Fields != nil {
		l.fields = maps.Clone(l.opts.Fields)
	}
	lvl := new(slog.LevelVar)
	lvl.Set(toSlogLevel(l.opts.Level))
	l.slog = slog.New(slog.NewTextHandler(l.opts.Out, &slog.HandlerOptions{Level: lvl}))
	return nil
}

func (l *slogLogger) Options() Options {
	l.mu.RLock()
	defer l.mu.RUnlock()
	cp := l.opts
	cp.Fields = maps.Clone(l.fields)
	return cp
}

func (l *slogLogger) Fields(fields map[string]any) Logger {
	l.mu.RLock()
	base := maps.Clone(l.fields)
	opts := l.opts
	sl := l.slog
	l.mu.RUnlock()

	if base == nil {
		base = make(map[string]any, len(fields))
	}
	for k, v := range fields {
		base[k] = v
	}
	return &slogLogger{
		opts:   opts,
		slog:   sl,
		fields: base,
	}
}

func (l *slogLogger) logMessage(level Level, msg string) {
	l.mu.RLock()
	minLvl := l.opts.Level
	sl := l.slog
	fields := l.fields
	l.mu.RUnlock()

	if !minLvl.Enabled(level) || sl == nil {
		return
	}
	attrs := make([]any, 0, len(fields)*2)
	for k, v := range fields {
		attrs = append(attrs, k, v)
	}
	sl.Log(context.Background(), toSlogLevel(level), msg, attrs...)
}

func (l *slogLogger) Log(level Level, v ...any) {
	l.logMessage(level, fmt.Sprint(v...))
}

func (l *slogLogger) Logf(level Level, format string, v ...any) {
	l.logMessage(level, fmt.Sprintf(format, v...))
}

func (l *slogLogger) String() string {
	return "slog"
}

// Init 初始化全局默认 Logger。
func Init(opts ...Option) error { return DefaultLogger.Init(opts...) }

// Fields 基于全局默认 Logger 返回附加字段的新 Logger。
func Fields(fields map[string]any) Logger { return DefaultLogger.Fields(fields) }

// Log 使用全局默认 Logger 输出日志。
func Log(level Level, v ...any) { DefaultLogger.Log(level, v...) }

// Logf 使用全局默认 Logger 输出格式化日志。
func Logf(level Level, format string, v ...any) { DefaultLogger.Logf(level, format, v...) }

// String 返回全局默认 Logger 名称。
func String() string { return DefaultLogger.String() }

// Info 输出 Info 级别日志。
func Info(args ...any) { DefaultLogger.Log(InfoLevel, args...) }

// Infof 输出格式化 Info 级别日志。
func Infof(template string, args ...any) { DefaultLogger.Logf(InfoLevel, template, args...) }

// Trace 输出 Trace 级别日志。
func Trace(args ...any) { DefaultLogger.Log(TraceLevel, args...) }

// Tracef 输出格式化 Trace 级别日志。
func Tracef(template string, args ...any) { DefaultLogger.Logf(TraceLevel, template, args...) }

// Debug 输出 Debug 级别日志。
func Debug(args ...any) { DefaultLogger.Log(DebugLevel, args...) }

// Debugf 输出格式化 Debug 级别日志。
func Debugf(template string, args ...any) { DefaultLogger.Logf(DebugLevel, template, args...) }

// Warn 输出 Warn 级别日志。
func Warn(args ...any) { DefaultLogger.Log(WarnLevel, args...) }

// Warnf 输出格式化 Warn 级别日志。
func Warnf(template string, args ...any) { DefaultLogger.Logf(WarnLevel, template, args...) }

// Error 输出 Error 级别日志。
func Error(args ...any) { DefaultLogger.Log(ErrorLevel, args...) }

// Errorf 输出格式化 Error 级别日志。
func Errorf(template string, args ...any) { DefaultLogger.Logf(ErrorLevel, template, args...) }

// Fatal 输出 Fatal 级别日志并退出进程。
func Fatal(args ...any) {
	DefaultLogger.Log(FatalLevel, args...)
	os.Exit(1)
}

// Fatalf 输出格式化 Fatal 级别日志并退出进程。
func Fatalf(template string, args ...any) {
	DefaultLogger.Logf(FatalLevel, template, args...)
	os.Exit(1)
}

// V 判断指定日志级别是否低于或等于当前阈值。
func V(lvl Level, log Logger) bool {
	if log == nil {
		log = DefaultLogger
	}
	return log.Options().Level <= lvl
}

// Helper 是面向 API、Service、Job 层的日志辅助器，支持预设字段链式调用。
type Helper struct {
	Logger
	fields map[string]any
}

// NewHelper 创建 Helper 实例。
func NewHelper(log Logger) *Helper {
	if log == nil {
		log = DefaultLogger
	}
	return &Helper{Logger: log}
}

func (h *Helper) withMerged(extra map[string]any) *Helper {
	merged := maps.Clone(h.fields)
	if merged == nil {
		merged = make(map[string]any, len(extra))
	}
	for k, v := range extra {
		merged[k] = v
	}
	return &Helper{Logger: h.Logger, fields: merged}
}

func (h *Helper) kvToMap(kvs ...any) map[string]any {
	m := maps.Clone(h.fields)
	if m == nil {
		m = make(map[string]any, len(kvs)/2)
	}
	for i := 0; i+1 < len(kvs); i += 2 {
		m[fmt.Sprint(kvs[i])] = kvs[i+1]
	}
	return m
}

func (h *Helper) ensureLogger() Logger {
	if h == nil || h.Logger == nil {
		return DefaultLogger
	}
	return h.Logger
}

// Info 输出 Info 日志。
func (h *Helper) Info(args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(InfoLevel) {
		l.Fields(h.fields).Log(InfoLevel, args...)
	}
}

// Infof 输出格式化 Info 日志。
func (h *Helper) Infof(template string, args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(InfoLevel) {
		l.Fields(h.fields).Logf(InfoLevel, template, args...)
	}
}

// Infow 输出带键值字段的 Info 日志。
func (h *Helper) Infow(msg string, kvs ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(InfoLevel) {
		l.Fields(h.kvToMap(kvs...)).Log(InfoLevel, msg)
	}
}

// Trace 输出 Trace 日志。
func (h *Helper) Trace(args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(TraceLevel) {
		l.Fields(h.fields).Log(TraceLevel, args...)
	}
}

// Tracef 输出格式化 Trace 日志。
func (h *Helper) Tracef(template string, args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(TraceLevel) {
		l.Fields(h.fields).Logf(TraceLevel, template, args...)
	}
}

// Debug 输出 Debug 日志。
func (h *Helper) Debug(args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(DebugLevel) {
		l.Fields(h.fields).Log(DebugLevel, args...)
	}
}

// Debugf 输出格式化 Debug 日志。
func (h *Helper) Debugf(template string, args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(DebugLevel) {
		l.Fields(h.fields).Logf(DebugLevel, template, args...)
	}
}

// Warn 输出 Warn 日志。
func (h *Helper) Warn(args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(WarnLevel) {
		l.Fields(h.fields).Log(WarnLevel, args...)
	}
}

// Warnf 输出格式化 Warn 日志。
func (h *Helper) Warnf(template string, args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(WarnLevel) {
		l.Fields(h.fields).Logf(WarnLevel, template, args...)
	}
}

// Error 输出 Error 日志。
func (h *Helper) Error(args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(ErrorLevel) {
		l.Fields(h.fields).Log(ErrorLevel, args...)
	}
}

// Errorf 输出格式化 Error 日志。
func (h *Helper) Errorf(template string, args ...any) {
	l := h.ensureLogger()
	if l.Options().Level.Enabled(ErrorLevel) {
		l.Fields(h.fields).Logf(ErrorLevel, template, args...)
	}
}

// Fatal 输出 Fatal 日志并退出进程。
func (h *Helper) Fatal(args ...any) {
	l := h.ensureLogger()
	l.Fields(h.fields).Log(FatalLevel, args...)
	os.Exit(1)
}

// Fatalf 输出格式化 Fatal 日志并退出进程。
func (h *Helper) Fatalf(template string, args ...any) {
	l := h.ensureLogger()
	l.Fields(h.fields).Logf(FatalLevel, template, args...)
	os.Exit(1)
}

// WithError 附加 error 字段并返回新 Helper。
func (h *Helper) WithError(err error) *Helper {
	return h.withMerged(map[string]any{"error": err})
}

// WithFields 附加多个字段并返回新 Helper。
func (h *Helper) WithFields(fields map[string]any) *Helper {
	return h.withMerged(fields)
}

// SlogHandler 将标准库 log/slog 记录桥接到 Logger 接口。
// 并发安全：attrs/groups 复制生成不可变子 Handler。
type SlogHandler struct {
	target Logger
	level  slog.Leveler
	attrs  []slog.Attr
	groups []string
}

// NewSlogHandler 创建桥接至 Logger 的 slog.Handler。
func NewSlogHandler(target Logger, level slog.Leveler) *SlogHandler {
	if level == nil {
		level = slog.LevelInfo
	}
	return &SlogHandler{target: target, level: level}
}

// Enabled 判断指定日志级别是否开启。
func (h *SlogHandler) Enabled(_ context.Context, lvl slog.Level) bool {
	return h.target != nil && lvl >= h.level.Level()
}

// Handle 格式化结构化属性并转发至目标 Logger。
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

	var lvl Level
	switch {
	case r.Level >= slog.LevelError:
		lvl = ErrorLevel
	case r.Level >= slog.LevelWarn:
		lvl = WarnLevel
	case r.Level >= slog.LevelInfo:
		lvl = InfoLevel
	default:
		lvl = DebugLevel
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
