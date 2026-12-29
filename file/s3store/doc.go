// Package s3store 是隔离引入 github.com/aws/aws-sdk-go-v2 的统一 S3 协议驱动叶子包。
//
// 核心特性：
//   - 显式配置 ForcePathStyle、AccessPolicy（默认 PRIVATE）与 Checksum: WHEN_REQUIRED；
//   - ClientRegistry 基于 atomic.Pointer + singleflight + 引用计数 drain 实现热切换不中断在途大文件流；
//   - 自定义域名无桶名预签名（aws/signer/v4.PresignHTTP）与 S3 Presigned POST Policy 锁定直传；
//   - 可选 Redis Pub/Sub 跨节点配置失效广播与 Close(ctx) 优雅退出。
//
// 并发安全：Store 与 ClientRegistry 均并发安全；ClientRegistry 须在停机时调用 Close(ctx)。
package s3store
