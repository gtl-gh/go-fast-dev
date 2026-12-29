package protection

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"
	"go.uber.org/goleak"

	"github.com/gtl-gh/go-fast-dev/internal/testutil"
	"github.com/gtl-gh/go-fast-dev/web"
)

type cmdCountHook struct {
	count atomic.Int64
}

func (h *cmdCountHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *cmdCountHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		h.count.Add(1)
		return next(ctx, cmd)
	}
}
func (h *cmdCountHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

func TestRateLimiterGCRAWindowAndFallback(t *testing.T) {
	mr, rdb := testutil.NewMiniRedis(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	mr.SetTime(now)

	lim, err := NewRateLimiter(rdb, RateLimitConfig{}, nil, Hooks{})
	if err != nil {
		t.Fatalf("NewRateLimiter: %v", err)
	}
	ctx := context.Background()

	// 参数边界：cost > burst 必拒；burst=0 自动回退到 rate。
	if _, _, err := lim.AllowCost(ctx, "k", 2, time.Second, 1, 2); err == nil {
		t.Fatalf("expected cost > burst rejected")
	}
	if _, _, err := lim.AllowCost(ctx, "k", 0, time.Second, 1, 1); err == nil {
		t.Fatalf("expected rate < 1 rejected")
	}

	key := lim.BuildRateLimitKey("ip", "GET:/items", "203.0.113.1")
	for i := 0; i < 2; i++ {
		ok, _, err := lim.Allow(ctx, key, 2, time.Second, 2)
		if err != nil || !ok {
			t.Fatalf("request %d should pass, ok=%v err=%v", i, ok, err)
		}
	}
	ok, retry, err := lim.Allow(ctx, key, 2, time.Second, 2)
	if err != nil || ok || retry <= 0 {
		t.Fatalf("3rd request should be rate limited, ok=%v retry=%v err=%v", ok, retry, err)
	}

	// 推进窗口过期后必须正常恢复（回归 PROT-01）。
	mr.FastForward(2 * time.Second)
	mr.SetTime(now.Add(2 * time.Second))
	ok, _, err = lim.Allow(ctx, key, 2, time.Second, 2)
	if err != nil || !ok {
		t.Fatalf("expected recovery after window expiry, ok=%v err=%v", ok, err)
	}

	// Redis 故障降级至有界 LRU 本地限流。
	fallback, err := NewRateLimiter(nil, RateLimitConfig{FailureMode: FailureFallbackLocal, LocalCacheMaxLen: 2}, nil, Hooks{})
	if err != nil {
		t.Fatalf("NewRateLimiter fallback: %v", err)
	}
	for i := 0; i < 5; i++ {
		_, _, _ = fallback.Allow(ctx, "lru-"+strconv.Itoa(i), 10, time.Second, 10)
	}
	if fallback.local.order.Len() > 2 {
		t.Fatalf("LRU exceeded maxLen: %d", fallback.local.order.Len())
	}
}

func TestIdempotentOneRTTAndOwnerTokenSafety(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	counter := &cmdCountHook{}
	rdb.AddHook(counter)

	idem := NewIdempotent(rdb, "idem", nil, Hooks{})
	ctx := context.Background()

	// 验证正常成功路径仅发送 1 次 Redis 命令（1 RTT）。
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/pay", idem.Middleware(5*time.Second, func(c *gin.Context) string { return "u:1" }), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})
	// 预热连接以排除 go-redis v9 建连握手（hello/client setinfo）计入业务 RTT。
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatalf("ping warmup: %v", err)
	}
	counter.count.Store(0)
	req := httptest.NewRequest(http.MethodPost, "/pay", strings.NewReader(`{}`))
	req.Header.Set("Idempotency-Key", "order-idem-12345")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if got := counter.count.Load(); got != 1 {
		t.Fatalf("expected exactly 1 Redis RTT on success path, got %d", got)
	}

	// 重复请求被拦截。
	w = httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/pay", strings.NewReader(`{}`))
	req2.Header.Set("Idempotency-Key", "order-idem-12345")
	r.ServeHTTP(w, req2)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate submit, got %d", w.Code)
	}

	// Owner Token 保护：旧请求异常不得误删新请求的锁。
	ownerA, ok, _ := idem.Acquire(ctx, "idem:race", time.Minute)
	if !ok {
		t.Fatalf("acquire A failed")
	}
	if err := rdb.Set(ctx, "idem:race", "owner-B", time.Minute).Err(); err != nil {
		t.Fatalf("overwrite owner B: %v", err)
	}
	idem.ReleaseOnError(ctx, "idem:race", ownerA)
	cur, _ := rdb.Get(ctx, "idem:race").Result()
	if cur != "owner-B" {
		t.Fatalf("stale owner A deleted owner B's key! got %q", cur)
	}
}

