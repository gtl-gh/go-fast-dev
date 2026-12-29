package web

import (
	"net/netip"
	"testing"
)

func FuzzResolveClientIPAndPageSize(f *testing.F) {
	f.Add("10.0.0.1:8080", "1.2.3.4, unknown, 10.0.0.2", "5.6.7.8", `{"pageSize":10}`)
	f.Add("[::1]:1234", "fd00::1, 2001:db8::1", "", `{"nested":{"limit":"999"}}`)

	prefixes := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("fc00::/7")}
	f.Fuzz(func(t *testing.T, remote, xff, xri, jsonBody string) {
		_ = ResolveClientIP(remote, xff, xri, prefixes)
		_, _, _ = inspectJSONPageSize([]byte(jsonBody), 50, PageSizeReject)
	})
}
