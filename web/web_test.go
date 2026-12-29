package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/goleak"
)

func TestResolveClientIPAndInternalIP(t *testing.T) {
	prefixes, err := ParseTrustedPrefixes([]string{"10.0.0.0/8", "127.0.0.1", "fc00::/7"})
	if err != nil {
		t.Fatalf("ParseTrustedPrefixes: %v", err)
	}

	// 不可信直连：忽略伪造 XFF。
	got := ResolveClientIP("203.0.113.9:1234", "1.2.3.4", "5.6.7.8", prefixes)
	if got != "203.0.113.9" {
		t.Fatalf("untrusted proxy should ignore XFF, got %q", got)
	}
	// 可信代理：从右向左跳过可信段并忽略 "unknown"。
	got = ResolveClientIP("10.1.2.3:8080", "9.9.9.9, 198.51.100.7, unknown, 10.2.2.2", "", prefixes)
	if got != "198.51.100.7" {
		t.Fatalf("expected right-to-left real client IP, got %q", got)
	}
	// XFF 全为可信或非法时回退 X-Real-IP。
	got = ResolveClientIP("10.1.2.3:8080", "unknown, 10.0.0.2", "198.51.100.8", prefixes)
	if got != "198.51.100.8" {
		t.Fatalf("expected X-Real-IP fallback, got %q", got)
	}
	// 非法代理配置必报错。
	if _, err := ParseTrustedPrefixes([]string{"not-an-ip"}); err == nil {
		t.Fatalf("expected invalid proxy error")
	}
	// IPv6 ULA 判定。
	if !IsInternalIP(netip.MustParseAddr("fd12:3456:789a::1")) {
		t.Fatalf("expected IPv6 ULA classified as internal")
	}
	if IsInternalIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatalf("expected public IP not internal")
	}
}

