package notify

import (
	"context"
	"log/slog"

	"github.com/gtl-gh/go-fast-dev/desensitize"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// SmsMessage 描述单条待发送短信。
type SmsMessage struct {
	Phone      string
	TemplateID string
	Params     map[string]string
}

// SmsSender 定义轻量化的短信发送 SPI（外部厂商 SDK 由业务侧按需实现）。
type SmsSender interface {
	Send(ctx context.Context, msg SmsMessage) error
}

// LoggingSmsSender 是默认开发态短信发送实现（仅打印脱敏手机号与模板 ID，严禁打印验证码明文）。
// 并发安全：内部无可变状态。
type LoggingSmsSender struct {
	logger *slog.Logger
}

// NewLoggingSmsSender 创建默认脱敏日志短信发送器。
func NewLoggingSmsSender(logger *slog.Logger) *LoggingSmsSender {
	if logger == nil {
		logger = slog.Default()
	}
	return &LoggingSmsSender{logger: logger}
}

// Send 记录脱敏后的短信发送事件。
func (l *LoggingSmsSender) Send(ctx context.Context, msg SmsMessage) error {
	if msg.Phone == "" || msg.TemplateID == "" {
		return errx.ErrBadRequest.WithMessage("短信接收号码或模板不能为空")
	}
	l.logger.InfoContext(ctx, "sms sent (mock)",
		"phone", desensitize.MaskMobile(msg.Phone),
		"template_id", msg.TemplateID,
	)
	return nil
}

// SafeSmsError 将底层厂商 SMS 错误统一脱敏为安全的对外 AppError。
func SafeSmsError(cause error) error {
	if cause == nil {
		return nil
	}
	return errx.ErrInternal.WithMessage("短信发送失败，请稍后再试").WithCause(cause)
}
