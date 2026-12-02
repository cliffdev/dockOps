package api

import (
	"net"
	"net/http"
	"strings"
)

// trustedProxies is the package-level trust list populated by NewRouter from
// Deps.TrustedProxies. clientIP reads it to decide whether X-Forwarded-For is
// honored.
var trustedProxies []*net.IPNet

// parseTrustedProxies parses a comma-separated list of CIDR ranges into a
// slice of *net.IPNet. Invalid entries are skipped; an empty or unset value
// yields an empty slice (trust no proxy — always use RemoteAddr).
func parseTrustedProxies(s string) []*net.IPNet {
	var out []*net.IPNet
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		// bare IP → /32 or /128
		if !strings.Contains(part, "/") {
			ip := net.ParseIP(part)
			if ip == nil {
				continue
			}
			if ip.To4() != nil {
				part += "/32"
			} else {
				part += "/128"
			}
		}
		_, n, err := net.ParseCIDR(part)
		if err != nil {
			continue
		}
		out = append(out, n)
	}
	return out
}

// realClientIP determines the client's IP address. When the request comes
// through a trusted proxy chain, X-Forwarded-For is read from right to left,
// skipping addresses that belong to a trusted proxy, and the first non-trusted
// address is returned. If XFF is absent or no trusted proxy is configured, the
// connection's RemoteAddr is used.
func realClientIP(r *http.Request, trusted []*net.IPNet) string {
	if len(trusted) == 0 {
		return hostFromRemoteAddr(r.RemoteAddr)
	}
	xff := r.Header.Get("X-Forwarded-For")
	if xff == "" {
		return hostFromRemoteAddr(r.RemoteAddr)
	}
	ips := strings.Split(xff, ",")
	for i := len(ips) - 1; i >= 0; i-- {
		ipStr := strings.TrimSpace(ips[i])
		ip := net.ParseIP(ipStr)
		if ip == nil {
			continue
		}
		trustedHop := false
		for _, n := range trusted {
			if n.Contains(ip) {
				trustedHop = true
				break
			}
		}
		if !trustedHop {
			return ipStr
		}
	}
	// all hops were trusted — fall back to the direct peer
	return hostFromRemoteAddr(r.RemoteAddr)
}

// hostFromRemoteAddr strips the port from a host:port RemoteAddr. IPv6
// literals arrive bracketed ("[::1]:443"); the brackets must be removed —
// PostgreSQL's inet column rejects them (SQLSTATE 22P02).
func hostFromRemoteAddr(addr string) string {
	if idx := strings.LastIndex(addr, ":"); idx >= 0 {
		host := addr[:idx]
		if len(host) > 1 && strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
			return host[1 : len(host)-1]
		}
		return host
	}
	return addr
}
