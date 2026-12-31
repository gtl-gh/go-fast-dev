// Package dbx 提供数据库增强工具集。
//
// 核心能力：
//   - 异构多数据源管理器（Manager）与单源读写分离（基于 gorm.io/plugin/dbresolver）；
//   - RFC 9562 Section 6.2 单调 UUID v7 生成器（12-bit 序列号抗时钟回拨）；
//   - 强制主键 Tie-Breaker 的行值游标分页与白名单排序偏移分页；
//   - Transaction 与 AfterCommit 事务后钩子；
//   - 脱敏截断 GORM SQL Logger（IgnoreTables 先剥离单引号字面量再正则匹配）；
//   - 基于 context.Context 的原生 db.Unscoped() 软删除忽略；
//   - 参数化跨库 FindInSet 条件构造。
//
// 并发安全：Manager、UUIDv7Generator 与 SQLLogger 并发安全；Transaction 的 AfterCommit 队列仅限同一事务调用链使用。
package dbx
