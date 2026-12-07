package middleware

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactSecrets(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"bearer":         {"Authorization: Bearer abc.def-ghi", "Authorization: Bearer [REDACTED]"},
		"basic":          {"basic dXNlcjpwYXNz", "basic [REDACTED]"},
		"jwt":            {"token eyJhbGciOi.eyJzdWIiOi.c2lnbmF0dXJl rejected", "token [REDACTED] rejected"},
		"url user info":  {`clone "https://oauth2:ghp_x@git.example.com/repo"`, `clone "https://[REDACTED]@git.example.com/repo"`},
		"url token only": {"https://ghp_x@git.example.com", "https://[REDACTED]@git.example.com"},
		"query params":   {"/cb?code=1&client_secret=s3&apikey=k&page=2", "/cb?code=1&client_secret=[REDACTED]&apikey=[REDACTED]&page=2"},
		"password pair":  {"bind failed password=hunter2 dn=x", "bind failed password=[REDACTED] dn=x"},
		"private key":    {"key: -----BEGIN PRIVATE KEY-----\nMC4CAQ\n-----END PRIVATE KEY----- done", "key: [REDACTED] done"},
		"plain url kept": {`Get "https://api.c1:6443/apis/rcs.dana.io/v1alpha1": dial tcp: i/o timeout`, `Get "https://api.c1:6443/apis/rcs.dana.io/v1alpha1": dial tcp: i/o timeout`},
		"email kept":     {"user alice@example.com not found", "user alice@example.com not found"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, redactSecrets(tc.in))
		})
	}
}
