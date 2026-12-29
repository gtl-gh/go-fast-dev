// Package behavior 是隔离引入 github.com/wenlng/go-captcha/v2/slide 的纯自托管行为验证叶子包。
//
// 核心特性：
//   - 构造期一次性在内存中预加载底图与拼图资源，严禁按请求读盘；
//   - Redis Hash bcap:{challengeID} 存储 {x, y, attempts, issued_at}（拒空 ID，TTL 120s）；
//   - 单段 Lua 原子校验服务端耗时下限（>=250ms）、容差匹配、命中即删与错 3 次作废；
//   - 滑块轨迹点数与速度方差校验，拒绝零方差匀速直线拖动脚本；
//   - 实现 captcha.HumanVerifier SPI，适配 Vue PC 与移动端 UniApp。
//
// 并发安全：SlideService 并发安全（底层资源只读，并发生成与 Lua 原子校验）。
package behavior
