package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	claudeCallback  = "https://claude.ai/api/mcp/auth_callback"
	desktopCallback = "claude://claude.ai/mcp-auth-callback/sdk"
	verifierString  = "dBjftJeZ4CVP-mJ92ZbD3E5jT6pXbBf7v3Xo1Yq2Zb0abcdefghij"
)

func challenge(v string) string {
	sum := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// fakeBackend is a capp-backend with the auth routes capp-mcp calls.
type fakeBackend struct {
	mode         string
	refreshToken string
	whoamiCalls  atomic.Int32
	lastXFF      atomic.Value
	*httptest.Server
}

func newFakeBackend(t *testing.T, mode string) *fakeBackend {
	fb := &fakeBackend{mode: mode, refreshToken: "backend-refresh"}
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	pair := func(access string) map[string]any {
		return map[string]any{"accessToken": access, "refreshToken": fb.refreshTokenFor(), "expiresAt": time.Now().Add(time.Hour)}
	}
	mux.HandleFunc("GET /api/v1/auth/mode", func(w http.ResponseWriter, _ *http.Request) { reply(w, map[string]string{"mode": fb.mode}) })
	mux.HandleFunc("POST /api/v1/auth/login", func(w http.ResponseWriter, r *http.Request) {
		fb.lastXFF.Store(r.Header.Get("X-Forwarded-For"))
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["username"] != "alice" || body["password"] != "pw" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, map[string]any{"accessToken": "ldap-access", "refreshToken": "", "expiresAt": time.Now().Add(15 * time.Minute)})
	})
	mux.HandleFunc("GET /api/v1/auth/openshift/authorize", func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "https://mcp.example.com/oauth/callback", r.URL.Query().Get("redirect_uri"))
		reply(w, map[string]string{"authorizeUrl": "https://oauth.ocp.example.com/oauth/authorize?x=1", "state": "backend-state"})
	})
	mux.HandleFunc("POST /api/v1/auth/openshift/callback", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		assert.Equal(t, "backend-state", body["state"])
		assert.Equal(t, "https://mcp.example.com/oauth/callback", body["redirectUri"])
		if body["code"] != "ocp-code" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, pair("ocp-access"))
	})
	mux.HandleFunc("POST /api/v1/auth/refresh", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["refreshToken"] != "backend-refresh" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, pair("ocp-access-2"))
	})
	mux.HandleFunc("GET /api/v1/auth/whoami", func(w http.ResponseWriter, r *http.Request) {
		fb.whoamiCalls.Add(1)
		if r.Header.Get("Authorization") != "Bearer good" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		reply(w, map[string]string{"username": "alice"})
	})
	fb.Server = httptest.NewServer(mux)
	t.Cleanup(fb.Close)
	return fb
}

func (fb *fakeBackend) refreshTokenFor() string { return fb.refreshToken }

func newTestServer(t *testing.T, fb *fakeBackend) *httptest.Server {
	t.Helper()
	s, err := New(Config{
		PublicURL:    "https://mcp.example.com",
		Key:          make([]byte, 32),
		RedirectURIs: DefaultRedirectURIs,
		BackendURL:   fb.URL,
	})
	require.NoError(t, err)
	mux := http.NewServeMux()
	s.Register(mux)
	mux.Handle("/mcp", s.RequireToken(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})))
	ts := httptest.NewServer(mux)
	t.Cleanup(ts.Close)
	return ts
}

var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func registerClient(t *testing.T, ts *httptest.Server, redirect string) (string, int) {
	t.Helper()
	body := `{"redirect_uris":["` + redirect + `"],"client_name":"Claude","token_endpoint_auth_method":"none"}`
	resp, err := http.Post(ts.URL+"/oauth/register", "application/json", strings.NewReader(body))
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	id, _ := out["client_id"].(string)
	return id, resp.StatusCode
}

func authorizeURL(ts *httptest.Server, clientID, redirect string) string {
	q := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirect},
		"code_challenge": {challenge(verifierString)}, "code_challenge_method": {"S256"}, "state": {"claude-state"},
	}
	return ts.URL + "/oauth/authorize?" + q.Encode()
}

