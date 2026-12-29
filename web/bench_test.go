package web

import (
	"net/netip"
	"testing"
)

func BenchmarkResolveClientIP(b *testing.B) {
	prefixes := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.16.0.0/12"),
	}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = ResolveClientIP("10.1.2.3:8080", "203.0.113.10, 172.16.0.5, 10.0.0.1", "", prefixes)
	}
}
