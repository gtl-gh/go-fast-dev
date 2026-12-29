package web

import (
	"net"
	"net/netip"
	"strings"

	"github.com/gin-gonic/gin"
)

const clientIPCtxKey = "go_fast_dev_client_ip"

// TrustedProxyClientIP 解析并缓存经可信代理白名单验证后的真实客户端 IP。
// 仅当 RemoteAddr 命中 trustedPrefixes 时，才从右向左跳过可信段读取 X-Forwarded-For；
// 全程基于 net/netip，零 DNS 阻塞，原生覆盖 IPv6 ULA（fc00::/7）。
func TrustedProxyClientIP(trustedPrefixes []netip.Prefix) gin.HandlerFunc {
	return func(c *gin.Context) {
		ip := ResolveClientIP(c.Request.RemoteAddr, c.GetHeader("X-Forwarded-For"), c.GetHeader("X-Real-IP"), trustedPrefixes)
		c.Set(clientIPCtxKey, ip)
		c.Next()
	}
}

// ClientIP 返回当前请求已解析的可信客户端 IP；若未挂中间件则回退 RemoteAddr 主机部分。
func ClientIP(c *gin.Context) string {
	if c == nil {
		return ""
	}
	if v, ok := c.Get(clientIPCtxKey); ok {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	return extractRemoteIP(c.Request.RemoteAddr)
}

// ResolveClientIP 按严格右向左规则解析客户端 IP。
func ResolveClientIP(remoteAddr, xff, xRealIP string, trustedPrefixes []netip.Prefix) string {
	remote := extractRemoteIP(remoteAddr)
	remoteParsed, remoteOK := parseCleanIP(remote)
	if !remoteOK || len(trustedPrefixes) == 0 || !isTrusted(remoteParsed, trustedPrefixes) {
		if remoteOK {
			return remoteParsed.String()
		}
		return remote
	}

	// 从右向左跳过可信代理跳点，取首个通过 netip.ParseAddr 验证的合法 IP，防客户端伪造左端头绕过限流。
	if xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			addr, ok := parseCleanIP(parts[i])
			if !ok {
				continue
			}
			if isTrusted(addr, trustedPrefixes) {
				continue
			}
			return addr.String()
		}
	}

	if xRealIP != "" {
		if addr, ok := parseCleanIP(xRealIP); ok && !isTrusted(addr, trustedPrefixes) {
			return addr.String()
		}
	}
	return remoteParsed.String()
}

// ParseTrustedPrefixes 将 CIDR 或单 IP 字符串列表解析为 netip.Prefix 切片。
func ParseTrustedPrefixes(raw []string) ([]netip.Prefix, error) {
	cfg := Config{TrustedProxies: raw}
	cfg.SetDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg.parsedTrustedProxies, nil
}

// IsInternalIP 判断地址是否属于内网/回环/链路本地/IPv6 ULA（fc00::/7）。
func IsInternalIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified() {
		return true
	}
	// 显式覆盖 RFC 4193 IPv6 ULA fc00::/7。
	ula := netip.MustParsePrefix("fc00::/7")
	return ula.Contains(addr)
}

func extractRemoteIP(remoteAddr string) string {
	remoteAddr = strings.TrimSpace(remoteAddr)
	if host, _, err := net.SplitHostPort(remoteAddr); err == nil {
		return host
	}
	return remoteAddr
}

func parseCleanIP(raw string) (netip.Addr, bool) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.EqualFold(s, "unknown") {
		return netip.Addr{}, false
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func isTrusted(addr netip.Addr, prefixes []netip.Prefix) bool {
	for _, pfx := range prefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}
