package middleware

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

type realIPKey struct{}

// RealIP extracts the client IP from X-Forwarded-For when r.RemoteAddr is inside trustedCIDRs.
// It ignores X-Real-IP, walks X-Forwarded-For right-to-left for the first untrusted IP,
// and falls back to the leftmost valid entry when all hops are trusted.
func RealIP(trustedCIDRs []netip.Prefix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clientIP := extractClientIP(r.RemoteAddr, r.Header.Get("X-Forwarded-For"), trustedCIDRs)
			ctx := context.WithValue(r.Context(), realIPKey{}, clientIP)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// GetRealIP returns the extracted client IP stored in ctx, or an empty string.
func GetRealIP(ctx context.Context) string {
	ip, _ := ctx.Value(realIPKey{}).(string)
	return ip
}

func extractClientIP(remoteAddr, xff string, trustedCIDRs []netip.Prefix) string {
	peerAddr, ok := parseAddr(remoteAddr)
	if !ok {
		return remoteAddr
	}
	if !isTrusted(peerAddr, trustedCIDRs) || strings.TrimSpace(xff) == "" {
		return peerAddr.String()
	}

	parts := strings.Split(xff, ",")
	var leftmostValid *netip.Addr

	for i := len(parts) - 1; i >= 0; i-- {
		addr, valid := parseAddr(parts[i])
		if !valid {
			continue
		}
		a := addr
		leftmostValid = &a
		if !isTrusted(addr, trustedCIDRs) {
			return addr.String()
		}
	}

	if leftmostValid != nil {
		return leftmostValid.String()
	}
	return peerAddr.String()
}

func parseAddr(raw string) (netip.Addr, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return netip.Addr{}, false
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		s = host
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

func isTrusted(addr netip.Addr, trustedCIDRs []netip.Prefix) bool {
	unmapped := addr.Unmap()
	for _, prefix := range trustedCIDRs {
		if prefix.Contains(unmapped) {
			return true
		}
	}
	return false
}
