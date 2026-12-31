// Package api 提供控制器基类 Api（链式上下文、参数绑定、ORM/Service 注入、统一响应）
// 以及集成脱敏与 errx 错误映射的 BaseApi。
package api

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"

	vd "github.com/bytedance/go-tagexpr/v2/validator"
	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"gorm.io/gorm"

	"github.com/gtl-gh/go-fast-dev/core/logger"
	"github.com/gtl-gh/go-fast-dev/core/pkg"
	"github.com/gtl-gh/go-fast-dev/core/response"
	"github.com/gtl-gh/go-fast-dev/core/service"
	"github.com/gtl-gh/go-fast-dev/desensitize"
	"github.com/gtl-gh/go-fast-dev/errx"
)

// Api 是面向 Gin 控制器的通用基类（非并发安全，每请求独立实例使用）。
type Api struct {
	Context *gin.Context
	Logger  *logger.Helper
	Orm     *gorm.DB
	Errors  error
}

// AddError 累加控制器初始化错误。
func (e *Api) AddError(err error) {
	if err == nil {
		return
	}
	if e.Errors == nil {
		e.Errors = err
	} else {
		e.Errors = fmt.Errorf("%v; %w", e.Errors, err)
	}
}

// MakeContext 绑定 gin.Context 与请求级 Logger。
func (e *Api) MakeContext(c *gin.Context) *Api {
	e.Context = c
	e.Logger = GetRequestLogger(c)
	return e
}

// GetLogger 返回当前请求的 Logger Helper。
func (e *Api) GetLogger() *logger.Helper {
	return GetRequestLogger(e.Context)
}

// Bind 按指定 binding 列表绑定请求参数；未指定时按结构体字段 tag 自动推导，
// 并执行 Gin Validator 与 go-tagexpr vd 校验（忽略合法空请求体的 io.EOF）。
func (e *Api) Bind(d any, bindings ...binding.Binding) *Api {
	var err error
	var validated bool
	if len(bindings) == 0 {
		bindings = inferBindingsForStruct(d)
	}
	for i := range bindings {
		if bindings[i] == nil {
			err = e.Context.ShouldBindUri(d)
		} else {
			err = e.Context.ShouldBindWith(d, bindings[i])
		}
		if err != nil && errors.Is(err, io.EOF) {
			if e.Logger != nil {
				e.Logger.Warn("request body is not present anymore.")
			}
			err = nil
			continue
		}
		if err != nil {
			e.AddError(err)
			break
		}
		validated = true
	}
	if !validated && e.Errors == nil && binding.Validator != nil {
		if err = binding.Validator.ValidateStruct(d); err != nil {
			e.AddError(err)
		}
	}
	if err1 := vd.Validate(d); err1 != nil {
		e.AddError(err1)
	}
	return e
}

func inferBindingsForStruct(d any) []binding.Binding {
	if d == nil {
		return nil
	}
	t := reflect.TypeOf(d)
	if t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return []binding.Binding{binding.JSON}
	}
	var hasJSON, hasForm, hasURI, hasHeader, hasXML, hasYAML bool
	var walk func(rt reflect.Type)
	walk = func(rt reflect.Type) {
		if rt.Kind() == reflect.Ptr {
			rt = rt.Elem()
		}
		if rt.Kind() != reflect.Struct {
			return
		}
		for i := 0; i < rt.NumField(); i++ {
			f := rt.Field(i)
			if f.Anonymous {
				walk(f.Type)
			}
			if v, ok := f.Tag.Lookup("json"); ok && v != "-" {
				hasJSON = true
			}
			if v, ok := f.Tag.Lookup("form"); ok && v != "-" {
				hasForm = true
			}
			if v, ok := f.Tag.Lookup("uri"); ok && v != "-" {
				hasURI = true
			}
			if v, ok := f.Tag.Lookup("header"); ok && v != "-" {
				hasHeader = true
			}
			if v, ok := f.Tag.Lookup("xml"); ok && v != "-" {
				hasXML = true
			}
			if v, ok := f.Tag.Lookup("yaml"); ok && v != "-" {
				hasYAML = true
			}
		}
	}
	walk(t)

	out := make([]binding.Binding, 0, 4)
	if hasJSON {
		out = append(out, binding.JSON)
	}
	if hasForm {
		out = append(out, binding.Form)
	}
	if hasXML {
		out = append(out, binding.XML)
	}
	if hasYAML {
		out = append(out, binding.YAML)
	}
	if hasHeader {
		out = append(out, binding.Header)
	}
	if hasURI {
		out = append(out, nil)
	}
	return out
}

