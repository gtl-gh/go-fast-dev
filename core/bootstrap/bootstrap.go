// Package bootstrap 提供统一配置启动入口，确保资源回调完成后触发 AfterResource 生命周期阶段。
package bootstrap

import (
	"github.com/gtl-gh/go-fast-dev/core/config"
	"github.com/gtl-gh/go-fast-dev/core/config/source"
	"github.com/gtl-gh/go-fast-dev/core/runtime"
	"github.com/gtl-gh/go-fast-dev/core/sdk"
)

// SetupConfig 加载配置并在全部回调执行完毕后触发 runtime.AfterResource。
func SetupConfig(s source.Source, fs ...func()) {
	callbacks := make([]func(), 0, len(fs)+1)
	callbacks = append(callbacks, fs...)
	callbacks = append(callbacks, func() {
		sdk.Runtime.RunPhase(runtime.AfterResource)
	})
	config.Setup(s, callbacks...)
}
