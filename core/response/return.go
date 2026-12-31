package response

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/gtl-gh/go-fast-dev/core/pkg"
)

// Default 是默认响应原型对象。
var Default Responses = &response{}

// Error 输出失败响应（HTTP 200，业务码写入 body.code）。
func Error(c *gin.Context, code int, err error, msg string) {
	res := Default.Clone()
	if err != nil {
		res.SetMsg(err.Error())
	}
	if msg != "" {
		res.SetMsg(msg)
	}
	res.SetTraceID(pkg.GenerateMsgIDFromContext(c))
	res.SetCode(int32(code))
	res.SetSuccess(false)
	c.Set("result", res)
	c.Set("status", code)
	c.AbortWithStatusJSON(http.StatusOK, res)
}

// OK 输出成功响应（HTTP 200，body.code=200）。
func OK(c *gin.Context, data any, msg string) {
	res := Default.Clone()
	res.SetData(data)
	res.SetSuccess(true)
	if msg != "" {
		res.SetMsg(msg)
	}
	res.SetTraceID(pkg.GenerateMsgIDFromContext(c))
	res.SetCode(http.StatusOK)
	c.Set("result", res)
	c.Set("status", http.StatusOK)
	c.AbortWithStatusJSON(http.StatusOK, res)
}

// PageOK 输出分页成功响应。
func PageOK(c *gin.Context, result any, count, pageIndex, pageSize int, msg string) {
	res := page{
		Page: Page{
			Count:     count,
			PageIndex: pageIndex,
			PageSize:  pageSize,
		},
		List: result,
	}
	OK(c, res, msg)
}

// Custum 输出自定义 Map 响应体，并自动注入 requestId。
func Custum(c *gin.Context, data gin.H) {
	data["requestId"] = pkg.GenerateMsgIDFromContext(c)
	c.Set("result", data)
	c.AbortWithStatusJSON(http.StatusOK, data)
}