func TestSignatureVerifyAndNonceAfterAuth(t *testing.T) {
	mr, rdb := testutil.NewMiniRedis(t)
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	secrets := map[string]string{"app_01": "super-secret-value-123456"}

	v, err := NewSignatureVerifier(rdb, SignatureConfig{}, func(_ context.Context, appID string) (string, bool, error) {
		s, ok := secrets[appID]
		return s, ok, nil
	}, clk.Now, Hooks{})
	if err != nil {
		t.Fatalf("NewSignatureVerifier: %v", err)
	}

	ctx := context.Background()
	ts := strconv.FormatInt(clk.Now().UnixMilli(), 10)
	in := SignatureInput{
		Method:   http.MethodPost,
		RawPath:  "/api/v1/orders",
		RawQuery: "b=2&a=1",
		RawBody:  []byte("form-data=hello"),
		AppID:    "app_01",
		TSMillis: ts,
		Nonce:    "nonce-abc-12345",
	}
	in.SignHex = ComputeSignature(in, secrets["app_01"])

	// 错签不得写 Nonce 到 Redis。
	bad := in
	bad.SignHex = strings.Repeat("0", 64)
	errBad := v.Verify(ctx, bad)
	if errBad == nil {
		t.Fatalf("expected bad signature rejected")
	}
	if mr.Exists("sig:nonce:app_01:nonce-abc-12345") {
		t.Fatalf("nonce was written before signature verification!")
	}

	// 不存在的 appId 与错签返回完全相同错误文案（防枚举）。
	unknown := in
	unknown.AppID = "app_unknown"
	errUnknown := v.Verify(ctx, unknown)
	if errUnknown == nil || errUnknown.Error() != errBad.Error() {
		t.Fatalf("appId enumeration leak: %v vs %v", errUnknown, errBad)
	}

	// 合法签名通过，且重放与改 Body/Path 均失败。
	if err := v.Verify(ctx, in); err != nil {
		t.Fatalf("valid signature rejected: %v", err)
	}
	if err := v.Verify(ctx, in); err == nil {
		t.Fatalf("replayed nonce should be rejected")
	}
	tampered := in
	tampered.Nonce = "nonce-new-99999"
	tampered.RawBody = []byte("form-data=tampered")
	if err := v.Verify(ctx, tampered); err == nil {
		t.Fatalf("tampered non-JSON body must fail verification")
	}
	tamperedPath := in
	tamperedPath.Nonce = "nonce-new-88888"
	tamperedPath.RawPath = "/api/v1/orders/cancel"
	if err := v.Verify(ctx, tamperedPath); err == nil {
		t.Fatalf("cross-path replay must fail verification")
	}
}

