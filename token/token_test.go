package token

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	goredis "github.com/redis/go-redis/v9"

	"github.com/gtl-gh/go-fast-dev/errx"
	"github.com/gtl-gh/go-fast-dev/internal/testutil"
	"github.com/gtl-gh/go-fast-dev/web"
)

const testHS512Secret = "this-is-a-very-strong-hs512-secret-key-for-testing-only-0123456789abcdef"

type testCmdCounter struct{ n atomic.Int64 }

func (h *testCmdCounter) DialHook(next goredis.DialHook) goredis.DialHook { return next }
func (h *testCmdCounter) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		h.n.Add(1)
		return next(ctx, cmd)
	}
}
func (h *testCmdCounter) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

type staticPolicyProvider struct {
	mu     sync.RWMutex
	policy *ClientPolicy
}

func (s *staticPolicyProvider) GetClientPolicy(_ context.Context, _ string) (*ClientPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.policy, nil
}

func TestConfigValidation(t *testing.T) {
	cfg := Config{Secret: "too-short"}
	cfg.SetDefaults()
	if err := cfg.Validate(); err == nil {
		t.Fatalf("expected short secret rejected")
	}
	prod := Config{Secret: strings.Repeat("default-", 10), Production: true}
	prod.SetDefaults()
	if err := prod.Validate(); err == nil {
		t.Fatalf("expected default secret rejected in prod")
	}
	badCookie := Config{Secret: testHS512Secret, Cookie: CookieConfig{SameSite: http.SameSiteNoneMode, Secure: false}}
	badCookie.SetDefaults()
	if err := badCookie.Validate(); err == nil {
		t.Fatalf("expected SameSite=None without Secure rejected")
	}
}

func TestSameSlotKeysOneRTTAndConcurrentRefresh(t *testing.T) {
	mr, rdb := testutil.NewMiniRedis(t)
	counter := &testCmdCounter{}
	rdb.AddHook(counter)

	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	var reuseCount atomic.Int32
	mgr, err := NewManager(rdb, Config{
		Secret:       testHS512Secret,
		AccessTTL:    30 * time.Minute,
		RefreshTTL:   7 * 24 * time.Hour,
		AutoRefresh:  5 * time.Minute,
		AccessGrace:  20 * time.Second,
		RefreshGrace: 10 * time.Second,
		MaxDevices:   2,
	}, WithClock(clk.Now), WithHooks(Hooks{
		OnReuseDetected: func(int64, string) { reuseCount.Add(1) },
	}))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}

	ctx := context.Background()
	pair, sess, err := mgr.CreateToken(ctx, CreateTokenRequest{
		UserID: 42, Username: "alice", ClientID: "pc-web",
		RoleID: 1, RoleKey: "admin", DeptID: 10, DeptName: "研发部",
		Attributes: map[string]any{"tag": "vip"},
	})
	if err != nil {
		t.Fatalf("CreateToken: %v", err)
	}
	// 所有会话相关 Key 必须带统一 Hash Tag {u:42} 兼容 Redis Cluster。
	for _, k := range mr.Keys() {
		if strings.HasPrefix(k, "auth:") && !strings.HasPrefix(k, "auth:login_fail:") {
			if !strings.Contains(k, "{u:42}") {
				t.Fatalf("key missing cluster hash tag {u:42}: %s", k)
			}
		}
	}

	// 预热连接以排除 go-redis v9 握手命令（hello/client setinfo）。
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatalf("ping warmup: %v", err)
	}
	// 普通认证必须严格仅 1 次 Redis RTT。
	counter.n.Store(0)
	gotSess, newTok, err := mgr.Authenticate(ctx, pair.AccessToken)
	if err != nil || newTok != "" || gotSess.ClientID != "pc-web" {
		t.Fatalf("Authenticate failed: err=%v newTok=%q sess=%+v", err, newTok, gotSess)
	}
	if counter.n.Load() != 1 {
		t.Fatalf("expected 1 Redis RTT on normal auth, got %d", counter.n.Load())
	}

	// 并发 20 路使用同一个旧 Refresh Token 刷新：命中宽限期，返回同一对新令牌且零误杀。
	const workers = 20
	pairs := make([]*TokenPair, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			p, _, err := mgr.Refresh(ctx, pair.RefreshToken)
			pairs[idx] = p
			errs[idx] = err
		}(i)
	}
	close(start)
	wg.Wait()

	refPair := pairs[0]
	for i := 0; i < workers; i++ {
		if errs[i] != nil || pairs[i] == nil {
			t.Fatalf("concurrent refresh %d failed: %v", i, errs[i])
		}
		if pairs[i].RefreshToken != refPair.RefreshToken {
			t.Fatalf("grace refresh returned inconsistent token pair!")
		}
	}
	if reuseCount.Load() != 0 {
		t.Fatalf("concurrent refresh falsely triggered reuse detection")
	}

	// 验证 ClientID 与 Attributes 在刷新后未丢失。
	afterSess, _, err := mgr.Authenticate(ctx, refPair.AccessToken)
	if err != nil || afterSess.ClientID != "pc-web" || afterSess.Attributes["tag"] != "vip" {
		t.Fatalf("refresh lost client_id or attributes: %+v err=%v", afterSess, err)
	}

	// 超过宽限期后重放旧 Refresh Token：精确吊销当前会话并写入 REUSE_DETECTED。
	clk.Advance(15 * time.Second)
	_, _, err = mgr.Refresh(ctx, pair.RefreshToken)
	var appErr *errx.AppError
	if !errors.As(err, &appErr) || appErr.Code != errx.CodeTokenReuseDetected {
		t.Fatalf("expected CodeTokenReuseDetected on replay, got %v", err)
	}
	if reuseCount.Load() != 1 {
		t.Fatalf("expected OnReuseDetected hook invoked once")
	}

	// 重放吊销绝不锁死用户重新登录。
	rePair, _, err := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 42, Username: "alice", ClientID: "pc-web"})
	if err != nil {
		t.Fatalf("re-login after reuse failed: %v", err)
	}
	if _, _, err := mgr.Authenticate(ctx, rePair.AccessToken); err != nil {
		t.Fatalf("re-login token should authenticate immediately: %v", err)
	}

	// 已踢/已登出会话调 Refresh 绝不复活。
	if err := mgr.LogoutByAccess(ctx, rePair.AccessToken); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, _, err := mgr.Refresh(ctx, rePair.RefreshToken); err == nil {
		t.Fatalf("logged-out session resurrected via Refresh!")
	}
	_ = sess
}

