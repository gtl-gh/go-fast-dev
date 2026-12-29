package goadmin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/go-admin-team/go-admin-core/v2/jwtauth/user"
	corelogger "github.com/go-admin-team/go-admin-core/v2/logger"

	"github.com/gtl-gh/go-fast-dev/token"
)

type spyLogger struct {
	lastLevel corelogger.Level
	lastMsg   string
	fields    map[string]any
}

func (s *spyLogger) Init(...corelogger.Option) error { return nil }
func (s *spyLogger) Options() corelogger.Options     { return corelogger.Options{} }
func (s *spyLogger) String() string                  { return "spy" }
func (s *spyLogger) Fields(f map[string]any) corelogger.Logger {
	s.fields = f
	return s
}
func (s *spyLogger) Log(lvl corelogger.Level, v ...any) {
	s.lastLevel = lvl
	if len(v) > 0 {
		s.lastMsg, _ = v[0].(string)
	}
}
func (s *spyLogger) Logf(lvl corelogger.Level, _ string, _ ...any) { s.lastLevel = lvl }

func TestWriteGoAdminContextAndUserHelpers(t *testing.T) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/test", nil)

	sess := &token.TokenSession{
		UserID:         12345,
		Username:       "alice",
		RoleID:         7,
		RoleKey:        "admin",
		RoleName:       "管理员",
		DeptID:         99,
		DeptName:       "研发中心",
		DataScope:      "1",
		AccessExpireAt: time.Now().Add(time.Hour).UnixMilli(),
	}
	WriteGoAdminContext(c, "raw-jwt-str", sess)

	// 验证上游 jwtauth/user 全部读取方法零 panic 且精确取值。
	if got := user.GetUserId(c); got != 12345 {
		t.Fatalf("GetUserId mismatch: got %d", got)
	}
	if got := user.GetUserIdStr(c); got != "12345" {
		t.Fatalf("GetUserIdStr mismatch: got %q", got)
	}
	if got := user.GetUserName(c); got != "alice" {
		t.Fatalf("GetUserName mismatch: got %q", got)
	}
	if got := user.GetRoleId(c); got != 7 {
		t.Fatalf("GetRoleId mismatch: got %d", got)
	}
	if got := user.GetRoleName(c); got != "admin" {
		t.Fatalf("GetRoleName mismatch: got %q", got)
	}
	if got := user.GetDeptId(c); got != 99 {
		t.Fatalf("GetDeptId mismatch: got %d", got)
	}
	if got := user.GetDeptName(c); got != "研发中心" {
		t.Fatalf("GetDeptName mismatch: got %q", got)
	}
	if raw, ok := c.Get(RawTokenContextKey); !ok || raw.(string) != "raw-jwt-str" {
		t.Fatalf("RawTokenContextKey mismatch")
	}
}

func TestSlogHandlerAndBaseApi(t *testing.T) {
	spy := &spyLogger{}
	h := NewSlogHandler(spy, slog.LevelInfo).WithGroup("req").WithAttrs([]slog.Attr{slog.String("id", "1")})
	sl := slog.New(h)
	sl.Debug("ignored")
	if spy.lastMsg != "" {
		t.Fatalf("debug should be filtered")
	}
	sl.Warn("hello", "k", "v")
	if spy.lastLevel != corelogger.WarnLevel || spy.lastMsg != "hello" || spy.fields["req.id"] != "1" || spy.fields["req.k"] != "v" {
		t.Fatalf("unexpected bridged log: %+v", spy)
	}

	type respDTO struct {
		Phone string `json:"phone" desensitize:"mobile"`
	}
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/ok", nil)
	b := &BaseApi{SlogLogger: sl}
	b.Context = c
	b.OKOutput(respDTO{Phone: "13800138000"}, "ok")
	var out struct {
		Data respDTO `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if out.Data.Phone != "138****8000" {
		t.Fatalf("BaseApi OKOutput failed to desensitize: %q", out.Data.Phone)
	}

	w2 := httptest.NewRecorder()
	c2, _ := gin.CreateTestContext(w2)
	c2.Request = httptest.NewRequest(http.MethodGet, "/fail", nil)
	b.Context = c2
	b.FailError(errors.New("secret sql error"))
	if w2.Code != http.StatusInternalServerError || strings.Contains(w2.Body.String(), "secret sql") {
		t.Fatalf("BaseApi FailError leaked or wrong code: %d %s", w2.Code, w2.Body.String())
	}

	type extCfg struct{ Flag bool }
	get := RegisterExtend[extCfg]("gfd_test_ext")
	if get() == nil {
		t.Fatalf("RegisterExtend accessor must never return nil")
	}
	_ = context.Background()
}
