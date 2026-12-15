package oauth

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// parseTrustedProxies turns CIDRs or bare addresses into prefixes.
func parseTrustedProxies(list []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(list))
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if p, err := netip.ParsePrefix(s); err == nil {
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("trusted proxy %q is not an IP address or CIDR", s)
		}
		out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
	}
	return out, nil
}

func (s *Server) trusted(a netip.Addr) bool {
	if a.IsLoopback() {
		// The Knative queue-proxy sidecar forwards from 127.0.0.1.
		return true
	}
	for _, p := range s.trustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// clientIP is the single address capp-mcp sends to capp-backend in
// X-Forwarded-For, so the backend's per-IP rate limit counts the user and not
// capp-mcp. The caller controls the start of the X-Forwarded-For chain, so it
// is read from the right: starting at the peer, each hop that is a trusted
// proxy (loopback or --trusted-proxies) passes on to the address it reported,
// and the first untrusted one is the client. Forwarding the caller's own
// header, as before, let a caller pick a new address on every login attempt.
func (s *Server) clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return ""
	}
	peer = peer.Unmap()
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		hops = append(hops, strings.Split(v, ",")...)
	}
	current := peer
	for i := len(hops) - 1; i >= 0 && s.trusted(current); i-- {
		next, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			// A trusted proxy never writes garbage, so the caller did: stop
			// at the last hop we could trust.
			break
		}
		current = next.Unmap()
	}
	return current.String()
}
