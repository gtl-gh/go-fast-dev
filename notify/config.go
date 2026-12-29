package notify

import (
	"errors"
	"net/mail"
	"strings"
	"time"
)

// MailConfig 定义纯标准库 SMTP 邮件发送器配置。
type MailConfig struct {
	Host      string        `yaml:"host" json:"host"`
	Port      int           `yaml:"port" json:"port"`
	Username  string        `yaml:"username" json:"username"`
	Password  string        `yaml:"password" json:"password"`
	From      string        `yaml:"from" json:"from"`
	UseTLS    bool          `yaml:"use_tls" json:"use_tls"`
	Timeout   time.Duration `yaml:"timeout" json:"timeout"`
	QueueSize int           `yaml:"queue_size" json:"queue_size"`
}

// SetDefaults 填充安全默认值（默认 10s 超时与 256 容量有界异步队列）。
func (c *MailConfig) SetDefaults() {
	if c.Port <= 0 {
		if c.UseTLS {
			c.Port = 465
		} else {
			c.Port = 587
		}
	}
	if c.Timeout <= 0 {
		c.Timeout = 10 * time.Second
	}
	if c.QueueSize <= 0 {
		c.QueueSize = 256
	}
}

// Validate 校验 SMTP 地址、发件人格式与 CRLF 安全性。
func (c *MailConfig) Validate() error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("notify: smtp host is required")
	}
	if c.Port < 1 || c.Port > 65535 {
		return errors.New("notify: invalid smtp port")
	}
	if err := validateHeaderAddress(c.From); err != nil {
		return errors.New("notify: invalid from address")
	}
	if c.Timeout <= 0 || c.QueueSize < 1 {
		return errors.New("notify: timeout and queue_size must be positive")
	}
	return nil
}

func hasHeaderInjection(s string) bool {
	return strings.ContainsAny(s, "\r\n\x00")
}

func validateHeaderAddress(raw string) error {
	if raw == "" || hasHeaderInjection(raw) {
		return errors.New("notify: invalid mail address")
	}
	_, err := mail.ParseAddress(raw)
	return err
}