func TestKickIDORSilentRenewIdleTimeoutAndClientPolicy(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	pol := &staticPolicyProvider{
		policy: &ClientPolicy{
			ClientID:     "app",
			Enabled:      true,
			AllowedPaths: []string{"/api/profile"},
			IPWhitelist:  []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")},
			GrantTypes:   map[string]bool{"sms": true},
		},
	}

	mgr, err := NewManager(rdb, Config{
		Secret:      testHS512Secret,
		AccessTTL:   30 * time.Minute,
		RefreshTTL:  24 * time.Hour,
		AutoRefresh: 10 * time.Minute,
		AccessGrace: 30 * time.Second,
		MaxDevices:  3,
	}, WithClock(clk.Now), WithClientPolicyProvider(pol))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	ctx := context.Background()

	// 精确 grantType 校验（禁子串包含）。
	if pol.policy.AllowGrantType("sms_v2") || !pol.policy.AllowGrantType("sms") {
		t.Fatalf("grantType check must be exact set match")
	}

	// 跨用户 KickSession 必须返回 ErrForbidden 且受害者会话完好。
	victimPair, victimSess, _ := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 100, Username: "victim", ClientID: "app", IdleTimeout: 5 * time.Minute})
	if err := mgr.KickSession(ctx, 200, victimSess.SessionID); !errors.Is(err, errx.ErrForbidden) {
		t.Fatalf("expected ErrForbidden on cross-user kick, got %v", err)
	}
	if _, _, err := mgr.Authenticate(ctx, victimPair.AccessToken); err != nil {
		t.Fatalf("victim session should remain intact: %v", err)
	}

	// 进入自动续期窗口触发静默续期，且旧 Access 在宽限期内仍可用（不互踢 401）。
	clk.Advance(22 * time.Minute)
	_, newAccess, err := mgr.Authenticate(ctx, victimPair.AccessToken)
	// 先因 IdleTimeout(5m) 触发空闲超时失效。
	if err == nil {
		t.Fatalf("expected idle timeout error, got newAccess=%q", newAccess)
	}

	// 非空闲超时场景下验证静默续期宽限。
	p2, _, _ := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 101, Username: "bob", ClientID: "app"})
	clk.Advance(25 * time.Minute)
	_, renewed, err := mgr.Authenticate(ctx, p2.AccessToken)
	if err != nil || renewed == "" {
		t.Fatalf("expected silent renewal, err=%v renewed=%q", err, renewed)
	}
	// 旧 Access 宽限期内仍放行。
	if _, _, err := mgr.Authenticate(ctx, p2.AccessToken); err != nil {
		t.Fatalf("old access token should be valid inside grace window: %v", err)
	}

	// 中间件测试：客户端 IP 白名单与停用实时拦截。
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(web.TrustedProxyClientIP(nil))
	r.GET("/api/profile", mgr.AuthMiddleware(nil), func(c *gin.Context) { c.Status(http.StatusOK) })

	req := httptest.NewRequest(http.MethodGet, "/api/profile", nil)
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set("Authorization", "bearer "+renewed) // 大小写不敏感 Bearer
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for allowed IP, got %d %s", w.Code, w.Body.String())
	}

	// 不在白名单 IP 拒绝 403。
	req = httptest.NewRequest(http.MethodGet, "/api/profile", nil)
	req.RemoteAddr = "198.51.100.9:1234"
	req.Header.Set("Authorization", "Bearer "+renewed)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for disallowed IP, got %d", w.Code)
	}

	// 停用客户端后立即拦截存量 Token。
	pol.mu.Lock()
	pol.policy = &ClientPolicy{ClientID: "app", Enabled: false}
	pol.mu.Unlock()
	req = httptest.NewRequest(http.MethodGet, "/api/profile", nil)
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set("Authorization", "Bearer "+renewed)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when client disabled, got %d", w.Code)
	}

	// ListSessions / KickAllSessions / CookieWriter。
	list, err := mgr.ListSessions(ctx, 101, "")
	if err != nil || len(list) != 1 {
		t.Fatalf("expected 1 active session, got %d err=%v", len(list), err)
	}
	if err := mgr.KickAllSessions(ctx, 101, RevokePwdChanged); err != nil {
		t.Fatalf("KickAllSessions: %v", err)
	}
	if _, _, err := mgr.Authenticate(ctx, renewed); err == nil {
		t.Fatalf("session should be revoked after KickAllSessions")
	}

	cw := NewCookieWriter(CookieConfig{Name: "rt", Path: "/auth", SameSite: http.SameSiteLaxMode})
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	cw.Write(c, "tok-val", time.Hour)
	if !strings.Contains(rec.Header().Get("Set-Cookie"), "HttpOnly") {
		t.Fatalf("expected HttpOnly cookie")
	}
	cw.Clear(c)
}