func exchange(t *testing.T, ts *httptest.Server, form url.Values) (map[string]any, int) {
	t.Helper()
	resp, err := http.PostForm(ts.URL+"/oauth/token", form)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var out map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&out))
	return out, resp.StatusCode
}

func codeFrom(t *testing.T, resp *http.Response, callback string) string {
	t.Helper()
	loc, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, callback, loc.Scheme+"://"+loc.Host+loc.Path)
	assert.Equal(t, "claude-state", loc.Query().Get("state"))
	assert.Equal(t, "https://mcp.example.com", loc.Query().Get("iss"))
	code := loc.Query().Get("code")
	require.NotEmpty(t, code, loc.String())
	return code
}

func TestMetadata(t *testing.T) {
	ts := newTestServer(t, newFakeBackend(t, modeLDAP))
	resp, err := http.Get(ts.URL + "/.well-known/oauth-protected-resource/mcp")
	require.NoError(t, err)
	var prm map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&prm))
	_ = resp.Body.Close()
	assert.Equal(t, "https://mcp.example.com/mcp", prm["resource"])
	assert.Equal(t, []any{"https://mcp.example.com"}, prm["authorization_servers"])

	resp, err = http.Get(ts.URL + "/.well-known/oauth-authorization-server")
	require.NoError(t, err)
	var asm map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&asm))
	_ = resp.Body.Close()
	assert.Equal(t, "https://mcp.example.com/oauth/token", asm["token_endpoint"])
	assert.Equal(t, []any{"S256"}, asm["code_challenge_methods_supported"])
}

func TestRegisterRedirectAllowList(t *testing.T) {
	ts := newTestServer(t, newFakeBackend(t, modeLDAP))
	for uri, want := range map[string]int{
		claudeCallback:                           http.StatusCreated,
		desktopCallback:                          http.StatusCreated,
		"claude://claude.ai/other":               http.StatusBadRequest,
		"evil://claude.ai/mcp-auth-callback/sdk": http.StatusBadRequest,
		"http://localhost:33418/callback":        http.StatusCreated,
		"http://127.0.0.1:5000/cb":               http.StatusCreated,
		"https://evil.example.com/cb":            http.StatusBadRequest,
		"http://claude.ai/api/mcp/auth_callback": http.StatusBadRequest,
	} {
		_, got := registerClient(t, ts, uri)
		assert.Equal(t, want, got, uri)
	}
}

func TestLDAPLoginFlow(t *testing.T) {
	fb := newFakeBackend(t, modeLDAP)
	ts := newTestServer(t, fb)
	clientID, _ := registerClient(t, ts, claudeCallback)

	resp, err := http.Get(authorizeURL(ts, clientID, claudeCallback))
	require.NoError(t, err)
	page := readBody(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode, page)
	assert.Contains(t, resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'")
	request := hiddenField(t, page)

	// Wrong password: the form comes back with an error, nothing is issued.
	resp, err = noRedirect.PostForm(ts.URL+"/oauth/login", url.Values{"request": {request}, "username": {"alice"}, "password": {"nope"}})
	require.NoError(t, err)
	page = readBody(t, resp)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Contains(t, page, "Wrong username or password")
	assert.NotContains(t, page, "nope", "the password must never be echoed back")

	resp, err = noRedirect.PostForm(ts.URL+"/oauth/login", url.Values{"request": {request}, "username": {"alice"}, "password": {"pw"}})
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	code := codeFrom(t, resp, claudeCallback)
	assert.Equal(t, "127.0.0.1", fb.lastXFF.Load(), "one address, the user's, is forwarded for the backend rate limit")

	// A wrong verifier fails; the right one gets the backend's token and,
	// for LDAP, no refresh token.
	_, status := exchange(t, ts, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {claudeCallback}, "code_verifier": {"wrong-verifier-wrong-verifier-wrong-verifier-1"}})
	assert.Equal(t, http.StatusBadRequest, status)
	out, status := exchange(t, ts, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {claudeCallback}, "code_verifier": {verifierString}})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "ldap-access", out["access_token"])
	assert.Equal(t, "Bearer", out["token_type"])
	assert.NotContains(t, out, "refresh_token")
	assert.InDelta(t, 900, out["expires_in"], 5)
}

