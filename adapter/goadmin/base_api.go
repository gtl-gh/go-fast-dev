package goadmin

import (
	"log/slog"
	"net/http"

	"github.com/go-admin-team/go-admin-core/v2/sdk/api"

	"github.com/gtl-gh/go-fast-dev/desensitize"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// BaseApi 嵌入 go-admin-core/v2/sdk/api.Api，扩展 desensitize 响应输出与 errx Fail-Closed 错误映射。
// 非并发安全（与上游 api.Api 一致，每请求独立实例使用）。
type BaseApi struct {
	api.Api
	Desensitizer *desensitize.Desensitizer
	SlogLogger   *slog.Logger
}

// OKOutput 对响应体按需执行 CoW 脱敏（无 tag DTO 走 O(1) 零分配快路径）并写出标准 JSON。
func (b *BaseApi) OKOutput(data any, msg string) {
	if b.Context == nil {
		return
	}
	d := b.Desensitizer
	if d == nil {
		d = desensitize.NewDefault()
	}
	safe := d.Process(b.Context.Request.Context(), data)
	b.Context.JSON(http.StatusOK, ginOKBody{
		Code: http.StatusOK,
		Msg:  msg,
		Data: safe,
	})
}

// FailError 使用 errx.RespondError 执行 Fail-Closed 错误响应映射。
func (b *BaseApi) FailError(err error, opts ...errx.RespondOption) {
	if b.Context == nil {
		return
	}
	errx.RespondError(b.Context, err, b.SlogLogger, opts...)
}

type ginOKBody struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Data any    `json:"data,omitempty"`
}