func TestLoginGuardCaseNormalizationAndConcurrency(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	guard := NewLoginGuard(rdb, 5, 10*time.Minute)
	ctx := context.Background()

	// 交替 admin / Admin 尝试失败，共享同一个归一化计数。
	var err1, err2 error
	for i := 0; i < 6; i++ {
		id := "admin"
		if i%2 == 1 {
			id = " Admin "
		}
		err := guard.CheckAndExecute(ctx, id, func() error { return errors.New("wrong password") })
		if i == 0 {
			err1 = err
		}
		if i == 5 {
			err2 = err
		}
	}
	if err1 == nil {
		t.Fatalf("expected login failure error")
	}
	var lockErr *errx.AppError
	if !errors.As(err2, &lockErr) || lockErr.Code != errx.CodeLoginLocked {
		t.Fatalf("expected locked error after 5 normalized failures, got %v", err2)
	}
	// 并发检查不报错不越界。
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = guard.CheckAndExecute(ctx, "ADMIN", func() error { return nil })
		}()
	}
	wg.Wait()
}

func TestTokenAdditionalBranches(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))

	var revokedReasons []RevokeReason
	mgr, err := NewManager(rdb, Config{
		Secret:      testHS512Secret,
		AccessTTL:   30 * time.Minute,
		RefreshTTL:  24 * time.Hour,
		AutoRefresh: 5 * time.Minute,
		MaxDevices:  1,
	}, WithClock(clk.Now), WithHooks(Hooks{
		OnRevoked: func(_ int64, _ string, r RevokeReason) { revokedReasons = append(revokedReasons, r) },
	}))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	ctx := context.Background()

	p1, s1, _ := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 7, Username: "u7", ClientID: "web"})
	p2, s2, _ := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 7, Username: "u7", ClientID: "mobile"})
	if _, _, err := mgr.Authenticate(ctx, p1.AccessToken); err == nil {
		t.Fatalf("older session should be evicted under MaxDevices=1")
	}

	beforeTTL, _ := rdb.PTTL(ctx, sessKey(7, s2.SessionID)).Result()
	if err := mgr.UpdateSession(ctx, 7, s2.SessionID, func(s *TokenSession) { s.DeptName = "新部门" }); err != nil {
		t.Fatalf("UpdateSession: %v", err)
	}
	afterTTL, _ := rdb.PTTL(ctx, sessKey(7, s2.SessionID)).Result()
	if afterTTL > beforeTTL+time.Second {
		t.Fatalf("UpdateSession extended TTL unexpectedly: before=%v after=%v", beforeTTL, afterTTL)
	}
	loaded, _, err := mgr.Authenticate(ctx, p2.AccessToken)
	if err != nil || loaded.DeptName != "新部门" {
		t.Fatalf("UpdateSession change not persisted: %+v err=%v", loaded, err)
	}

	if err := mgr.LogoutByRefresh(ctx, p2.RefreshToken); err != nil {
		t.Fatalf("LogoutByRefresh: %v", err)
	}
	if _, _, err := mgr.Authenticate(ctx, p2.AccessToken); err == nil {
		t.Fatalf("token should be invalid after LogoutByRefresh")
	}

	for _, r := range []RevokeReason{RevokeReplaced, RevokeKicked, RevokePwdChanged, RevokeClientDisabled, RevokeReuseDetected, RevokeIdleExpired, RevokeSessionGone} {
		if reasonToError(r) == nil {
			t.Fatalf("reasonToError(%s) returned nil", r)
		}
	}

	p3, _, _ := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 8, Username: "u8", ClientID: "web"})
	clk.Advance(2 * time.Hour)
	if err := mgr.LogoutByAccess(ctx, p3.AccessToken); err != nil {
		t.Fatalf("expired access should still allow LogoutByAccess: %v", err)
	}
	if err := mgr.LogoutByAccess(ctx, "not-a-jwt"); err == nil {
		t.Fatalf("invalid jwt should fail LogoutByAccess")
	}
	if err := mgr.LogoutByRefresh(ctx, "not-a-jwt"); err == nil {
		t.Fatalf("invalid jwt should fail LogoutByRefresh")
	}

	if err := mgr.KickSession(ctx, 0, ""); err == nil {
		t.Fatalf("empty kick args must fail")
	}
	p4, s4, _ := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 9, Username: "u9", ClientID: "web"})
	if err := mgr.KickSession(ctx, 9, s4.SessionID); err != nil {
		t.Fatalf("owner kick failed: %v", err)
	}
	if _, _, err := mgr.Authenticate(ctx, p4.AccessToken); err == nil {
		t.Fatalf("kicked session should fail auth")
	}

	if ParseBearerToken("") != "" || ParseBearerToken("Basic abc") != "" {
		t.Fatalf("ParseBearerToken should reject non-bearer headers")
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/me", mgr.AuthMiddleware(func(c *gin.Context, _ string, s *TokenSession) {
		if cur, ok := CurrentSession(c); !ok || cur.UserID != s.UserID {
			t.Errorf("CurrentSession missing in callback")
		}
	}), func(c *gin.Context) { c.Status(http.StatusOK) })
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/me", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without Authorization header, got %d", w.Code)
	}

	cw := NewCookieWriter(CookieConfig{})
	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodGet, "/refresh", nil)
	c2.Request.AddCookie(&http.Cookie{Name: "gfd_refresh_token", Value: "r-tok"})
	if got := cw.Read(c2); got != "r-tok" {
		t.Fatalf("CookieWriter Read mismatch: %q", got)
	}

	guard := NewLoginGuard(rdb, 3, time.Minute)
	if err := guard.CheckAndExecute(ctx, "  ", func() error { return nil }); err == nil {
		t.Fatalf("empty identifier must fail")
	}
	if err := guard.CheckAndExecute(ctx, "OKUser", func() error { return nil }); err != nil {
		t.Fatalf("valid login failed: %v", err)
	}

	var nilPol *ClientPolicy
	if nilPol.AllowGrantType("a") || nilPol.AllowIP("1.2.3.4") || nilPol.AllowPath("/") {
		t.Fatalf("nil ClientPolicy must fail-closed")
	}
	pNoList := &ClientPolicy{Enabled: true}
	if !pNoList.AllowIP("1.2.3.4") || !pNoList.AllowPath("/any") {
		t.Fatalf("empty whitelist/paths should allow")
	}

	if _, err := NewManager(nil, Config{Secret: testHS512Secret}); err == nil {
		t.Fatalf("nil redis client must fail")
	}
	if _, err := NewManager(rdb, Config{Secret: "short"}); err == nil {
		t.Fatalf("short secret must fail")
	}
	if _, _, err := mgr.Refresh(ctx, "bad-refresh-jwt"); err == nil {
		t.Fatalf("invalid refresh jwt must fail")
	}
	if err := mgr.UpdateSession(ctx, 9999, "no-such-sid", func(s *TokenSession) {}); err == nil {
		t.Fatalf("UpdateSession missing sid must fail")
	}
	if err := mgr.UpdateSession(ctx, 9999, "no-such-sid", nil); err != nil {
		t.Fatalf("UpdateSession nil mutate should be no-op")
	}
	if err := mgr.KickAllSessions(ctx, 9999, RevokeKicked); err != nil {
		t.Fatalf("KickAllSessions empty user should succeed: %v", err)
	}
	_ = rdb.ZAdd(ctx, zsetKey(8888), goredis.Z{Score: 1, Member: "stale-sid"}).Err()
	staleList, err := mgr.ListSessions(ctx, 8888, "")
	if err != nil || len(staleList) != 0 {
		t.Fatalf("expected stale member cleaned, got %+v err=%v", staleList, err)
	}
	if _, err := NewJWTCodec(Config{Secret: "short"}, nil); err == nil {
		t.Fatalf("short JWTCodec secret must fail")
	}
	mgr2, err := NewManager(rdb, Config{Secret: testHS512Secret}, WithLogger(slog.Default()))
	if err != nil || mgr2 == nil {
		t.Fatalf("NewManager with logger failed: %v", err)
	}
	pA, _, _ := mgr.CreateToken(ctx, CreateTokenRequest{UserID: 777, Username: "u", ClientID: "pc"})
	if _, _, err := mgr.Authenticate(ctx, pA.AccessToken); err != nil {
		t.Fatalf("unexpected auth err: %v", err)
	}
	if (&ClientPolicy{Enabled: true, AllowedPaths: []string{"/only"}}).AllowPath("/other") {
		t.Fatalf("disallowed path should return false")
	}
	if (&ClientPolicy{Enabled: true, IPWhitelist: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}).AllowIP("not-an-ip") {
		t.Fatalf("invalid IP should fail-closed")
	}
	if strings.Contains(s1.SessionID, " ") || len(revokedReasons) == 0 {
		t.Fatalf("expected revoked hooks invoked")
	}
}