// GetOrm 从请求上下文提取 *gorm.DB。
func (e *Api) GetOrm() (*gorm.DB, error) {
	db, err := pkg.GetOrm(e.Context)
	if err != nil {
		e.Error(500, err, "数据库连接获取失败")
		return nil, err
	}
	return db, nil
}

// MakeOrm 从请求上下文注入 Orm 字段。
func (e *Api) MakeOrm() *Api {
	if e.Logger == nil {
		e.AddError(errors.New("at MakeOrm logger is nil"))
		return e
	}
	db, err := pkg.GetOrm(e.Context)
	if err != nil {
		e.Logger.Errorf("get db error: %v", err)
		e.AddError(err)
	}
	e.Orm = db
	return e
}

// MakeService 将当前请求的 Orm 与 Logger 注入 Service。
func (e *Api) MakeService(c *service.Service) *Api {
	c.Log = e.Logger
	c.Orm = e.Orm
	return e
}

// Error 输出失败响应。
func (e *Api) Error(code int, err error, msg string) {
	response.Error(e.Context, code, err, msg)
}

// OK 输出成功响应。
func (e *Api) OK(data any, msg string) {
	response.OK(e.Context, data, msg)
}

// PageOK 输出分页成功响应。
func (e *Api) PageOK(result any, count, pageIndex, pageSize int, msg string) {
	response.PageOK(e.Context, result, count, pageIndex, pageSize, msg)
}

// Custom 输出自定义 JSON Map 响应。
func (e *Api) Custom(data gin.H) {
	response.Custum(e.Context, data)
}

// Translate 按同名且可转换的导出字段拷贝结构体数据。
func (e *Api) Translate(form, to any) {
	pkg.Translate(form, to)
}

// GetRequestLogger 从 gin.Context 获取带请求 ID 字段的 Logger Helper。
func GetRequestLogger(c *gin.Context) *logger.Helper {
	if c != nil {
		if l, ok := c.Get(pkg.LoggerKey); ok {
			if h, ok := l.(*logger.Helper); ok && h != nil {
				return h
			}
		}
	}
	return logger.NewHelper(logger.DefaultLogger)
}

// SetRequestLogger 为当前请求绑定带请求 ID 的 Logger Helper。
func SetRequestLogger(c *gin.Context) {
	if c == nil {
		return
	}
	reqID := pkg.GenerateMsgIDFromContext(c)
	l := logger.NewHelper(logger.DefaultLogger.Fields(map[string]any{
		pkg.TrafficKey: reqID,
	}))
	c.Set(pkg.LoggerKey, l)
}

// BaseApi 嵌入 Api，并扩展 desensitize 响应脱敏输出与 errx Fail-Closed 错误映射。
type BaseApi struct {
	Api
	Desensitizer *desensitize.Desensitizer
	SlogLogger   *slog.Logger
}

// OKOutput 对响应体按需执行 CoW 脱敏并写出标准 JSON。
func (b *BaseApi) OKOutput(data any, msg string) {
	if b.Context == nil {
		return
	}
	d := b.Desensitizer
	if d == nil {
		d = desensitize.NewDefault()
	}
	safe := d.Process(b.Context.Request.Context(), data)
	b.Context.JSON(http.StatusOK, gin.H{
		"code": http.StatusOK,
		"msg":  msg,
		"data": safe,
	})
}

// FailError 使用 errx.RespondError 执行 Fail-Closed 错误响应映射。
func (b *BaseApi) FailError(err error, opts ...errx.RespondOption) {
	if b.Context == nil {
		return
	}
	errx.RespondError(b.Context, err, b.SlogLogger, opts...)
}
