// Package secbaseline 提供生产环境启动期的安全基线 Fail-Fast 校验。
//
// 校验范围：
//   - CORS AllowCredentials=true 与 AllowedOrigins 包含 "*" 共存（全环境拦截）；
//   - 生产环境强检非默认强 JWT 密钥（>=64B）、加密主密钥（>=32B）、关闭 Swagger 与开启上传安全校验。
//
// 并发安全：全部函数为无状态纯函数，并发安全。
package secbaseline
