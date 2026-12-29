package errx

import (
	"errors"
	"net/http"
)

// AppError 表示可安全映射到 HTTP 响应的结构化业务错误。
// 并发安全：所有字段仅在构造时写入，With* 方法返回新副本而非原地修改。
type AppError struct {
	Code        int    `json:"code"`
	HTTPStatus  int    `json:"-"`
	PublicMsg   string `json:"msg"`
	InternalErr error  `json:"-"`
}

// New 创建一个不含底层原因的 AppError。
func New(code, httpStatus int, publicMsg string) *AppError {
	if httpStatus <= 0 {
		httpStatus = http.StatusInternalServerError
	}
	return &AppError{
		Code:       code,
		HTTPStatus: httpStatus,
		PublicMsg:  publicMsg,
	}
}

// Wrap 基于已有底层错误创建 AppError，底层原因仅通过 Unwrap 暴露给服务端日志。
func Wrap(code, httpStatus int, publicMsg string, cause error) *AppError {
	e := New(code, httpStatus, publicMsg)
	e.InternalErr = cause
	return e
}

// Error 返回安全的对外错误文案，绝不拼接 InternalErr 以防泄露 SQL/路径/密钥。
func (e *AppError) Error() string {
	if e == nil {
		return ""
	}
	return e.PublicMsg
}

// Unwrap 返回底层原因错误以兼容 errors.Is 与 errors.As。
func (e *AppError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.InternalErr
}

// Is 按业务错误码匹配哨兵错误，确保派生副本仍可被 errors.Is 识别。
func (e *AppError) Is(target error) bool {
	if e == nil || target == nil {
		return false
	}
	var other *AppError
	if errors.As(target, &other) && other != nil {
		return e.Code == other.Code
	}
	return false
}

// WithMessage 返回替换对外文案后的新副本。
func (e *AppError) WithMessage(msg string) *AppError {
	if e == nil {
		return New(CodeInternal, http.StatusInternalServerError, msg)
	}
	cp := *e
	cp.PublicMsg = msg
	return &cp
}

// WithCause 返回绑定底层原因的新副本，原哨兵保持不可变。
func (e *AppError) WithCause(err error) *AppError {
	if e == nil {
		return Wrap(CodeInternal, http.StatusInternalServerError, "系统繁忙，请稍后重试", err)
	}
	cp := *e
	cp.InternalErr = err
	return &cp
}

// WithCode 返回覆盖错误码的新副本。
func (e *AppError) WithCode(code int) *AppError {
	if e == nil {
		return New(code, http.StatusInternalServerError, "系统繁忙，请稍后重试")
	}
	cp := *e
	cp.Code = code
	return &cp
}

// WithStatus 返回覆盖 HTTP 状态码的新副本。
func (e *AppError) WithStatus(httpStatus int) *AppError {
	if e == nil {
		return New(CodeInternal, httpStatus, "系统繁忙，请稍后重试")
	}
	cp := *e
	cp.HTTPStatus = httpStatus
	return &cp
}
