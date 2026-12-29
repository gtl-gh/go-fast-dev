// Package desensitize 提供 O(1) 零分配快路径的 Copy-on-Write 响应脱敏、
// Fail-Closed 权限/角色豁免与 RE2 安全的日志脱敏工具。
//
// 核心特性：
//   - 无 desensitize tag 的 DTO 直接命中 reflect.Type 缓存的 hasDesensitizeTag=false 快路径（0 allocs）；
//   - CoW 遍历将 time.Time、json.Marshaler、encoding.TextMarshaler 视为叶子节点原样保留；
//   - ExemptChecker 严格 Fail-Closed，password/secret/clear 强制不可豁免，不硬编码超管免脱敏；
//   - 全部切片基于 []rune，杜绝截断中文生僻字或 Emoji。
//
// 并发安全：Desensitizer 实例并发安全。
package desensitize
