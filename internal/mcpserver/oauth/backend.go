package oauth

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Backend auth modes, as GET /api/v1/auth/mode reports them.
const (
	modeOpenShift = "openshift"
	modeLDAP      = "ldap"
)

// tokenPair mirrors capp-backend's auth.TokenPair. It is declared here
// because capp-mcp must not import the server's auth package.
type tokenPair struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// errRejected means capp-backend refused the credentials, code or refresh
// token (401), as opposed to being unreachable or failing.
var errRejected = errors.New("rejected by capp-backend")

// errUnsupported means capp-backend answered 501 (for example whoami in
// passthrough mode).
var errUnsupported = errors.New("not supported by capp-backend")

// backend calls capp-backend's unauthenticated auth routes.
type backend struct {
	baseURL string
	http    *http.Client
}

func newBackend(baseURL string, insecure bool) *backend {
	tr := &http.Transport{}
	if def, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = def.Clone()
	}
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // operator opt-in, same as tool calls
	}
	return &backend{
		baseURL: strings.TrimRight(baseURL, "/"),
		http: &http.Client{
			Transport: tr,
			Timeout:   20 * time.Second,
			// The auth routes never redirect; following one could send a
			// password or token somewhere else.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// call sends one request. clientIP, when set, is the one address (see
// Server.clientIP) forwarded in X-Forwarded-For so the backend's per-IP rate
// limit counts the user, not capp-mcp. It never carries the caller's own
// X-Forwarded-For header.
func (b *backend) call(ctx context.Context, method, path, bearer, clientIP string, body, out any) error {
	var rd io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, b.baseURL+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if clientIP != "" {
		req.Header.Set("X-Forwarded-For", clientIP)
	}
	resp, err := b.http.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return errRejected
	case resp.StatusCode == http.StatusNotImplemented:
		return errUnsupported
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		// The body is the backend's sanitized error; keep only the status.
		return fmt.Errorf("%s %s: status %d", method, path, resp.StatusCode)
	}
	if out == nil {
		return nil
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out); err != nil {
		return fmt.Errorf("%s %s: decoding response: %w", method, path, err)
	}
	return nil
}

func (b *backend) mode(ctx context.Context) (string, error) {
	var out struct {
		Mode string `json:"mode"`
	}
	if err := b.call(ctx, http.MethodGet, "/api/v1/auth/mode", "", "", nil, &out); err != nil {
		return "", err
	}
	return out.Mode, nil
}

func (b *backend) passwordLogin(ctx context.Context, clientIP, username, password string) (tokenPair, error) {
	var out tokenPair
	body := map[string]string{"username": username, "password": password}
	err := b.call(ctx, http.MethodPost, "/api/v1/auth/login", "", clientIP, body, &out)
	return out, err
}

func (b *backend) openshiftAuthorize(ctx context.Context, redirectURI string) (authorizeURL, state string, err error) {
	var out struct {
		AuthorizeURL string `json:"authorizeUrl"`
		State        string `json:"state"`
	}
	path := "/api/v1/auth/openshift/authorize?redirect_uri=" + url.QueryEscape(redirectURI)
	if err := b.call(ctx, http.MethodGet, path, "", "", nil, &out); err != nil {
		return "", "", err
	}
	return out.AuthorizeURL, out.State, nil
}

func (b *backend) openshiftCallback(ctx context.Context, clientIP, code, state, redirectURI string) (tokenPair, error) {
	var out tokenPair
	body := map[string]string{paramCode: code, "state": state, "redirectUri": redirectURI}
	err := b.call(ctx, http.MethodPost, "/api/v1/auth/openshift/callback", "", clientIP, body, &out)
	return out, err
}

func (b *backend) refresh(ctx context.Context, clientIP, refreshToken string) (tokenPair, error) {
	var out tokenPair
	body := map[string]string{"refreshToken": refreshToken}
	err := b.call(ctx, http.MethodPost, "/api/v1/auth/refresh", "", clientIP, body, &out)
	return out, err
}

// whoami checks a bearer token. It returns errRejected for a token the
// backend refuses.
func (b *backend) whoami(ctx context.Context, token string) error {
	return b.call(ctx, http.MethodGet, "/api/v1/auth/whoami", token, "", nil, nil)
}
