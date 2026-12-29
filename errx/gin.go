package errx

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// ResponseBody 是统一的错误 JSON 响应结构。
type ResponseBody struct {
	Code      int    `json:"code"`
	Msg       string `json:"msg"`
	RequestID string `json:"requestId,omitempty"`
}

// RespondOption 自定义 Gin 错误响应行为。
type RespondOption func(*respondOptions)

type respondOptions struct {
	codeMapper CodeMapper
	requestID  string
}

// WithCodeMapper 注入业务侧错误码覆写函数。
func WithCodeMapper(mapper CodeMapper) RespondOption {
	return func(o *respondOptions) {
		o.codeMapper = mapper
	}
}

// WithRequestID 显式指定响应中的 requestId。
func WithRequestID(id string) RespondOption {
	return func(o *respondOptions) {
		o.requestID = id
	}
}

// RespondError 将错误以 Fail-Closed 原则写入 Gin JSON 响应并中止请求链。
// 命中 *AppError 时输出其 HTTPStatus、Code 与 PublicMsg；
// 未命中时仅记录服务端日志，对外固定返回 500 与通用文案。
func RespondError(c *gin.Context, err error, logger *slog.Logger, opts ...RespondOption) {
	if c == nil || err == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}

	var opt respondOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&opt)
		}
	}

	reqID := opt.requestID
	if reqID == "" {
		reqID = c.GetHeader("X-Request-ID")
		if reqID == "" {
			if v, ok := c.Get("request_id"); ok {
				if s, ok := v.(string); ok {
					reqID = s
				}
			}
		}
	}

	var appErr *AppError
	if errors.As(err, &appErr) && appErr != nil {
		code := appErr.Code
		if opt.codeMapper != nil {
			code = opt.codeMapper(code)
		}
		status := appErr.HTTPStatus
		if status <= 0 {
			status = http.StatusInternalServerError
		}
		if status >= http.StatusInternalServerError {
			logger.Error("request failed with app error",
				"request_id", reqID,
				"code", code,
				"path", c.FullPath(),
				"err", appErr.InternalErr,
			)
		}
		c.AbortWithStatusJSON(status, ResponseBody{
			Code:      code,
			Msg:       appErr.PublicMsg,
			RequestID: reqID,
		})
		return
	}

	// Fail-Closed：未知错误严禁向客户端回传 err.Error()，避免泄露 SQL、文件路径或凭证。
	logger.Error("request failed with unexpected error",
		"request_id", reqID,
		"path", c.FullPath(),
		"err", err,
	)
	code := CodeInternal
	if opt.codeMapper != nil {
		code = opt.codeMapper(code)
	}
	c.AbortWithStatusJSON(http.StatusInternalServerError, ResponseBody{
		Code:      code,
		Msg:       ErrInternal.PublicMsg,
		RequestID: reqID,
	})
}
