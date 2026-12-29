package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"mime/multipart"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Attachment 表示邮件附件或 CID 内嵌图片。
type Attachment struct {
	Filename    string
	ContentType string
	ContentID   string // 非空时作为 CID 内嵌图（multipart/related）
	Data        []byte
}

// MailMessage 描述单封待发送邮件。
type MailMessage struct {
	To          []string
	Cc          []string
	Bcc         []string
	Subject     string
	TextBody    string
	HTMLBody    string
	Attachments []Attachment
	OverrideCfg *MailConfig // 按次覆盖发件账号，绝不污染全局 MailConfig
}

// MailBuilder 提供流畅的链式邮件构建器（避免多参数混淆）。
type MailBuilder struct {
	msg MailMessage
	err error
}

// NewMail 创建邮件构建器。
func NewMail() *MailBuilder {
	return &MailBuilder{}
}

// To 添加主收件人。
func (b *MailBuilder) To(addrs ...string) *MailBuilder {
	b.msg.To = append(b.msg.To, addrs...)
	return b
}

// Cc 添加抄送人。
func (b *MailBuilder) Cc(addrs ...string) *MailBuilder {
	b.msg.Cc = append(b.msg.Cc, addrs...)
	return b
}

// Bcc 添加密送人。
func (b *MailBuilder) Bcc(addrs ...string) *MailBuilder {
	b.msg.Bcc = append(b.msg.Bcc, addrs...)
	return b
}

// Subject 设置邮件主题。
func (b *MailBuilder) Subject(subject string) *MailBuilder {
	b.msg.Subject = subject
	return b
}

// Text 设置纯文本正文。
func (b *MailBuilder) Text(body string) *MailBuilder {
	b.msg.TextBody = body
	return b
}

// HTMLTemplate 使用标准库 html/template 自动转义渲染 HTML 正文。
func (b *MailBuilder) HTMLTemplate(tmpl string, data any) *MailBuilder {
	t, err := template.New("mail").Parse(tmpl)
	if err != nil {
		b.err = err
		return b
	}
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		b.err = err
		return b
	}
	b.msg.HTMLBody = buf.String()
	return b
}

// Attach 添加普通附件。
func (b *MailBuilder) Attach(filename, contentType string, data []byte) *MailBuilder {
	b.msg.Attachments = append(b.msg.Attachments, Attachment{
		Filename:    filename,
		ContentType: contentType,
		Data:        data,
	})
	return b
}

// InlineCID 添加 CID 内嵌图片。
func (b *MailBuilder) InlineCID(cid, filename, contentType string, data []byte) *MailBuilder {
	b.msg.Attachments = append(b.msg.Attachments, Attachment{
		Filename:    filename,
		ContentType: contentType,
		ContentID:   cid,
		Data:        data,
	})
	return b
}

// WithConfig 为本封邮件按次覆盖 SMTP 配置，不影响全局 MailSender。
func (b *MailBuilder) WithConfig(cfg MailConfig) *MailBuilder {
	cfg.SetDefaults()
	cp := cfg
	b.msg.OverrideCfg = &cp
	return b
}

// Build 返回构建完成的 MailMessage 与潜在模板错误。
func (b *MailBuilder) Build() (MailMessage, error) {
	return b.msg, b.err
}

// MailSender 提供纯标准库 SMTP 发送与有界异步队列。
// 并发安全：内部状态由互斥锁与有界 channel 保护；停机时须调用 Close(ctx)。
type MailSender struct {
	cfg    MailConfig
	logger *slog.Logger
	queue  chan MailMessage
	done   chan struct{}
	mu     sync.RWMutex
	closed bool
	once   sync.Once
}

// NewMailSender 创建并校验邮件发送器（启动单个后台发送协程）。
func NewMailSender(cfg MailConfig, logger *slog.Logger) (*MailSender, error) {
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	s := &MailSender{
		cfg:    cfg,
		logger: logger,
		queue:  make(chan MailMessage, cfg.QueueSize),
		done:   make(chan struct{}),
	}
	go s.worker()
	return s, nil
}

func (s *MailSender) worker() {
	defer close(s.done)
	for msg := range s.queue {
		ctx, cancel := context.WithTimeout(context.Background(), s.cfg.Timeout)
		if err := s.SendSync(ctx, msg); err != nil {
			s.logger.Warn("async mail send failed", "subject", msg.Subject, "err", err)
		}
		cancel()
	}
}

// Enqueue 异步投递邮件到有界队列（队列满或已关闭时返回 error，绝不阻塞 HTTP 请求）。
func (s *MailSender) Enqueue(msg MailMessage) error {
	if _, _, err := s.validateAndBuild(msg); err != nil {
		return err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return errors.New("notify: mail sender is closed")
	}
	select {
	case s.queue <- msg:
		return nil
	default:
		return errors.New("notify: mail queue is full")
	}
}