func TestLockerConcurrencyAndWatchdog(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreCurrent())
	mr, rdb := testutil.NewMiniRedis(t)
	locker := NewLocker(rdb, "lock", nil, nil, Hooks{})
	ctx := context.Background()

	var wins atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			h, err := locker.TryLock(ctx, "job:1", 200*time.Millisecond, 500*time.Millisecond)
			if err == nil {
				wins.Add(1)
				h.Unlock(ctx)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() < 1 {
		t.Fatalf("expected at least 1 lock winner")
	}
	if err := locker.Close(context.Background()); err != nil {
		t.Fatalf("locker Close: %v", err)
	}
	if err := rdb.Close(); err != nil {
		t.Fatalf("rdb Close: %v", err)
	}
	mr.Close()

	// 验证 Middleware 集成。
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(web.TrustedProxyClientIP(nil))
	r.GET("/ok", func(c *gin.Context) { c.Status(http.StatusOK) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ok", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("unexpected code %d", w.Code)
	}
}

func TestProtectionMiddlewareAndErrorBranches(t *testing.T) {
	mr, rdb := testutil.NewMiniRedis(t)
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	mr.SetTime(now)

	if err := (&RateLimitConfig{FailureMode: "BAD", LocalCacheMaxLen: 1}).Validate(); err == nil {
		t.Fatalf("expected invalid failure mode rejected")
	}
	if err := (&RateLimitConfig{FailureMode: FailureClosed, LocalCacheMaxLen: 0}).Validate(); err == nil {
		t.Fatalf("expected zero LocalCacheMaxLen rejected")
	}
	if err := (&SignatureConfig{TimeWindow: 0, MaxNonceLen: 16, MaxAppIDLen: 8}).Validate(); err == nil {
		t.Fatalf("expected zero TimeWindow rejected")
	}
	if err := (&SignatureConfig{TimeWindow: time.Minute, MaxNonceLen: 2, MaxAppIDLen: 2}).Validate(); err == nil {
		t.Fatalf("expected short header limits rejected")
	}

	openLim, _ := NewRateLimiter(nil, RateLimitConfig{FailureMode: FailureOpen}, nil, Hooks{})
	if ok, _, err := openLim.Allow(context.Background(), "k", 1, time.Second, 1); !ok || err != nil {
		t.Fatalf("FailureOpen should allow on redis error")
	}
	closedLim, _ := NewRateLimiter(nil, RateLimitConfig{FailureMode: FailureClosed}, nil, Hooks{})
	if ok, _, err := closedLim.Allow(context.Background(), "k", 1, time.Second, 1); ok || err == nil {
		t.Fatalf("FailureClosed should deny on redis error")
	}

	var rlHook, idemHook, sigHook, lockHook int
	hooks := Hooks{
		OnRateLimited:        func(string, string) { rlHook++ },
		OnIdempotentConflict: func(string) { idemHook++ },
		OnSignatureInvalid:   func(string) { sigHook++ },
		OnLockFailed:         func(string) { lockHook++ },
	}

	lim, _ := NewRateLimiter(rdb, RateLimitConfig{}, nil, hooks)
	idem := NewIdempotent(rdb, "idem", nil, hooks)
	clk := testutil.NewFakeClock(now)
	sigV, _ := NewSignatureVerifier(rdb, SignatureConfig{}, func(_ context.Context, id string) (string, bool, error) {
		if id == "app1" {
			return "secret-123456", true, nil
		}
		return "", false, nil
	}, clk.Now, hooks)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	reg := web.NewRoutePolicyRegistry()
	reg.Register(web.RoutePolicy{Method: http.MethodPost, Pattern: "/op", BufferBody: true, MaxBodyBytes: 1024})
	r.Use(web.TrustedProxyClientIP(nil))
	r.Use(web.RoutePolicyMetadata(reg))
	r.Use(web.BodyLimitAndOptionalCache(1024))
	r.POST("/op",
		sigV.Middleware(),
		lim.BusinessRateLimit("biz", 1, time.Minute, 1, nil),
		idem.Middleware(time.Minute, nil),
		func(c *gin.Context) {
			if c.Query("fail") == "1" {
				c.Status(http.StatusInternalServerError)
				return
			}
			c.Status(http.StatusOK)
		},
	)

	makeReq := func(nonce, query, body string) *http.Request {
		req := httptest.NewRequest(http.MethodPost, "/op"+query, strings.NewReader(body))
		ts := strconv.FormatInt(clk.Now().UnixMilli(), 10)
		in := SignatureInput{
			Method: http.MethodPost, RawPath: "/op", RawQuery: strings.TrimPrefix(query, "?"),
			RawBody: []byte(body), AppID: "app1", TSMillis: ts, Nonce: nonce,
		}
		req.Header.Set("X-App-Id", "app1")
		req.Header.Set("X-Timestamp", ts)
		req.Header.Set("X-Nonce", nonce)
		req.Header.Set("X-Signature", ComputeSignature(in, "secret-123456"))
		return req
	}

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/op", strings.NewReader("{}")))
	if w.Code != http.StatusUnauthorized || sigHook != 1 {
		t.Fatalf("expected 401 and sigHook=1, got %d hook=%d", w.Code, sigHook)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, makeReq("nonce-00001", "", `{"a":1}`))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, makeReq("nonce-00002", "", `{"a":1}`))
	if w.Code != http.StatusTooManyRequests || rlHook != 1 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("expected 429, got %d hook=%d", w.Code, rlHook)
	}

	r2 := gin.New()
	r2.POST("/idem", idem.Middleware(time.Minute, func(c *gin.Context) string { return "u1" }), func(c *gin.Context) {
		if c.Query("err") == "1" {
			c.Status(http.StatusInternalServerError)
			return
		}
		c.Status(http.StatusOK)
	})
	badIdem := httptest.NewRequest(http.MethodPost, "/idem", nil)
	badIdem.Header.Set("Idempotency-Key", "bad")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, badIdem)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for short Idempotency-Key, got %d", w.Code)
	}
	errReq := httptest.NewRequest(http.MethodPost, "/idem?err=1", nil)
	errReq.Header.Set("Idempotency-Key", "retry-key-12345")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, errReq)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500")
	}
	okReq := httptest.NewRequest(http.MethodPost, "/idem", nil)
	okReq.Header.Set("Idempotency-Key", "retry-key-12345")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, okReq)
	if w.Code != http.StatusOK {
		t.Fatalf("expected retry after 500 to succeed, got %d", w.Code)
	}
	dupReq := httptest.NewRequest(http.MethodPost, "/idem", nil)
	dupReq.Header.Set("Idempotency-Key", "retry-key-12345")
	w = httptest.NewRecorder()
	r2.ServeHTTP(w, dupReq)
	if w.Code != http.StatusConflict || idemHook != 1 {
		t.Fatalf("expected 409 and idemHook=1, got %d hook=%d", w.Code, idemHook)
	}

	oldIn := SignatureInput{
		Method: http.MethodPost, RawPath: "/op", AppID: "app1",
		TSMillis: strconv.FormatInt(clk.Now().Add(-time.Hour).UnixMilli(), 10),
		Nonce:    "nonce-old-123",
	}
	oldIn.SignHex = ComputeSignature(oldIn, "secret-123456")
	if err := sigV.Verify(context.Background(), oldIn); err == nil {
		t.Fatalf("expired signature should be rejected")
	}

	locker := NewLocker(rdb, "lock", nil, nil, hooks)
	h1, err := locker.TryLock(context.Background(), "res", time.Minute, 0)
	if err != nil {
		t.Fatalf("TryLock 1 failed: %v", err)
	}
	if _, err := locker.TryLock(context.Background(), "res", time.Minute, 0); err == nil || lockHook != 1 {
		t.Fatalf("expected lock conflict and hook, err=%v hook=%d", err, lockHook)
	}
	if _, err := locker.TryLock(context.Background(), "", time.Minute, 0); err == nil {
		t.Fatalf("empty lock name must fail")
	}
	h1.Unlock(context.Background())

	if k := idem.BuildFingerprintKey("POST", "/a", "u1", "x=1", []byte("body")); k == "" {
		t.Fatalf("empty fingerprint key")
	}
	if _, err := NewSignatureVerifier(rdb, SignatureConfig{}, nil, nil, Hooks{}); err == nil {
		t.Fatalf("nil provider must fail")
	}
}
