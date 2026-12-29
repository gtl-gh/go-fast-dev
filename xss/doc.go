// Package xss 是隔离引入 github.com/microcosm-cc/bluemonday 的语义层富文本 HTML 清洗叶子包。
//
// 使用约定：禁止在 HTTP 中间件对原始 JSON 字符串做正则过滤；仅在反序列化后针对明确的富文本字段调用本包。
//
// 并发安全：bluemonday.Policy 构建后只读并发安全。
package xss
