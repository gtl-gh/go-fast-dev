// Package sdk 暴露进程级默认 Runtime 单例。
package sdk

import "github.com/gtl-gh/go-fast-dev/core/runtime"

// Runtime 是进程级默认运行时容器。
var Runtime runtime.Runtime = runtime.NewConfig()
