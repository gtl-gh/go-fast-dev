// Package notify 提供零外部依赖的纯标准库邮件发送器（net/smtp + crypto/tls + mime/multipart + html/template）
// 与轻量化短信发送 SPI。
//
// 核心特性：
//   - MailBuilder 支持 Cc/Bcc、附件、CID 内嵌图与按次覆盖账号不污染全局；
//   - 严守 net/mail.ParseAddress 与 CRLF (\r\n\x00) 头注入拦截、默认超时与有界异步队列 Close(ctx)；
//   - SmsSender SPI 默认实现 LoggingSmsSender（脱敏日志，绝不打印验证码明文）；
//   - 生产启动期安全基线校验位于子包 notify/secbaseline。
//
// 并发安全：MailSender 与 LoggingSmsSender 均并发安全；MailSender 须在停机时调用 Close(ctx)。
package notify
