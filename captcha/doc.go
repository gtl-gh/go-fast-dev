// Package captcha 提供零外部依赖的纯自托管人机对抗与一次性验证码能力：
//   - OTPService：crypto/rand 验证码 + 小写归一化 + Redis Lua 原子“比对/成功 DEL/错码计数达限再删”；
//   - RiskAssessor：轻量异常行为风控（账号失败数 + 同 IP 有界 Set ≤16 防膨胀 + 敏感入口基线）；
//   - POWService：动态难度自托管 ALTCHA PoW（先验 HMAC 与 SHA-256，全部通过后再 SET NX 防重放）；
//   - HumanVerifier SPI（可挂载 captcha/behavior 的 go-captcha/v2 实现）。
//
// 并发安全：OTPService、RiskAssessor 与 POWService 均并发安全。
package captcha
