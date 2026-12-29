package behavior

import (
	"errors"
	"image"
	"time"

	"github.com/wenlng/go-captcha/v2/slide"
)

// Config 定义滑块行为验证配置。
type Config struct {
	Prefix        string              `yaml:"prefix" json:"prefix"`
	TTL           time.Duration       `yaml:"ttl" json:"ttl"`
	TolerancePX   int64               `yaml:"tolerance_px" json:"tolerance_px"`
	MinElapsedMs  int64               `yaml:"min_elapsed_ms" json:"min_elapsed_ms"`
	MaxAttempts   int64               `yaml:"max_attempts" json:"max_attempts"`
	MinTrackPts   int                 `yaml:"min_track_pts" json:"min_track_pts"`
	MinVariance   float64             `yaml:"min_variance" json:"min_variance"`
	MinTrackDurMs int64               `yaml:"min_track_dur_ms" json:"min_track_dur_ms"`
	Backgrounds   []image.Image       `yaml:"-" json:"-"` // 可选自定义背景图库（空则使用内置渐变底图）
	GraphImages   []*slide.GraphImage `yaml:"-" json:"-"` // 可选自定义拼图模板（空则使用内置模板）
}

// SetDefaults 填充安全默认值（默认耗时下限 250ms，容差 5px，错 3 次作废）。
func (c *Config) SetDefaults() {
	if c.Prefix == "" {
		c.Prefix = "bcap"
	}
	if c.TTL <= 0 {
		c.TTL = 120 * time.Second
	}
	if c.TolerancePX <= 0 {
		c.TolerancePX = 5
	}
	if c.MinElapsedMs <= 0 {
		c.MinElapsedMs = 250
	}
	if c.MaxAttempts <= 0 {
		c.MaxAttempts = 3
	}
	if c.MinTrackPts <= 0 {
		c.MinTrackPts = 6
	}
	if c.MinVariance <= 0 {
		c.MinVariance = 1e-4
	}
	if c.MinTrackDurMs <= 0 {
		c.MinTrackDurMs = 150
	}
}

// Validate 校验配置有效性。
func (c *Config) Validate() error {
	if c.TTL <= 0 || c.TolerancePX < 1 || c.MinElapsedMs < 0 || c.MaxAttempts < 1 {
		return errors.New("behavior: invalid captcha config")
	}
	if c.MinTrackPts < 3 {
		return errors.New("behavior: min_track_pts must be >= 3")
	}
	return nil
}
