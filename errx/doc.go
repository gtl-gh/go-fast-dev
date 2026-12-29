// Package errx 提供不可变的结构化业务错误 AppError 与 Fail-Closed 的 Gin 错误映射。
//
// 并发安全：AppError 为不可变值语义（所有 With* 方法均返回新副本），可安全跨协程传递；
// RespondError 对未识别的底层错误严格 Fail-Closed，仅在服务端日志记录原始错误，对外固定通用文案。
package errx
