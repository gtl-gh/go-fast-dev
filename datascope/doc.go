// Package datascope 提供懒加载、强类型 Redis 缓存、支持多角色权限收敛与 6 种标准策略的数据权限 Scopes。
//
// 核心特性：
//   - 懒加载（Lazy Load）：仅首次调用 ReadScope/WriteScope 时加载并缓存于当前请求 ctx，非数据权限接口 0 RTT；
//   - 严格 Fail-Closed：未登录、空上下文、空角色、UserID<=0、DeptID<=0 一律附加 1 = 0；
//   - 6 种策略：ALL / CUSTOM / DEPT / DEPT_AND_CHILD / SELF / DEPT_AND_CHILD_OR_SELF；
//   - 显式 ReadScope / WriteScope（覆盖 SELECT/UPDATE/DELETE），db.Where(subTx) 强括号隔离 OR；
//   - 配合 dbx.AfterCommit 实现部门移动后旧/新祖先缓存精准 UNLINK 失效。
//
// 并发安全：Loader 与 PolicyRegistry 并发安全；不可变 context.Context 传递忽略标记。
package datascope