func TestBodyLimitRoutePolicyAndPageSizeGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)

	reg := NewRoutePolicyRegistry()
	reg.Register(RoutePolicy{
		Method:       http.MethodGet,
		Pattern:      "/items/:id",
		Level:        LevelRead,
		Anonymous:    true,
		MaxPageSize:  20,
		MaxBodyBytes: 64,
	})
	reg.Register(RoutePolicy{
		Method:       http.MethodPost,
		Pattern:      "/items/search",
		Level:        LevelRead,
		BufferBody:   true,
		MaxBodyBytes: 256,
		MaxPageSize:  20,
	})
	reg.Register(RoutePolicy{
		Method:         http.MethodPost,
		Pattern:        "/items/clamp",
		Level:          LevelRead,
		BufferBody:     true,
		MaxPageSize:    10,
		PageSizePolicy: PageSizeClamp,
	})
	reg.Register(RoutePolicy{
		Method:       http.MethodPost,
		Pattern:      "/plain",
		Level:        LevelStandard,
		MaxBodyBytes: 32,
	})

	r := gin.New()
	r.Use(RoutePolicyMetadata(reg))
	r.Use(BodyLimitAndOptionalCache(1024))
	r.Use(ReadPageSizeGuard(50, PageSizeReject))

	r.GET("/items/:id", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.DELETE("/items/:id", func(c *gin.Context) {
		p, ok := GetRoutePolicy(c)
		if ok && p.Anonymous {
			t.Errorf("DELETE /items/:id inherited GET anonymous policy!")
		}
		c.Status(http.StatusUnauthorized)
	})
	r.POST("/items/search", func(c *gin.Context) { c.Status(http.StatusOK) })
	r.POST("/items/clamp", func(c *gin.Context) {
		b, _ := io.ReadAll(c.Request.Body)
		c.Data(http.StatusOK, "application/json", b)
	})
	r.POST("/plain", func(c *gin.Context) {
		if _, cached := CachedBody(c); cached {
			t.Errorf("normal route must not buffer body")
		}
		_, err := io.ReadAll(c.Request.Body)
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				c.Status(http.StatusRequestEntityTooLarge)
				return
			}
		}
		c.Status(http.StatusOK)
	})

	// Method 隔离：DELETE 不应命中 GET 策略。
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/items/1", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on DELETE, got %d", w.Code)
	}

	// Query pageSize 多值与边界拦截（<=0、溢出 4294967297、超限）。
	for _, q := range []string{"pageSize=0", "pageSize=-1", "pageSize=4294967297", "pageSize=10&pageSize=99"} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items/1?"+q, nil))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", q, w.Code)
		}
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/items/1?pageSize=20", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for pageSize=20, got %d", w.Code)
	}

	// READ JSON Body 嵌套超限与溢出拦截。
	for _, payload := range []string{`{"nested":{"page_size":999}}`, `{"limit":4294967297}`, `{"size":0}`} {
		req := httptest.NewRequest(http.MethodPost, "/items/search", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
		w = httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for body %s, got %d", payload, w.Code)
		}
	}

	// CLAMP 策略将 50 钳位为 10。
	req := httptest.NewRequest(http.MethodPost, "/items/clamp", strings.NewReader(`{"pageSize":50}`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"pageSize":10`) {
		t.Fatalf("expected clamped pageSize 10, got %d %s", w.Code, w.Body.String())
	}

	// 普通路由零缓冲但超限返回 413。
	req = httptest.NewRequest(http.MethodPost, "/plain", strings.NewReader(strings.Repeat("x", 100)))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on oversized body, got %d", w.Code)
	}

	// Chunked 无 Content-Length 超限在 BufferBody 路由直返 413。
	pr, pw := io.Pipe()
	go func() {
		_, _ = pw.Write([]byte(strings.Repeat("a", 400)))
		_ = pw.Close()
	}()
	req = httptest.NewRequest(http.MethodPost, "/items/search", pr)
	req.ContentLength = -1
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 on chunked overflow, got %d", w.Code)
	}

	if IsJSONMediaType("*/*") || !IsJSONMediaType("application/vnd.api+json") {
		t.Fatalf("IsJSONMediaType check failed")
	}
}

type fakeLimiter struct {
	allow bool
	calls int
}

func (f *fakeLimiter) Allow(_ context.Context, _ string, _ int, _ time.Duration, _ int) (bool, time.Duration, error) {
	f.calls++
	return f.allow, 3 * time.Second, nil
}

func TestAccessLogOperLogAndAnonymousRateLimit(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	gin.SetMode(gin.TestMode)

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	var mu sync.Mutex
	var events []OperLogEvent
	disp := NewOperLogDispatcher(16, 200, true, func(_ context.Context, ev OperLogEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}, logger)

	reg := NewRoutePolicyRegistry()
	reg.Register(RoutePolicy{
		Method:     http.MethodPost,
		Pattern:    "/login",
		Level:      LevelLogin,
		Anonymous:  true,
		BufferBody: true,
	})
	lim := &fakeLimiter{allow: true}

	r := gin.New()
	r.Use(TrustedProxyClientIP(nil))
	r.Use(RoutePolicyMetadata(reg))
	r.Use(AccessLog(logger))
	r.Use(BodyLimitAndOptionalCache(1024))
	r.Use(AnonymousIPRateLimit(lim))
	r.POST("/login", disp.OperLog("auth", "login", func(c *gin.Context) OperPrincipal {
		return OperPrincipal{UserID: 7, Username: "alice", ClientID: "pc"}
	}), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"token": "jwt-secret-123", "ok": true})
	})

	req := httptest.NewRequest(http.MethodPost, "/login?phone=13800138000", strings.NewReader(`{"username":"alice","password":"my-password-1"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "bad\r\ninjected")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if err := disp.Close(context.Background()); err != nil {
		t.Fatalf("disp Close: %v", err)
	}
	if w.Code != http.StatusOK || lim.calls != 1 {
		t.Fatalf("unexpected response/limiter: code=%d calls=%d", w.Code, lim.calls)
	}
	if strings.Contains(logBuf.String(), "bad\r\ninjected") {
		t.Fatalf("CRLF not escaped in access log")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 1 {
		t.Fatalf("expected 1 oper log event, got %d", len(events))
	}
	ev := events[0]
	if strings.Contains(ev.Body, "my-password-1") || !strings.Contains(ev.Body, "[REDACTED]") {
		t.Fatalf("oper log body not redacted: %q", ev.Body)
	}
	if strings.Contains(ev.RespBody, "jwt-secret-123") || !strings.Contains(ev.RespBody, "[REDACTED]") {
		t.Fatalf("oper log resp body not redacted: %q", ev.RespBody)
	}
	if !strings.Contains(ev.Query, "138****8000") || ev.UserID != 7 || ev.ClientID != "pc" {
		t.Fatalf("unexpected oper log fields: %+v", ev)
	}

	// 限流拒绝返回 429 与 Retry-After。
	lim.allow = false
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{}`)))
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got code=%d hdr=%q", w.Code, w.Header().Get("Retry-After"))
	}
}

func TestWebConfigNilGuardsAndSanitization(t *testing.T) {
	for _, lv := range []RouteLevel{LevelStatic, LevelRead, LevelStandard, LevelLogin, LevelSendCode} {
		if _, ok := DefaultLevelRule(lv); !ok {
			t.Fatalf("missing default rule for %s", lv)
		}
	}
	if _, ok := DefaultLevelRule("UNKNOWN"); ok {
		t.Fatalf("unknown level should return false")
	}
	if err := (&Config{DefaultMaxBodyBytes: 0, DefaultMaxPageSize: 10}).Validate(); err == nil {
		t.Fatalf("zero max body bytes must fail")
	}
	if err := (&Config{DefaultMaxBodyBytes: 10, DefaultMaxPageSize: 0}).Validate(); err == nil {
		t.Fatalf("zero max page size must fail")
	}
	if ClientIP(nil) != "" {
		t.Fatalf("expected empty IP for nil ctx")
	}
	if _, ok := GetRoutePolicy(nil); ok {
		t.Fatalf("expected false for nil ctx")
	}
	if _, ok := CachedBody(nil); ok {
		t.Fatalf("expected false for nil ctx")
	}

	masked := sanitizeJSONOrFallback([]byte(`{"phone":13800138000,bad`), "application/json", 12)
	if strings.Contains(masked, "13800138000") || !strings.Contains(masked, "...(truncated)") {
		t.Fatalf("malformed JSON leaked phone or missed truncation: %q", masked)
	}
	trunc := sanitizeLogField(strings.Repeat("中", 20), 5)
	if !strings.HasPrefix(trunc, "中中中中中") || !strings.Contains(trunc, "...(truncated)") {
		t.Fatalf("sanitizeLogField rune truncation failed: %q", trunc)
	}

	disp := NewOperLogDispatcher(1, 50, false, func(context.Context, OperLogEvent) {}, nil)
	_ = disp.Close(context.Background())
	if disp.Enqueue(OperLogEvent{Module: "test"}) {
		t.Fatalf("closed dispatcher must reject new events")
	}
}
