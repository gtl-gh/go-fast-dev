// Package logger 提供基于标准库 log/slog 的统一日志接口与 Helper 辅助器，
// 同时提供 SlogHandler 用于将 slog 记录桥接到 Logger 接口。
// 并发安全：slogLogger 与 SlogHandler 并发安全。
package logger
