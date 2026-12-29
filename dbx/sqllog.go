package dbx

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

// SQLLogConfig 控制脱敏截断 GORM SQL 日志器行为。
type SQLLogConfig struct {
	SlowThreshold             time.Duration `yaml:"slow_threshold" json:"slow_threshold"`
	IgnoreRecordNotFoundError bool          `yaml:"ignore_record_not_found_error" json:"ignore_record_not_found_error"`
	LogAll                    bool          `yaml:"log_all" json:"log_all"`
	MaxSQLBytes               int           `yaml:"max_sql_bytes" json:"max_sql_bytes"`
	IgnoreTables              []string      `yaml:"ignore_tables" json:"ignore_tables"`
}

// SetDefaults 填充默认阈值。
func (c *SQLLogConfig) SetDefaults() {
	if c.SlowThreshold <= 0 {
		c.SlowThreshold = 200 * time.Millisecond
	}
	if c.MaxSQLBytes <= 0 {
		c.MaxSQLBytes = 4096
	}
}

// Validate 校验配置有效性。
func (c *SQLLogConfig) Validate() error {
	if c.SlowThreshold < 0 {
		return errors.New("dbx: slow threshold cannot be negative")
	}
	return nil
}

// SQLLogger 实现 gorm/logger.Interface，默认仅记录慢 SQL 与错误 SQL，
// 并将单引号字符串字面量剥离/脱敏后截断，避免密码/Token/大字段明文落盘。
// 并发安全：构建后仅读取不可变字段。
type SQLLogger struct {
	logger       *slog.Logger
	cfg          SQLLogConfig
	level        gormlogger.LogLevel
	ignoreTableR []*regexp.Regexp
}

// NewSQLLogger 创建脱敏截断 GORM SQL 日志器。
func NewSQLLogger(l *slog.Logger, cfg SQLLogConfig) *SQLLogger {
	if l == nil {
		l = slog.Default()
	}
	cfg.SetDefaults()
	var regs []*regexp.Regexp
	for _, tbl := range cfg.IgnoreTables {
		tbl = strings.TrimSpace(tbl)
		if !isSafeIdent(tbl) {
			continue
		}
		regs = append(regs, regexp.MustCompile(`(?i)\b`+regexp.QuoteMeta(tbl)+`\b`))
	}
	lvl := gormlogger.Warn
	if cfg.LogAll {
		lvl = gormlogger.Info
	}
	return &SQLLogger{
		logger:       l,
		cfg:          cfg,
		level:        lvl,
		ignoreTableR: regs,
	}
}

// LogMode 返回调整日志级别后的新日志器副本。
func (l *SQLLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	cp := *l
	cp.level = level
	return &cp
}

// Info 记录信息日志。
func (l *SQLLogger) Info(ctx context.Context, msg string, data ...any) {
	if l.level >= gormlogger.Info {
		l.logger.InfoContext(ctx, msg, "args", data)
	}
}

// Warn 记录警告日志。
func (l *SQLLogger) Warn(ctx context.Context, msg string, data ...any) {
	if l.level >= gormlogger.Warn {
		l.logger.WarnContext(ctx, msg, "args", data)
	}
}

// Error 记录错误日志。
func (l *SQLLogger) Error(ctx context.Context, msg string, data ...any) {
	if l.level >= gormlogger.Error {
		l.logger.ErrorContext(ctx, msg, "args", data)
	}
}

// Trace 记录慢 SQL 与错误 SQL；当 cfg.LogAll 为 true 时记录全部 SQL。
func (l *SQLLogger) Trace(ctx context.Context, begin time.Time, fc func() (string, int64), err error) {
	if l.level <= gormlogger.Silent {
		return
	}
	elapsed := time.Since(begin)
	isErr := err != nil && !(l.cfg.IgnoreRecordNotFoundError && errors.Is(err, gorm.ErrRecordNotFound))
	isSlow := l.cfg.SlowThreshold > 0 && elapsed > l.cfg.SlowThreshold
	if !isErr && !isSlow && !l.cfg.LogAll {
		return
	}

	sqlStr, rows := fc()
	// 先剥离单引号字符串字面量再匹配 IgnoreTables，防止业务值恰好含表名导致错误跳过慢 SQL 日志。
	sanitized := stripSingleQuotedLiterals(sqlStr)
	for _, re := range l.ignoreTableR {
		if re.MatchString(sanitized) {
			return
		}
	}
	sanitized = truncateSQL(sanitized, l.cfg.MaxSQLBytes)

	switch {
	case isErr && l.level >= gormlogger.Error:
		l.logger.ErrorContext(ctx, "gorm sql error",
			"elapsed_ms", elapsed.Milliseconds(),
			"rows", rows,
			"sql", sanitized,
			"err", err,
		)
	case isSlow && l.level >= gormlogger.Warn:
		l.logger.WarnContext(ctx, "gorm slow sql",
			"elapsed_ms", elapsed.Milliseconds(),
			"rows", rows,
			"sql", sanitized,
		)
	case l.cfg.LogAll && l.level >= gormlogger.Info:
		l.logger.InfoContext(ctx, "gorm sql",
			"elapsed_ms", elapsed.Milliseconds(),
			"rows", rows,
			"sql", sanitized,
		)
	}
}

// stripSingleQuotedLiterals 将 SQL 单引号字面量替换为 '?'，同时正确处理 ” 与 \' 转义。
func stripSingleQuotedLiterals(sql string) string {
	if !strings.ContainsRune(sql, '\'') {
		return sql
	}
	var b strings.Builder
	b.Grow(len(sql))
	inQuote := false
	for i := 0; i < len(sql); i++ {
		ch := sql[i]
		if !inQuote {
			if ch == '\'' {
				inQuote = true
				b.WriteByte('?')
				continue
			}
			b.WriteByte(ch)
			continue
		}
		if ch == '\\' && i+1 < len(sql) {
			i++
			continue
		}
		if ch == '\'' {
			if i+1 < len(sql) && sql[i+1] == '\'' {
				i++
				continue
			}
			inQuote = false
		}
	}
	return b.String()
}

func truncateSQL(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "...(truncated)"
}
