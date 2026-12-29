package behavior

import (
	"errors"
	"math"
)

// TrackPoint 表示滑块拖动过程中的单个采样点（坐标与相对时间戳毫秒）。
type TrackPoint struct {
	X int64 `json:"x"`
	Y int64 `json:"y"`
	T int64 `json:"t"`
}

// ErrInvalidTrajectory 表示滑块轨迹疑似自动化脚本（点数不足、时长过短或零方差匀速直线）。
var ErrInvalidTrajectory = errors.New("behavior: invalid slide trajectory")

// ValidateTrajectory 校验采样点数、总时长与相邻采样点水平速度方差。
func ValidateTrajectory(points []TrackPoint, minPts int, minDurMs int64, minVariance float64) error {
	if minPts < 3 {
		minPts = 6
	}
	if len(points) < minPts {
		return ErrInvalidTrajectory
	}
	dur := points[len(points)-1].T - points[0].T
	if dur < minDurMs {
		return ErrInvalidTrajectory
	}

	velocities := make([]float64, 0, len(points)-1)
	for i := 1; i < len(points); i++ {
		dt := points[i].T - points[i-1].T
		if dt <= 0 {
			continue
		}
		vx := float64(points[i].X-points[i-1].X) / float64(dt)
		velocities = append(velocities, vx)
	}
	if len(velocities) < 2 {
		return ErrInvalidTrajectory
	}

	mean := 0.0
	for _, v := range velocities {
		mean += v
	}
	mean /= float64(len(velocities))

	variance := 0.0
	for _, v := range velocities {
		d := v - mean
		variance += d * d
	}
	variance /= float64(len(velocities))

	// 真实人类拖动必有加速-微调-减速过程，零方差匀速直线直接判定为脚本。
	if math.IsNaN(variance) || variance < minVariance {
		return ErrInvalidTrajectory
	}
	return nil
}
