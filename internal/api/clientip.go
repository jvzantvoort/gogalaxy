package api

import (
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
)

// clientIP sets RemoteAddr to the address of the client for requests that
// arrive through a trusted proxy. X-Forwarded-For is read from the right:
// everything before the last untrusted address can be made up by the client.
func clientIP(trusted []netip.Prefix) func(http.Handler) http.Handler {
	isTrusted := func(ip netip.Addr) bool {
		return slices.ContainsFunc(trusted, func(p netip.Prefix) bool { return p.Contains(ip) })
	}
	return func(next http.Handler) http.Handler {
		if len(trusted) == 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, _, _ := net.SplitHostPort(r.RemoteAddr)
			ip, err := netip.ParseAddr(host)
			if err != nil || !isTrusted(ip.Unmap()) {
				next.ServeHTTP(w, r)
				return
			}
			hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
			for _, hop := range slices.Backward(hops) {
				ip, err := netip.ParseAddr(strings.TrimSpace(hop))
				if err != nil {
					break
				}
				r.RemoteAddr = ip.Unmap().String()
				if !isTrusted(ip.Unmap()) {
					break
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}
