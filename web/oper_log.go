package web

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/desensitize"
)

// OperLogEvent 描述单条写/关键管理操作的结构化异步审计事件。
type OperLogEvent struct {
	Module     string    `json:"module"`
	Action     string    `json:"action"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	Query      string    `json:"query"`
	Body       string    `json:"body"`
	RespBody   string    `json:"resp_body,omitempty"`
	Status     int       `json:"status"`
	LatencyMs  int64     `json:"latency_ms"`
	UserID     int64     `json:"user_id"`
	Username   string    `json:"username"`
	ClientID   string    `json:"client_id"`
	OperIP     string    `json:"oper_ip"`
	UserAgent  string    `json:"user_agent"`
	OccurredAt time.Time `json:"occurred_at"`
}

// OperPrincipal 表示操作日志可信身份上下文（严禁从客户端任意 Header 获取）。
type OperPrincipal struct {
	UserID   int64
	Username string
	ClientID string
}

// OperPrincipalExtractor 从 gin.Context 提取经过鉴权验证的操作者身份。
type OperPrincipalExtractor func(c *gin.Context) OperPrincipal

// OperLogSink 消费异步操作日志事件。
type OperLogSink func(ctx context.Context, ev OperLogEvent)

var sensitiveKeys = map[string]struct{}{
	"password": {}, "passwd": {}, "pwd": {}, "oldpassword": {}, "newpassword": {},
	"token": {}, "accesstoken": {}, "refreshtoken": {}, "authorization": {},
	"secret": {}, "clientsecret": {}, "appsecret": {}, "accesskey": {}, "secretkey": {},
	"phone": {}, "mobile": {}, "idcard": {}, "id_card": {}, "email": {}, "cookie": {},
}

// OperLogDispatcher 提供有界异步操作日志通道与优雅停机 Close(ctx)。
// 并发安全：内部通过 channel 与 sync.WaitGroup 协调，调用方须在停机时调用 Close(ctx)。
type OperLogDispatcher struct {
	ch       chan OperLogEvent
	sink     OperLogSink
	logger   *slog.Logger
	maxRunes int
	recResp  bool
	done     chan struct{}
	once     sync.Once
	mu       sync.RWMutex
	closed   bool
}

// NewOperLogDispatcher 创建操作日志异步分发器。
func NewOperLogDispatcher(queueSize, maxBodyRunes int, recordResp bool, sink OperLogSink, logger *slog.Logger) *OperLogDispatcher {
	if queueSize <= 0 {
		queueSize = 1024
	}
	if maxBodyRunes <= 0 {
		maxBodyRunes = 2000
	}
	if logger == nil {
		logger = slog.Default()
	}
	if sink == nil {
		sink = func(context.Context, OperLogEvent) {}
	}
	d := &OperLogDispatcher{
		ch:       make(chan OperLogEvent, queueSize),
		sink:     sink,
		logger:   logger,
		maxRunes: maxBodyRunes,
		recResp:  recordResp,
		done:     make(chan struct{}),
	}
	go d.run()
	return d
}

func (d *OperLogDispatcher) run() {
	defer close(d.done)
	for ev := range d.ch {
		d.sink(context.Background(), ev)
	}
}

// Enqueue 非阻塞投递事件，队列满时丢弃并记告警以免阻塞业务请求。
func (d *OperLogDispatcher) Enqueue(ev OperLogEvent) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return false
	}
	select {
	case d.ch <- ev:
		return true
	default:
		d.logger.Warn("oper log queue full, dropping event", "module", ev.Module, "path", ev.Path)
		return false
	}
}

// Close 停止接收新事件并等待队列排空或 ctx 超时退出。
func (d *OperLogDispatcher) Close(ctx context.Context) error {
	d.once.Do(func() {
		d.mu.Lock()
		d.closed = true
		close(d.ch)
		d.mu.Unlock()
	})
	select {
	case <-d.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// OperLog 返回声明式操作日志中间件（仅挂载于写操作/关键管理路由）。
// Query 与 Body 同时采集；响应体默认关闭（开启时必脱敏）；敏感键递归替换为 [REDACTED]。
func (d *OperLogDispatcher) OperLog(module, action string, extractor OperPrincipalExtractor) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		var respCapture *captureWriter
		if d.recResp {
			respCapture = &captureWriter{ResponseWriter: c.Writer, limit: d.maxRunes * 4}
			c.Writer = respCapture
		}
		c.Next()

		var bodyStr string
		if raw, ok := CachedBody(c); ok && len(raw) > 0 {
			bodyStr = sanitizeJSONOrFallback(raw, c.GetHeader("Content-Type"), d.maxRunes)
		}
		var respStr string
		if respCapture != nil && respCapture.buf.Len() > 0 {
			respStr = sanitizeJSONOrFallback(respCapture.buf.Bytes(), c.Writer.Header().Get("Content-Type"), d.maxRunes)
		}

		var p OperPrincipal
		if extractor != nil {
			p = extractor(c)
		}
		ev := OperLogEvent{
			Module:     module,
			Action:     action,
			Method:     c.Request.Method,
			Path:       sanitizeLogField(c.Request.URL.Path, 512),
			Query:      desensitize.MaskLog(sanitizeLogField(c.Request.URL.RawQuery, d.maxRunes)),
			Body:       bodyStr,
			RespBody:   respStr,
			Status:     c.Writer.Status(),
			LatencyMs:  time.Since(start).Milliseconds(),
			UserID:     p.UserID,
			Username:   p.Username,
			ClientID:   p.ClientID,
			OperIP:     ClientIP(c),
			UserAgent:  sanitizeLogField(c.Request.UserAgent(), 256),
			OccurredAt: start,
		}
		d.Enqueue(ev)
	}
}

type captureWriter struct {
	gin.ResponseWriter
	buf   bytes.Buffer
	limit int
}

func (w *captureWriter) Write(p []byte) (int, error) {
	if w.buf.Len() < w.limit {
		remain := w.limit - w.buf.Len()
		if len(p) <= remain {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:remain])
		}
	}
	return w.ResponseWriter.Write(p)
}

func sanitizeJSONOrFallback(raw []byte, contentType string, maxRunes int) string {
	if IsJSONMediaType(contentType) {
		var node any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&node); err == nil {
			redactJSONNode(node)
			if out, err := json.Marshal(node); err == nil {
				return truncateRunes(string(out), maxRunes)
			}
		}
		// JSON 解析失败绝不原样回退明文，统一走日志脱敏并标记截断。
		return truncateRunes(desensitize.MaskLog(string(raw)), maxRunes)
	}
	return truncateRunes(desensitize.MaskLog(string(raw)), maxRunes)
}

func redactJSONNode(node any) {
	switch v := node.(type) {
	case map[string]any:
		for k, val := range v {
			norm := strings.ToLower(strings.ReplaceAll(k, "-", ""))
			normNoUnder := strings.ReplaceAll(norm, "_", "")
			if _, hit := sensitiveKeys[norm]; hit {
				v[k] = "[REDACTED]"
				continue
			}
			if _, hit := sensitiveKeys[normNoUnder]; hit {
				v[k] = "[REDACTED]"
				continue
			}
			redactJSONNode(val)
		}
	case []any:
		for _, item := range v {
			redactJSONNode(item)
		}
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "...(truncated)"
}
