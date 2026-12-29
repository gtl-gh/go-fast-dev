// Package encrypt 提供基于多版本密钥环、HKDF-SHA256 与 AES-256-GCM 的字段级加密、
// 盲索引与 GORM schema.SerializerInterface（serializer:enc）集成。
//
// 核心特性：
//   - 高辨识度信封格式 ENC$<keyID>$<base64url(nonce12 || ciphertext || tag16)>，杜绝 "vip:138..." 误判；
//   - 绑定 AAD = keyID|table.col，阻断跨列密文移植；
//   - 失败即报错（Fail-Closed），严禁吞异常明文落库；
//   - 保留零外部依赖 CipherSuite 接口，支持按需挂载外部国密套件。
//
// 并发安全：Encryptor 构建后并发安全。
package encrypt