func TestConcurrentCreateTokenEnforcesMaxDevicesAtomically(t *testing.T) {
	_, rdb := testutil.NewMiniRedis(t)
	clk := testutil.NewFakeClock(time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	mgr, err := NewManager(rdb, Config{
		Secret:     testHS512Secret,
		AccessTTL:  30 * time.Minute,
		RefreshTTL: 24 * time.Hour,
		MaxDevices: 2,
	}, WithClock(clk.Now))
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	ctx := context.Background()

	const workers = 20
	pairs := make([]*TokenPair, workers)
	errs := make([]error, workers)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			p, _, e := mgr.CreateToken(ctx, CreateTokenRequest{
				UserID: 555, Username: "race_user", ClientID: "pc",
			})
			pairs[idx] = p
			errs[idx] = e
		}(i)
	}
	close(start)
	wg.Wait()

	for i, e := range errs {
		if e != nil {
			t.Fatalf("CreateToken %d failed: %v", i, e)
		}
	}
	card, err := rdb.ZCard(ctx, zsetKey(555)).Result()
	if err != nil || card != 2 {
		t.Fatalf("expected ZSET strictly capped at MaxDevices=2, got %d err=%v", card, err)
	}
	alive := 0
	replacedErr := 0
	for _, p := range pairs {
		_, _, aErr := mgr.Authenticate(ctx, p.AccessToken)
		if aErr == nil {
			alive++
			continue
		}
		var appErr *errx.AppError
		if errors.As(aErr, &appErr) && appErr.Code == errx.CodeTokenReplaced {
			replacedErr++
		}
	}
	if alive != 2 || replacedErr != workers-2 {
		t.Fatalf("expected 2 alive and %d REPLACED, got alive=%d replaced=%d", workers-2, alive, replacedErr)
	}
}