// Claude Desktop's plugin runtime registers a claude:// callback, so the
// browser must be sent back to that scheme.
func TestDesktopCallbackLoginFlow(t *testing.T) {
	ts := newTestServer(t, newFakeBackend(t, modeLDAP))
	clientID, status := registerClient(t, ts, desktopCallback)
	require.Equal(t, http.StatusCreated, status)

	resp, err := http.Get(authorizeURL(ts, clientID, desktopCallback))
	require.NoError(t, err)
	page := readBody(t, resp)
	require.Equal(t, http.StatusOK, resp.StatusCode, page)

	resp, err = noRedirect.PostForm(ts.URL+"/oauth/login", url.Values{"request": {hiddenField(t, page)}, "username": {"alice"}, "password": {"pw"}})
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	code := codeFrom(t, resp, desktopCallback)

	out, status := exchange(t, ts, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {desktopCallback}, "code_verifier": {verifierString}})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "ldap-access", out["access_token"])
}

func TestOpenShiftLoginFlowAndRefresh(t *testing.T) {
	fb := newFakeBackend(t, modeOpenShift)
	ts := newTestServer(t, fb)
	clientID, _ := registerClient(t, ts, claudeCallback)

	resp, err := noRedirect.Get(authorizeURL(ts, clientID, claudeCallback))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	assert.True(t, strings.HasPrefix(resp.Header.Get("Location"), "https://oauth.ocp.example.com/"))
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == callbackCookie {
			cookie = c
		}
	}
	require.NotNil(t, cookie)
	assert.True(t, cookie.HttpOnly)

	callback := func(state string, withCookie bool) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, ts.URL+"/oauth/callback?code=ocp-code&state="+state, nil)
		if withCookie {
			req.AddCookie(cookie)
		}
		resp, err := noRedirect.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp
	}
	assert.Equal(t, http.StatusBadRequest, callback("backend-state", false).StatusCode, "no cookie: not the browser that started")
	assert.Equal(t, http.StatusBadRequest, callback("other-state", true).StatusCode, "state must match")

	resp = callback("backend-state", true)
	require.Equal(t, http.StatusFound, resp.StatusCode)
	code := codeFrom(t, resp, claudeCallback)

	out, status := exchange(t, ts, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {claudeCallback}, "code_verifier": {verifierString}})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "ocp-access", out["access_token"])
	rt, _ := out["refresh_token"].(string)
	require.NotEmpty(t, rt)
	assert.NotEqual(t, "backend-refresh", rt, "the backend refresh token is sealed, not handed out")

	// Refresh is bound to the client.
	otherID, _ := registerClient(t, ts, claudeCallback)
	_, status = exchange(t, ts, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {otherID}})
	assert.Equal(t, http.StatusBadRequest, status)
	out, status = exchange(t, ts, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {rt}, "client_id": {clientID}})
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "ocp-access-2", out["access_token"])
}

func TestAuthorizeRejects(t *testing.T) {
	fb := newFakeBackend(t, modeLDAP)
	ts := newTestServer(t, fb)
	clientID, _ := registerClient(t, ts, claudeCallback)

	// Unknown client or a redirect URI the client did not register: an
	// error page, never a redirect.
	for _, u := range []string{
		authorizeURL(ts, "forged", claudeCallback),
		authorizeURL(ts, clientID, "https://claude.com/api/mcp/auth_callback"),
	} {
		resp, err := noRedirect.Get(u)
		require.NoError(t, err)
		_ = resp.Body.Close()
		assert.Equal(t, http.StatusBadRequest, resp.StatusCode, u)
		assert.Empty(t, resp.Header.Get("Location"))
	}

	// No PKCE: the error goes back to the client.
	q := url.Values{"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {claudeCallback}, "state": {"claude-state"}}
	resp, err := noRedirect.Get(ts.URL + "/oauth/authorize?" + q.Encode())
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusFound, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("Location"), "error=invalid_request")

	// Passthrough has no browser login.
	fb.mode = "passthrough"
	resp, err = noRedirect.Get(authorizeURL(ts, clientID, claudeCallback))
	require.NoError(t, err)
	assert.Contains(t, readBody(t, resp), "passthrough")
}

