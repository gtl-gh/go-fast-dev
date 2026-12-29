package errx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAppErrorImmutabilityAndUnwrap(t *testing.T) {
	cause := errors.New("pq: password authentication failed for user root")
	derived := ErrUnauthorized.WithMessage("令牌无效").WithCause(cause)

	if !errors.Is(derived, ErrUnauthorized) {
		t.Fatalf("expected derived error to match ErrUnauthorized via errors.Is")
	}
	if !errors.Is(derived, cause) {
		t.Fatalf("expected derived error to unwrap cause")
	}
	if strings.Contains(derived.Error(), "password") {
		t.Fatalf("Error() leaked internal cause: %q", derived.Error())
	}
	if ErrUnauthorized.PublicMsg == derived.PublicMsg {
		t.Fatalf("WithMessage mutated sentinel")
	}
	if ErrUnauthorized.InternalErr != nil {
		t.Fatalf("WithCause mutated sentinel")
	}

	var nilErr *AppError
	if nilErr.Error() != "" || nilErr.Unwrap() != nil || nilErr.Is(ErrForbidden) {
		t.Fatalf("nil AppError methods should be safe")
	}
	if c := nilErr.WithCode(123); c.Code != 123 {
		t.Fatalf("expected code 123, got %d", c.Code)
	}
	if s := nilErr.WithStatus(http.StatusTeapot); s.HTTPStatus != http.StatusTeapot {
		t.Fatalf("expected status 418, got %d", s.HTTPStatus)
	}
	if m := nilErr.WithMessage("hi"); m.PublicMsg != "hi" {
		t.Fatalf("expected message hi, got %q", m.PublicMsg)
	}
	if w := nilErr.WithCause(cause); !errors.Is(w, cause) {
		t.Fatalf("expected wrapped cause")
	}
	if e := ErrBadRequest.WithStatus(http.StatusUnprocessableEntity); e.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("unexpected status: %d", e.HTTPStatus)
	}
	if e := ErrBadRequest.WithCode(40099); e.Code != 40099 || ErrBadRequest.Code == 40099 {
		t.Fatalf("WithCode should copy without mutating sentinel")
	}
	if e := Wrap(40001, 0, "msg", cause); e.HTTPStatus != http.StatusInternalServerError {
		t.Fatalf("invalid http status should default to 500, got %d", e.HTTPStatus)
	}
}

func TestRespondErrorFailClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("unexpected error hides internal details", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, nil))
		r := gin.New()
		r.GET("/boom", func(c *gin.Context) {
			c.Set("request_id", "req-123")
			RespondError(c, fmt.Errorf("SELECT * FROM users WHERE secret='abc'"), logger)
		})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/boom", nil)
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "SELECT") || strings.Contains(rec.Body.String(), "secret") {
			t.Fatalf("response leaked internal error: %s", rec.Body.String())
		}
		var body ResponseBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("invalid json response: %v", err)
		}
		if body.Code != CodeInternal || body.RequestID != "req-123" || body.Msg != ErrInternal.PublicMsg {
			t.Fatalf("unexpected body: %+v", body)
		}
		if !strings.Contains(logBuf.String(), "SELECT") {
			t.Fatalf("expected internal error to be logged server-side")
		}
	})

	t.Run("app error with code mapper and wrapped error", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, nil))
		r := gin.New()
		r.GET("/deny", func(c *gin.Context) {
			err := fmt.Errorf("outer: %w", ErrForbidden.WithMessage("禁止越权"))
			RespondError(c, err, logger,
				WithRequestID("req-override"),
				WithCodeMapper(func(code int) int { return code + 100000 }),
			)
		})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/deny", nil)
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403, got %d", rec.Code)
		}
		var body ResponseBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if body.Code != 140300 || body.Msg != "禁止越权" || body.RequestID != "req-override" {
			t.Fatalf("unexpected body: %+v", body)
		}
	})

	t.Run("app error 500 logs internal cause", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&logBuf, nil))
		r := gin.New()
		r.GET("/fail", func(c *gin.Context) {
			RespondError(c, ErrInternal.WithCause(errors.New("disk full")), logger)
		})

		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/fail", nil)
		req.Header.Set("X-Request-ID", "hdr-1")
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500, got %d", rec.Code)
		}
		if !strings.Contains(logBuf.String(), "disk full") {
			t.Fatalf("expected internal cause in log, got %s", logBuf.String())
		}
		if strings.Contains(rec.Body.String(), "disk full") {
			t.Fatalf("response leaked internal cause: %s", rec.Body.String())
		}
	})

	t.Run("nil guard", func(t *testing.T) {
		RespondError(nil, errors.New("x"), nil)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		RespondError(c, nil, nil)
	})
}
