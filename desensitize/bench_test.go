package desensitize

import (
	"context"
	"testing"
)

func BenchmarkProcessNoTagFastPath(b *testing.B) {
	d := NewDefault()
	dto := &plainDTO{ID: 1, Title: "fast", Count: 9}
	ctx := context.Background()
	_ = d.Process(ctx, dto)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = d.Process(ctx, dto)
	}
}