// Close 停止接收新邮件并等待队列排空或 ctx 超时退出。
func (s *MailSender) Close(ctx context.Context) error {
	s.once.Do(func() {
		s.mu.Lock()
		s.closed = true
		close(s.queue)
		s.mu.Unlock()
	})
	select {
	case <-s.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// SendSync 在给定超时 context 内同步完成 SMTP 投递。
func (s *MailSender) SendSync(ctx context.Context, msg MailMessage) error {
	cfg, rcpts, err := s.validateAndBuild(msg)
	if err != nil {
		return err
	}
	raw, err := buildMIMEMessage(cfg.From, msg)
	if err != nil {
		return err
	}

	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	dialer := &net.Dialer{Timeout: cfg.Timeout}
	var conn net.Conn
	if cfg.UseTLS {
		tlsDialer := &tls.Dialer{
			NetDialer: dialer,
			Config:    &tls.Config{ServerName: cfg.Host, MinVersion: tls.VersionTLS12},
		}
		conn, err = tlsDialer.DialContext(ctx, "tcp", addr)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(cfg.Timeout))
	}

	client, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = client.Close() }()

	if cfg.Username != "" && cfg.Password != "" {
		auth := smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)
		if err := client.Auth(auth); err != nil {
			return err
		}
	}
	if err := client.Mail(cfg.From); err != nil {
		return err
	}
	for _, rcpt := range rcpts {
		if err := client.Rcpt(rcpt); err != nil {
			return err
		}
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func (s *MailSender) validateAndBuild(msg MailMessage) (MailConfig, []string, error) {
	cfg := s.cfg
	if msg.OverrideCfg != nil {
		cfg = *msg.OverrideCfg
		cfg.SetDefaults()
		if err := cfg.Validate(); err != nil {
			return cfg, nil, err
		}
	}
	if hasHeaderInjection(msg.Subject) {
		return cfg, nil, errors.New("notify: CRLF injection detected in subject")
	}
	if len(msg.To) == 0 {
		return cfg, nil, errors.New("notify: at least one recipient is required")
	}
	var rcpts []string
	for _, group := range [][]string{msg.To, msg.Cc, msg.Bcc} {
		for _, addr := range group {
			if err := validateHeaderAddress(addr); err != nil {
				return cfg, nil, fmt.Errorf("notify: invalid recipient %q: %w", addr, err)
			}
			rcpts = append(rcpts, addr)
		}
	}
	for _, att := range msg.Attachments {
		if hasHeaderInjection(att.Filename) || hasHeaderInjection(att.ContentType) || hasHeaderInjection(att.ContentID) {
			return cfg, nil, errors.New("notify: CRLF injection detected in attachment header")
		}
	}
	return cfg, rcpts, nil
}

func buildMIMEMessage(from string, msg MailMessage) ([]byte, error) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	fmt.Fprintf(&buf, "From: %s\r\n", from)
	fmt.Fprintf(&buf, "To: %s\r\n", strings.Join(msg.To, ", "))
	if len(msg.Cc) > 0 {
		fmt.Fprintf(&buf, "Cc: %s\r\n", strings.Join(msg.Cc, ", "))
	}
	fmt.Fprintf(&buf, "Subject: %s\r\n", msg.Subject)
	buf.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&buf, "Content-Type: multipart/mixed; boundary=%q\r\n\r\n", mw.Boundary())

	if msg.TextBody != "" {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Type", "text/plain; charset=UTF-8")
		part, err := mw.CreatePart(hdr)
		if err != nil {
			return nil, err
		}
		_, _ = part.Write([]byte(msg.TextBody))
	}
	if msg.HTMLBody != "" {
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Type", "text/html; charset=UTF-8")
		part, err := mw.CreatePart(hdr)
		if err != nil {
			return nil, err
		}
		_, _ = part.Write([]byte(msg.HTMLBody))
	}
	for _, att := range msg.Attachments {
		ct := att.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		hdr := make(textproto.MIMEHeader)
		hdr.Set("Content-Type", ct)
		hdr.Set("Content-Transfer-Encoding", "base64")
		if att.ContentID != "" {
			hdr.Set("Content-ID", "<"+att.ContentID+">")
			hdr.Set("Content-Disposition", fmt.Sprintf(`inline; filename=%q`, att.Filename))
		} else {
			hdr.Set("Content-Disposition", fmt.Sprintf(`attachment; filename=%q`, att.Filename))
		}
		part, err := mw.CreatePart(hdr)
		if err != nil {
			return nil, err
		}
		_, _ = part.Write([]byte(base64.StdEncoding.EncodeToString(att.Data)))
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
