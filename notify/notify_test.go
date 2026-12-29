package notify

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"go.uber.org/goleak"
)

func startMockSMTP(t *testing.T) (host string, port int, received chan string, closeFn func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock smtp: %v", err)
	}
	received = make(chan string, 4)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				r := bufio.NewReader(c)
				_, _ = c.Write([]byte("220 mock-smtp ESMTP ready\r\n"))
				var dataMode bool
				var buf strings.Builder
				for {
					line, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if dataMode {
						if line == ".\r\n" {
							received <- buf.String()
							dataMode = false
							buf.Reset()
							_, _ = c.Write([]byte("250 OK\r\n"))
							continue
						}
						buf.WriteString(line)
						continue
					}
					upper := strings.ToUpper(line)
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						_, _ = c.Write([]byte("250-mock-smtp\r\n250 OK\r\n"))
					case strings.HasPrefix(upper, "MAIL FROM"), strings.HasPrefix(upper, "RCPT TO"):
						_, _ = c.Write([]byte("250 OK\r\n"))
					case strings.HasPrefix(upper, "DATA"):
						dataMode = true
						_, _ = c.Write([]byte("354 End data with <CR><LF>.<CR><LF>\r\n"))
					case strings.HasPrefix(upper, "QUIT"):
						_, _ = c.Write([]byte("221 Bye\r\n"))
						return
					default:
						_, _ = c.Write([]byte("250 OK\r\n"))
					}
				}
			}(conn)
		}
	}()

	h, pStr, _ := net.SplitHostPort(ln.Addr().String())
	p, _ := strconv.Atoi(pStr)
	return h, p, received, func() {
		_ = ln.Close()
		wg.Wait()
	}
}

