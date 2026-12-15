package oauth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// verifyTTL is how long a token the backend accepted is trusted without
// asking again. A token revoked in this window still reaches the tool,
// where the backend itself refuses it.
const verifyTTL = 30 * time.Second

// maxVerified bounds the cache; it is cleared when full.
const maxVerified = 10000

// verifier checks bearer tokens with capp-backend's whoami, so an expired
// token is answered with HTTP 401 at the MCP layer. A client refreshes or
// logs in again only on that 401; a tool error would not trigger it.
type verifier struct {
	backend *backend
	now     func() time.Time

	mu   sync.Mutex
	seen map[[32]byte]time.Time
}

func newVerifier(b *backend) *verifier {
	return &verifier{backend: b, now: time.Now, seen: map[[32]byte]time.Time{}}
}

// check returns errRejected for a token the backend refuses. Other backend
// failures are returned as is; the caller lets the request through so an
// outage of whoami does not lock everyone out (the tool call still carries
// the token to the backend).
func (v *verifier) check(ctx context.Context, token string) error {
	key := sha256.Sum256([]byte(token))
	now := v.now()
	v.mu.Lock()
	exp, ok := v.seen[key]
	v.mu.Unlock()
	if ok && now.Before(exp) {
		return nil
	}
	err := v.backend.whoami(ctx, token)
	if errors.Is(err, errUnsupported) {
		// whoami is 501 in passthrough mode; nothing to check there.
		err = nil
	}
	if err != nil {
		return err
	}
	v.mu.Lock()
	if len(v.seen) >= maxVerified {
		clear(v.seen)
	}
	v.seen[key] = now.Add(verifyTTL)
	v.mu.Unlock()
	return nil
}

// RequireToken wraps the MCP handler: a request without a bearer token, or
// with one the backend refuses, gets 401 with the WWW-Authenticate challenge
// that points the client at the protected-resource metadata (RFC 9728), which
// starts the OAuth login.
func (s *Server) RequireToken(next http.Handler) http.Handler {
	metadata := s.issuer + "/.well-known/oauth-protected-resource/mcp"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		token = strings.TrimSpace(token)
		if !ok || token == "" {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata=%q`, metadata))
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		err := s.verifier.check(r.Context(), token)
		if errors.Is(err, errRejected) {
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="invalid_token", resource_metadata=%q`, metadata))
			http.Error(w, "invalid or expired token", http.StatusUnauthorized)
			return
		}
		if err != nil {
			s.log.Warn("oauth: token check failed, letting the request through", "error", err)
		}
		next.ServeHTTP(w, r)
	})
}
