package dbx

import "testing"

func BenchmarkNewUUIDv7(b *testing.B) {
	gen := NewUUIDv7Generator(nil)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = gen.New()
	}
}
