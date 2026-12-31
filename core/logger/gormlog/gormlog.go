// Package gormlog 将 core/logger 适配为 GORM 的 logger.Interface。
package gormlog

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"

	"github.com/gtl-gh/go-fast-dev/core/logger"
)

type gormLogger struct {
	gormlogger.Config
}

// New 创建适配 core/logger 的 GORM 日志器。
func New(config gormlogger.Config) gormlogger.Interface {
	return &gormLogger{Config: config}
}

// LogMode 返回调整日志级别后的新日志器副本。
func (l *gormLogger) LogMode(level gormlogger.LogLevel) gormlogger.Interface {
	cp := *l
	cp.LogLevel = level
	return &cp
}

// Info 输出 Info 级别日志。
func (l *gormLogger) Info(_ context.Context, msg string, data ...any) {
	if l.LogLevel >= gormlogger.Info {
		logger.Infof(msg, data...)
	}
}

// Warn 输出 Warn 级别日志。
func (l *gormLogger) Warn(_ context.Context, msg string, data ...any) {
	if l.LogLevel >= gormlogger.Warn {
		logger.Warnf(msg, data...)
	}
}

// Error 输出 Error 级别日志。
func (l *gormLogger) Error(_ context.Context, msg string, data ...any) {
	if l.LogLevel >= gormlogger.Error {
		logger.Errorf(msg, data...)
	}
}

// Trace 输出 SQL 执行轨迹、慢 SQL 与错误 SQL。
func (l *gormLogger) Trace(_ context.Context, begin time.Time, fc func() (string, int64), err error) {
	if l.LogLevel <= gormlogger.Silent {
		return
	}
	elapsed := time.Since(begin)
	switch {
	case err != nil && l.LogLevel >= gormlogger.Error && (!errors.Is(err, gorm.ErrRecordNotFound) || !l.IgnoreRecordNotFoundError):
		sqlStr, rows := fc()
		logger.Errorf("sql error=%v elapsed=%.3fms rows=%d sql=%s", err, float64(elapsed.Nanoseconds())/1e6, rows, sqlStr)
	case elapsed > l.SlowThreshold && l.SlowThreshold != 0 && l.LogLevel >= gormlogger.Warn:
		sqlStr, rows := fc()
		logger.Warnf("slow sql>=%v elapsed=%.3fms rows=%d sql=%s", l.SlowThreshold, float64(elapsed.Nanoseconds())/1e6, rows, sqlStr)
	case l.LogLevel >= gormlogger.Info:
		sqlStr, rows := fc()
		logger.Infof("sql elapsed=%.3fms rows=%d sql=%s", float64(elapsed.Nanoseconds())/1e6, rows, sqlStr)
	}
	_ = fmt.Sprint()
}
