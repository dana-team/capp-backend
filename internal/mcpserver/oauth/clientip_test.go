package oauth

import (
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClientIP(t *testing.T) {
	trusted, err := parseTrustedProxies([]string{"10.128.0.0/14", "192.0.2.7"})
	require.NoError(t, err)
	s := &Server{trustedProxies: trusted}

	for _, tc := range []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct caller, no header", "203.0.113.5:4000", nil, "203.0.113.5"},
		{"direct caller's own header is ignored", "203.0.113.5:4000", []string{"198.51.100.1"}, "203.0.113.5"},
		{"sidecar, router appended the user", "127.0.0.1:9000", []string{"203.0.113.5"}, "203.0.113.5"},
		{"spoofed entries left of the user are ignored", "127.0.0.1:9000", []string{"1.1.1.1, 2.2.2.2, 203.0.113.5"}, "203.0.113.5"},
		{"trusted router and activator are skipped", "127.0.0.1:9000", []string{"6.6.6.6, 203.0.113.5, 192.0.2.7, 10.129.3.4"}, "203.0.113.5"},
		{"untrusted proxy stops the walk", "127.0.0.1:9000", []string{"203.0.113.5, 198.51.100.9"}, "198.51.100.9"},
		{"several headers are one chain", "127.0.0.1:9000", []string{"6.6.6.6", "203.0.113.5, 10.130.0.1"}, "203.0.113.5"},
		{"garbage stops at the last trusted hop", "127.0.0.1:9000", []string{"not-an-ip, 10.130.0.1"}, "10.130.0.1"},
		{"IPv4-mapped IPv6 peer", "[::ffff:203.0.113.5]:4000", []string{"6.6.6.6"}, "203.0.113.5"},
		{"no header behind the sidecar", "127.0.0.1:9000", nil, "127.0.0.1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("POST", "/oauth/login", nil)
			r.RemoteAddr = tc.remote
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			assert.Equal(t, tc.want, s.clientIP(r))
		})
	}
}

func TestParseTrustedProxies(t *testing.T) {
	_, err := parseTrustedProxies([]string{"10.0.0.0/8", " 2001:db8::1 ", ""})
	require.NoError(t, err)
	_, err = parseTrustedProxies([]string{"router"})
	require.Error(t, err)
	_, err = New(Config{PublicURL: "https://mcp.example.com", Key: make([]byte, 32), TrustedProxies: []string{"10.0.0.0/33"}})
	require.Error(t, err, "an invalid trusted proxy fails startup")
}
