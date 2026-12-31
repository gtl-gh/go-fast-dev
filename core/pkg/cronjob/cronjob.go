// Package cronjob 提供支持秒级表达式的 cron.Cron 构造方法。
package cronjob

import "github.com/robfig/cron/v3"

// NewWithSeconds 创建一个支持秒级字段（6 位表达式）的 cron.Cron 调度器。
func NewWithSeconds() *cron.Cron {
	secondParser := cron.NewParser(
		cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.DowOptional | cron.Descriptor,
	)
	return cron.New(cron.WithParser(secondParser), cron.WithChain())
}