func TestMailSenderMockSMTPCRLFAndClose(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	host, port, received, closeSMTP := startMockSMTP(t)
	defer closeSMTP()

	sender, err := NewMailSender(MailConfig{
		Host: host, Port: port, From: "noreply@example.com", Timeout: 3 * time.Second, QueueSize: 4,
	}, nil)
	if err != nil {
		t.Fatalf("NewMailSender: %v", err)
	}
	defer func() { _ = sender.Close(context.Background()) }()

	// CRLF 注入必须拦截。
	badMsg, _ := NewMail().To("user@example.com").Subject("hi\r\nBcc: evil@example.com").Text("x").Build()
	if err := sender.SendSync(context.Background(), badMsg); err == nil {
		t.Fatalf("expected CRLF injection rejected")
	}

	// 流畅 MailBuilder 发送 HTML 模板（自动转义）、附件与 CID 内嵌图。
	msg, err := NewMail().
		To("alice@example.com").
		Cc("bob@example.com").
		Bcc("audit@example.com").
		Subject("Welcome").
		HTMLTemplate(`<p>Hi {{.Name}}</p>`, map[string]string{"Name": "<script>x</script>"}).
		Attach("note.txt", "text/plain", []byte("hello")).
		InlineCID("logo1", "logo.png", "image/png", []byte{1, 2, 3}).
		Build()
	if err != nil {
		t.Fatalf("Build mail: %v", err)
	}
	if err := sender.Enqueue(msg); err != nil {
		t.Fatalf("Enqueue mail: %v", err)
	}

	select {
	case raw := <-received:
		if strings.Contains(raw, "<script>") || !strings.Contains(raw, "&lt;script&gt;") {
			t.Fatalf("html/template did not escape script tag: %s", raw)
		}
		if !strings.Contains(raw, "Content-Id: <logo1>") || !strings.Contains(raw, `filename="note.txt"`) {
			t.Fatalf("missing attachment or CID inline image: %s", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for mock SMTP message")
	}

	if err := sender.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

func TestSmsSenderAndConfigValidation(t *testing.T) {
	var buf bytes.Buffer
	sms := NewLoggingSmsSender(slog.New(slog.NewTextHandler(&buf, nil)))
	if err := sms.Send(context.Background(), SmsMessage{
		Phone: "13800138000", TemplateID: "TPL_LOGIN", Params: map[string]string{"code": "987654"},
	}); err != nil {
		t.Fatalf("sms Send: %v", err)
	}
	if strings.Contains(buf.String(), "13800138000") || strings.Contains(buf.String(), "987654") {
		t.Fatalf("sms logger leaked phone or OTP code: %s", buf.String())
	}
	if err := sms.Send(context.Background(), SmsMessage{}); err == nil {
		t.Fatalf("empty sms recipient or template must fail")
	}
	if safe := SafeSmsError(errors.New("aliyun internal secret error")); strings.Contains(safe.Error(), "aliyun") {
		t.Fatalf("SafeSmsError leaked vendor error: %v", safe)
	}
	if SafeSmsError(nil) != nil {
		t.Fatalf("SafeSmsError(nil) must return nil")
	}

	// MailConfig 边界校验。
	if err := (&MailConfig{Host: "", Port: 587, From: "a@b.com", Timeout: time.Second, QueueSize: 1}).Validate(); err == nil {
		t.Fatalf("empty host must fail")
	}
	if err := (&MailConfig{Host: "smtp.local", Port: 70000, From: "a@b.com", Timeout: time.Second, QueueSize: 1}).Validate(); err == nil {
		t.Fatalf("out-of-range port must fail")
	}
	if err := (&MailConfig{Host: "smtp.local", Port: 587, From: "bad\r\naddr@b.com", Timeout: time.Second, QueueSize: 1}).Validate(); err == nil {
		t.Fatalf("CRLF in from address must fail")
	}
	if err := (&MailConfig{Host: "smtp.local", Port: 587, From: "a@b.com", Timeout: 0, QueueSize: 1}).Validate(); err == nil {
		t.Fatalf("zero timeout must fail")
	}
}

func TestMailBuilderOverrideQueueFullAndErrors(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())

	host, port, received, closeSMTP := startMockSMTP(t)
	defer closeSMTP()

	// 非法 HTML 模板语法报错。
	if _, err := NewMail().To("a@b.com").Subject("x").HTMLTemplate("{{.Unclosed", nil).Build(); err == nil {
		t.Fatalf("broken template must return error")
	}

	sender, err := NewMailSender(MailConfig{
		Host: host, Port: port, From: "global@example.com", Timeout: 3 * time.Second, QueueSize: 1,
	}, nil)
	if err != nil {
		t.Fatalf("NewMailSender: %v", err)
	}

	// 空收件人与附件 CRLF 拦截。
	emptyMsg, _ := NewMail().Subject("hi").Text("body").Build()
	if err := sender.SendSync(context.Background(), emptyMsg); err == nil {
		t.Fatalf("empty recipients must fail")
	}
	crlfAtt, _ := NewMail().To("a@b.com").Subject("hi").Attach("bad\r\n.txt", "text/plain", []byte("x")).Build()
	if err := sender.SendSync(context.Background(), crlfAtt); err == nil {
		t.Fatalf("CRLF attachment filename must fail")
	}
	badRcpt, _ := NewMail().To("not-an-email").Subject("hi").Text("x").Build()
	if err := sender.SendSync(context.Background(), badRcpt); err == nil {
		t.Fatalf("invalid recipient address must fail")
	}

	// 按次覆盖发件账号（不污染全局 From）。
	overrideMsg, err := NewMail().
		To("alice@example.com").
		Subject("Override").
		Text("plain text body").
		WithConfig(MailConfig{Host: host, Port: port, From: "override@example.com"}).
		Build()
	if err != nil {
		t.Fatalf("build override msg: %v", err)
	}
	if err := sender.SendSync(context.Background(), overrideMsg); err != nil {
		t.Fatalf("SendSync override failed: %v", err)
	}
	select {
	case raw := <-received:
		if !strings.Contains(raw, "From: override@example.com") || !strings.Contains(raw, "plain text body") {
			t.Fatalf("override sender did not take effect: %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for override message")
	}

	// 全局配置保持不变。
	normalMsg, _ := NewMail().To("alice@example.com").Subject("Normal").Text("ok").Build()
	if err := sender.SendSync(context.Background(), normalMsg); err != nil {
		t.Fatalf("SendSync normal failed: %v", err)
	}
	select {
	case raw := <-received:
		if !strings.Contains(raw, "From: global@example.com") {
			t.Fatalf("global sender config was mutated: %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for normal message")
	}

	// 关闭后禁止再入队。
	if err := sender.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := sender.Enqueue(normalMsg); err == nil {
		t.Fatalf("Enqueue after close must fail")
	}
}
