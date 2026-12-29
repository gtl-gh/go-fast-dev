package errx

import "net/http"

// 默认业务错误码号段，避开 HTTP 状态码并与 docs/03 约定一致。
const (
	// CodeBadRequest 通用参数非法。
	CodeBadRequest = 40000
	// CodeUnauthorized 未登录或凭证无效。
	CodeUnauthorized = 40100
	// CodeForbidden 无权限或越权拒绝。
	CodeForbidden = 40300
	// CodeNotFound 资源不存在。
	CodeNotFound = 40400
	// CodeConflict 状态冲突。
	CodeConflict = 40900
	// CodePayloadTooLarge 请求体超过上限。
	CodePayloadTooLarge = 41300
	// CodeTooManyRequests 触发限流或频控。
	CodeTooManyRequests = 42900
	// CodeInternal 服务端内部错误（Fail-Closed 通用码）。
	CodeInternal = 50000

	// CodeTokenExpired 访问令牌过期。
	CodeTokenExpired = 40101
	// CodeTokenReplaced 会话被其他设备顶下线。
	CodeTokenReplaced = 40102
	// CodeTokenKicked 会话被管理员强退。
	CodeTokenKicked = 40103
	// CodeTokenPwdChanged 因密码变更导致会话失效。
	CodeTokenPwdChanged = 40104
	// CodeTokenClientDisabled 客户端已停用。
	CodeTokenClientDisabled = 40105
	// CodeTokenReuseDetected 检测到 Refresh Token 重放攻击。
	CodeTokenReuseDetected = 40106
	// CodeLoginFailed 登录失败统一模糊错误码。
	CodeLoginFailed = 40107
	// CodeLoginLocked 登录失败次数过多已锁定。
	CodeLoginLocked = 40108

	// CodeRateLimited 限流拦截。
	CodeRateLimited = 42901
	// CodeIdempotentConflict 重复提交 / 幂等占位冲突。
	CodeIdempotentConflict = 42902
	// CodeSignatureInvalid API 签名校验失败。
	CodeSignatureInvalid = 42903
	// CodeLockFailed 分布式锁获取失败。
	CodeLockFailed = 42904

	// CodeFileInvalidName 文件名非法。
	CodeFileInvalidName = 43001
	// CodeFileInvalidType 文件类型或魔数校验失败。
	CodeFileInvalidType = 43002
	// CodeFileTooLarge 文件超过大小上限。
	CodeFileTooLarge = 43003
	// CodeFileChunkConflict 分片上传状态冲突。
	CodeFileChunkConflict = 43004
	// CodeFileArchiveUnsafe 压缩包存在 ZipBomb 或 ZipSlip 风险。
	CodeFileArchiveUnsafe = 43005
	// CodeFileHashMismatch 合并文件哈希不匹配。
	CodeFileHashMismatch = 43006

	// CodeCaptchaInvalid 验证码错误或已过期。
	CodeCaptchaInvalid = 43101
	// CodeCaptchaExhausted 验证码超过重试上限已作废。
	CodeCaptchaExhausted = 43102
	// CodePOWInvalid 工作量证明校验失败或已重放。
	CodePOWInvalid = 43103
	// CodeRiskBlocked 高风险请求触发冷却拒绝。
	CodeRiskBlocked = 43104
)

// 预定义不可变错误哨兵，业务与中间件应优先基于 WithCause/WithMessage 派生。
var (
	ErrBadRequest         = New(CodeBadRequest, http.StatusBadRequest, "请求参数不合法")
	ErrUnauthorized       = New(CodeUnauthorized, http.StatusUnauthorized, "未登录或登录已过期")
	ErrForbidden          = New(CodeForbidden, http.StatusForbidden, "无权访问该资源")
	ErrNotFound           = New(CodeNotFound, http.StatusNotFound, "资源不存在")
	ErrConflict           = New(CodeConflict, http.StatusConflict, "资源状态冲突，请重试")
	ErrPayloadTooLarge    = New(CodePayloadTooLarge, http.StatusRequestEntityTooLarge, "请求体超过允许上限")
	ErrTooManyRequests    = New(CodeTooManyRequests, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
	ErrInternal           = New(CodeInternal, http.StatusInternalServerError, "系统繁忙，请稍后重试")
	ErrIdempotentConflict = New(CodeIdempotentConflict, http.StatusConflict, "请勿重复提交")
	ErrSignatureInvalid   = New(CodeSignatureInvalid, http.StatusUnauthorized, "签名校验失败")
	ErrLockFailed         = New(CodeLockFailed, http.StatusTooManyRequests, "操作正在处理中，请稍后重试")
)

// CodeMapper 用于业务侧覆写默认错误码号段以对齐既有前端契约。
type CodeMapper func(defaultCode int) int
