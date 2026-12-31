// Package response 提供与前端约定一致的统一 JSON 响应结构与快捷输出函数。
// 所有业务响应统一使用 HTTP 200 状态码，业务状态码放在 body.code 字段中。
package response

// Responses 定义统一响应接口。
type Responses interface {
	SetCode(int32)
	SetTraceID(string)
	SetMsg(string)
	SetData(any)
	SetSuccess(bool)
	Clone() Responses
}
