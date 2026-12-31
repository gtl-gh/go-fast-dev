// Package service 提供 Service 层通用基类。
package service

import (
	"fmt"

	"gorm.io/gorm"

	"github.com/gtl-gh/go-fast-dev/core/logger"
	"github.com/gtl-gh/go-fast-dev/core/storage"
)

// Service 是业务 Service 层通用基类（非并发安全，按请求实例化）。
type Service struct {
	Orm   *gorm.DB
	Msg   string
	MsgID string
	Log   *logger.Helper
	Error error
	Cache storage.AdapterCache
}

// AddError 累加并返回错误。
func (s *Service) AddError(err error) error {
	if s.Error == nil {
		s.Error = err
	} else if err != nil {
		s.Error = fmt.Errorf("%v; %w", s.Error, err)
	}
	return s.Error
}
