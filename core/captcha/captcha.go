// Package captcha 提供基于 base64Captcha 与 AdapterCache 的图形验证码生成与校验。
package captcha

import (
	"image/color"
	"sync"

	"github.com/mojocn/base64Captcha"

	"github.com/gtl-gh/go-fast-dev/core/storage"
)

// SetStore 替换默认验证码存储后端。
func SetStore(s base64Captcha.Store) {
	base64Captcha.DefaultMemStore = s
}

var (
	stringDriverOnce sync.Once
	stringDriver     *base64Captcha.DriverString
	digitDriverOnce  sync.Once
	digitDriver      *base64Captcha.DriverDigit
)

// DriverStringFunc 生成字符型图形验证码。
func DriverStringFunc() (id, b64s, answer string, err error) {
	stringDriverOnce.Do(func() {
		stringDriver = base64Captcha.NewDriverString(
			46, 140, 2, 2, 4,
			"234567890abcdefghjkmnpqrstuvwxyz",
			&color.RGBA{R: 240, G: 240, B: 246, A: 246},
			nil,
			[]string{"wqy-microhei.ttc"},
		).ConvertFonts()
	})
	return base64Captcha.NewCaptcha(stringDriver, base64Captcha.DefaultMemStore).Generate()
}

// DriverDigitFunc 生成数字型图形验证码。
func DriverDigitFunc() (id, b64s, answer string, err error) {
	digitDriverOnce.Do(func() {
		digitDriver = base64Captcha.NewDriverDigit(80, 240, 4, 0.7, 80)
	})
	return base64Captcha.NewCaptcha(digitDriver, base64Captcha.DefaultMemStore).Generate()
}

// Verify 校验图形验证码。
func Verify(id, code string, clear bool) bool {
	return base64Captcha.DefaultMemStore.Verify(id, code, clear)
}

type cacheStore struct {
	cache      storage.AdapterCache
	expiration int
}

// NewCacheStore 基于 storage.AdapterCache 创建 base64Captcha.Store。
func NewCacheStore(cache storage.AdapterCache, expiration int) base64Captcha.Store {
	return &cacheStore{cache: cache, expiration: expiration}
}

func (e *cacheStore) Set(id, value string) error {
	return e.cache.Set(id, value, e.expiration)
}

func (e *cacheStore) Get(id string, clear bool) string {
	v, err := e.cache.Get(id)
	if err != nil {
		return ""
	}
	if clear {
		_ = e.cache.Del(id)
	}
	return v
}

func (e *cacheStore) Verify(id, answer string, clear bool) bool {
	if id == "" || answer == "" {
		return false
	}
	return e.Get(id, clear) == answer
}