func TestSealedValuesAreNotInterchangeable(t *testing.T) {
	ts := newTestServer(t, newFakeBackend(t, modeLDAP))
	clientID, _ := registerClient(t, ts, claudeCallback)
	// A client ID is a sealed value too; it must not pass as a code.
	_, status := exchange(t, ts, url.Values{"grant_type": {"authorization_code"}, "code": {clientID}, "client_id": {clientID}, "redirect_uri": {claudeCallback}, "code_verifier": {verifierString}})
	assert.Equal(t, http.StatusBadRequest, status)
}

func TestSealerExpiryAndKey(t *testing.T) {
	s, err := newSealer(make([]byte, 32))
	require.NoError(t, err)
	now := time.Unix(1_000_000, 0)
	s.now = func() time.Time { return now }
	v, err := s.seal("p", "x", time.Minute)
	require.NoError(t, err)
	var out string
	require.NoError(t, s.open("p", v, &out))
	assert.Equal(t, "x", out)
	require.Error(t, s.open("q", v, &out), "other purpose")
	now = now.Add(time.Minute)
	require.Error(t, s.open("p", v, &out), "expired")

	other, err := newSealer(append(make([]byte, 31), 1))
	require.NoError(t, err)
	other.now = s.now
	v, _ = s.seal("p", "x", 0)
	require.Error(t, other.open("p", v, &out), "other key")

	_, err = newSealer(make([]byte, 16))
	assert.Error(t, err)
}

func TestRequireToken(t *testing.T) {
	fb := newFakeBackend(t, modeLDAP)
	ts := newTestServer(t, fb)
	call := func(token string) *http.Response {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		_ = resp.Body.Close()
		return resp
	}
	resp := call("")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Equal(t, `Bearer resource_metadata="https://mcp.example.com/.well-known/oauth-protected-resource/mcp"`, resp.Header.Get("WWW-Authenticate"))

	resp = call("expired")
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
	assert.Contains(t, resp.Header.Get("WWW-Authenticate"), `error="invalid_token"`)

	assert.Equal(t, http.StatusOK, call("good").StatusCode)
	assert.Equal(t, http.StatusOK, call("good").StatusCode)
	assert.Equal(t, int32(2), fb.whoamiCalls.Load(), "a verified token is cached")
}

func TestNewValidates(t *testing.T) {
	base := Config{PublicURL: "https://mcp.example.com", Key: make([]byte, 32), BackendURL: "http://b"}
	for name, mutate := range map[string]func(*Config){
		"http public URL":              func(c *Config) { c.PublicURL = "http://mcp.example.com" },
		"public URL path":              func(c *Config) { c.PublicURL = "https://mcp.example.com/x" },
		"short key":                    func(c *Config) { c.Key = make([]byte, 8) },
		"http redirect URI":            func(c *Config) { c.RedirectURIs = []string{"http://claude.ai/cb"} },
		"relative redirect URI":        func(c *Config) { c.RedirectURIs = []string{"/cb"} },
		"redirect URI without a host":  func(c *Config) { c.RedirectURIs = []string{"claude:/cb"} },
		"redirect URI with a fragment": func(c *Config) { c.RedirectURIs = []string{"claude://claude.ai/cb#x"} },
	} {
		cfg := base
		mutate(&cfg)
		_, err := New(cfg)
		require.Error(t, err, name)
	}
	_, err := New(base)
	require.NoError(t, err)
	base.RedirectURIs = []string{desktopCallback}
	_, err = New(base)
	assert.NoError(t, err, "a private-use scheme is a valid native app callback")
}

func readBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return string(data)
}

func hiddenField(t *testing.T, page string) string {
	t.Helper()
	const marker = `name="request" value="`
	i := strings.Index(page, marker)
	require.GreaterOrEqual(t, i, 0, page)
	value, _, _ := strings.Cut(page[i+len(marker):], `"`)
	return value
}
