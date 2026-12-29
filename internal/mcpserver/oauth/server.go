// Package oauth makes capp-mcp an OAuth 2.1 authorization server for MCP
// clients such as Claude Desktop, so a user can connect by signing in through
// the browser instead of supplying a bearer token.
//
// capp-mcp does not mint tokens of its own. It brokers the login to
// capp-backend, chosen by the backend's GET /api/v1/auth/mode:
//
//   - openshift: the browser goes to the OpenShift login through the
//     backend's /auth/openshift/authorize and /callback routes, with
//     capp-mcp's /oauth/callback as the redirect URI (which must be listed in
//     the backend's auth.openshift.additionalRedirectUris).
//   - ldap: capp-mcp shows a username and password page and checks it with
//     the backend's POST /auth/login.
//
// Either way the client ends up with the backend's own access token, so
// backend RBAC, whoami and audit are unchanged. Every piece of state (client
// registrations, pending logins, codes, refresh tokens) is sealed with a key
// shared by all replicas; see sealer.
package oauth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"
)

// Lifetimes of sealed values.
const (
	pendingTTL = 10 * time.Minute // from /authorize to the end of the login
	codeTTL    = time.Minute      // authorization code
)

// Sealing purposes; a value sealed for one is never accepted as another.
const (
	purposeClient   = "client"
	purposePending  = "pending"
	purposeCallback = "callback"
	purposeCode     = "authorization-code"
	purposeRefresh  = "refresh"
)

const callbackCookie = "capp_mcp_oauth"

// OAuth protocol values used in more than one place.
const (
	paramCode         = "code"
	grantAuthCode     = "authorization_code"
	grantRefreshToken = "refresh_token"
	authMethodNone    = "none"
)

// DefaultRedirectURIs are the callbacks of Claude's hosted clients and of
// Claude Desktop, which takes its plugins' logins on claude://. Loopback http
// callbacks (any port, as RFC 8252 allows for native apps) are always
// accepted in addition.
var DefaultRedirectURIs = []string{
	"https://claude.ai/api/mcp/auth_callback",
	"https://claude.com/api/mcp/auth_callback",
	"claude://claude.ai/mcp-auth-callback/sdk",
}

// Config configures the authorization server.
type Config struct {
	// PublicURL is capp-mcp's external base URL (https://capp-mcp.example.com),
	// the issuer and the base of every endpoint it advertises.
	PublicURL string
	// Key is the 32-byte AES key that seals all OAuth state. Every replica
	// must have the same key; changing it signs every client out.
	Key []byte
	// RedirectURIs are the exact non-loopback redirect URIs a client may
	// register: https, or a native app's own scheme. A client that can register any URI could send a user's login
	// to itself, so this is an allow-list.
	RedirectURIs []string
	// BackendURL and Insecure are capp-backend's address, as for tool calls.
	BackendURL string
	Insecure   bool
	// TrustedProxies are the CIDRs (or addresses) of the proxies in front of
	// capp-mcp, such as the router and the Knative activator, whose
	// X-Forwarded-For entries are believed. Loopback is always trusted. See
	// clientIP.
	TrustedProxies []string
	Logger         *slog.Logger
}

// Server is the authorization server and the bearer check for /mcp.
type Server struct {
	issuer       string
	redirectURIs []string
	sealer       *sealer
	backend      *backend
	verifier     *verifier
	// trustedProxies, with loopback, are the hops clientIP believes.
	trustedProxies []netip.Prefix
	log            *slog.Logger
}

// New validates cfg and builds the server.
func New(cfg Config) (*Server, error) {
	u, err := url.Parse(cfg.PublicURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && !isLoopbackHost(u.Hostname())) {
		return nil, fmt.Errorf("public URL %q must be an absolute https URL", cfg.PublicURL)
	}
	if u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("public URL %q must have no path, query or fragment", cfg.PublicURL)
	}
	for _, r := range cfg.RedirectURIs {
		ru, err := url.Parse(r)
		if err != nil || ru.Scheme == "" || ru.Scheme == "http" || ru.Host == "" || ru.Fragment != "" {
			return nil, fmt.Errorf("redirect URI %q must be an absolute https or app-scheme (claude://...) URL without a fragment", r)
		}
	}
	trusted, err := parseTrustedProxies(cfg.TrustedProxies)
	if err != nil {
		return nil, err
	}
	s, err := newSealer(cfg.Key)
	if err != nil {
		return nil, err
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	be := newBackend(cfg.BackendURL, cfg.Insecure)
	return &Server{
		issuer:         strings.TrimRight(cfg.PublicURL, "/"),
		redirectURIs:   cfg.RedirectURIs,
		sealer:         s,
		backend:        be,
		verifier:       newVerifier(be),
		trustedProxies: trusted,
		log:            logger,
	}, nil
}

// Register mounts the metadata and OAuth endpoints on mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", s.protectedResource)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", s.authServerMetadata)
	mux.HandleFunc("POST /oauth/register", s.register)
	mux.HandleFunc("GET /oauth/authorize", s.authorize)
	mux.HandleFunc("POST /oauth/login", s.login)
	mux.HandleFunc("GET /oauth/callback", s.callback)
	mux.HandleFunc("POST /oauth/token", s.token)
}

func (s *Server) resource() string    { return s.issuer + "/mcp" }
func (s *Server) callbackURL() string { return s.issuer + "/oauth/callback" }

// ── Metadata ────────────────────────────────────────────────────────────────

func (s *Server) protectedResource(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.resource(),
		"authorization_servers":    []string{s.issuer},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "RCS",
	})
}

func (s *Server) authServerMetadata(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                         s.issuer,
		"authorization_endpoint":                         s.issuer + "/oauth/authorize",
		"token_endpoint":                                 s.issuer + "/oauth/token",
		"registration_endpoint":                          s.issuer + "/oauth/register",
		"response_types_supported":                       []string{paramCode},
		"grant_types_supported":                          []string{grantAuthCode, grantRefreshToken},
		"code_challenge_methods_supported":               []string{"S256"},
		"token_endpoint_auth_methods_supported":          []string{authMethodNone},
		"authorization_response_iss_parameter_supported": true,
	})
}

// ── Dynamic client registration (RFC 7591) ──────────────────────────────────

// client is what a client ID carries. Registration is stateless: the client
// ID is the sealed registration.
type client struct {
	RedirectURIs []string `json:"r"`
	Name         string   `json:"n,omitempty"`
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	var req struct {
		RedirectURIs            []string `json:"redirect_uris"`
		ClientName              string   `json:"client_name"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "request body is not valid JSON")
		return
	}
	if req.TokenEndpointAuthMethod != "" && req.TokenEndpointAuthMethod != authMethodNone {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "only public clients (token_endpoint_auth_method none) are supported")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "between 1 and 10 redirect_uris are required")
		return
	}
	for _, uri := range req.RedirectURIs {
		if !s.redirectAllowed(uri) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", fmt.Sprintf("redirect URI %q is not allowed by this server", uri))
			return
		}
	}
	name := req.ClientName
	if len(name) > 100 {
		name = name[:100]
	}
	id, err := s.sealer.seal(purposeClient, client{RedirectURIs: req.RedirectURIs, Name: name}, 0)
	if err != nil {
		s.serverError(w, "seal client", err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  id,
		"client_id_issued_at":        time.Now().Unix(),
		"client_name":                name,
		"redirect_uris":              req.RedirectURIs,
		"token_endpoint_auth_method": authMethodNone,
		"grant_types":                []string{grantAuthCode, grantRefreshToken},
		"response_types":             []string{paramCode},
	})
}

// redirectAllowed accepts an exact allow-listed URI or a loopback http one.
func (s *Server) redirectAllowed(uri string) bool {
	u, err := url.Parse(uri)
	if err != nil || u.Fragment != "" || u.Host == "" {
		return false
	}
	if u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
		return true
	}
	return slices.Contains(s.redirectURIs, uri)
}

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ── Authorization ───────────────────────────────────────────────────────────

// pending is one login in progress: what the client asked for.
type pending struct {
	ClientID      string `json:"c"`
	RedirectURI   string `json:"r"`
	CodeChallenge string `json:"p"`
	State         string `json:"s,omitempty"`
}

// callbackState is the OpenShift leg of a login, kept in a cookie between
// the redirect to OpenShift and its return.
type callbackState struct {
	Pending      pending `json:"p"`
	BackendState string  `json:"s"`
}

func (s *Server) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	clientID, redirectURI := q.Get("client_id"), q.Get("redirect_uri")

	var c client
	if clientID == "" || s.sealer.open(purposeClient, clientID, &c) != nil {
		s.errorPage(w, http.StatusBadRequest, "This app is not registered with RCS. Remove the RCS connector or plugin and add it again.")
		return
	}
	if redirectURI == "" && len(c.RedirectURIs) == 1 {
		redirectURI = c.RedirectURIs[0]
	}
	// Until the redirect URI is known to be the client's, errors go to the
	// browser, never to the URI.
	if !slices.Contains(c.RedirectURIs, redirectURI) || !s.redirectAllowed(redirectURI) {
		s.errorPage(w, http.StatusBadRequest, "The app sent an unknown return address. Remove the RCS connector or plugin and add it again.")
		return
	}
	p := pending{ClientID: clientID, RedirectURI: redirectURI, CodeChallenge: q.Get("code_challenge"), State: q.Get("state")}
	if q.Get("response_type") != paramCode {
		s.redirectError(w, r, p, "unsupported_response_type", "only response_type=code is supported")
		return
	}
	if q.Get("code_challenge_method") != "S256" || len(p.CodeChallenge) < 43 || len(p.CodeChallenge) > 128 {
		s.redirectError(w, r, p, "invalid_request", "PKCE with code_challenge_method S256 is required")
		return
	}

	mode, err := s.backend.mode(r.Context())
	if err != nil {
		s.log.Error("oauth authorize: reading backend auth mode", "error", err)
		s.errorPage(w, http.StatusBadGateway, "RCS is not reachable right now. Try again in a minute.")
		return
	}
	switch mode {
	case modeLDAP:
		sealed, err := s.sealer.seal(purposePending, p, pendingTTL)
		if err != nil {
			s.serverError(w, "seal pending login", err)
			return
		}
		s.loginPage(w, http.StatusOK, loginView{Request: sealed})
	case modeOpenShift:
		authorizeURL, backendState, err := s.backend.openshiftAuthorize(r.Context(), s.callbackURL())
		if err != nil {
			s.log.Error("oauth authorize: starting OpenShift login", "error", err)
			s.errorPage(w, http.StatusBadGateway, "The OpenShift login could not be started. An administrator must add "+s.callbackURL()+" to the backend's auth.openshift.additionalRedirectUris.")
			return
		}
		sealed, err := s.sealer.seal(purposeCallback, callbackState{Pending: p, BackendState: backendState}, pendingTTL)
		if err != nil {
			s.serverError(w, "seal callback state", err)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     callbackCookie,
			Value:    sealed,
			Path:     "/oauth/callback",
			MaxAge:   int(pendingTTL.Seconds()),
			HttpOnly: true,
			Secure:   strings.HasPrefix(s.issuer, "https://"),
			// Lax: the browser comes back from OpenShift with a top-level GET.
			SameSite: http.SameSiteLaxMode,
		})
		http.Redirect(w, r, authorizeURL, http.StatusFound)
	default:
		s.errorPage(w, http.StatusBadRequest, fmt.Sprintf("RCS runs in %q authentication mode, which has no browser login. Connect with a token instead (cappctl mcp-headers).", mode))
	}
}

// login handles the LDAP form.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		s.errorPage(w, http.StatusBadRequest, "The login form could not be read.")
		return
	}
	request := r.PostForm.Get("request")
	var p pending
	if s.sealer.open(purposePending, request, &p) != nil {
		s.errorPage(w, http.StatusBadRequest, "This login page has expired. Go back to Claude and connect again.")
		return
	}
	username, password := strings.TrimSpace(r.PostForm.Get("username")), r.PostForm.Get("password")
	if username == "" || password == "" {
		s.loginPage(w, http.StatusBadRequest, loginView{Request: request, Username: username, Error: "Enter your username and password."})
		return
	}
	pair, err := s.backend.passwordLogin(r.Context(), s.clientIP(r), username, password)
	switch {
	case errors.Is(err, errRejected):
		s.loginPage(w, http.StatusUnauthorized, loginView{Request: request, Username: username, Error: "Wrong username or password."})
		return
	case err != nil:
		// Never log the password; the backend error carries only a status.
		s.log.Error("oauth login: backend password login failed", "error", err)
		s.loginPage(w, http.StatusBadGateway, loginView{Request: request, Username: username, Error: "The directory is not reachable right now. Try again in a minute."})
		return
	}
	s.finish(w, r, p, pair, http.StatusSeeOther)
}

// callback is where OpenShift sends the browser back.
func (s *Server) callback(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(callbackCookie)
	var cs callbackState
	if err != nil || s.sealer.open(purposeCallback, cookie.Value, &cs) != nil {
		s.errorPage(w, http.StatusBadRequest, "This login has expired. Go back to Claude and connect again.")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: callbackCookie, Path: "/oauth/callback", MaxAge: -1, HttpOnly: true})
	q := r.URL.Query()
	if subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(cs.BackendState)) != 1 {
		s.errorPage(w, http.StatusBadRequest, "This login does not match the one that was started. Go back to Claude and connect again.")
		return
	}
	if e := q.Get("error"); e != "" {
		s.redirectError(w, r, cs.Pending, "access_denied", "the OpenShift login was not completed")
		return
	}
	pair, err := s.backend.openshiftCallback(r.Context(), s.clientIP(r), q.Get(paramCode), cs.BackendState, s.callbackURL())
	if err != nil {
		s.log.Error("oauth callback: OpenShift code exchange failed", "error", err)
		s.redirectError(w, r, cs.Pending, "access_denied", "the OpenShift login could not be completed")
		return
	}
	s.finish(w, r, cs.Pending, pair, http.StatusFound)
}

// grant is what an authorization code carries.
type grant struct {
	ClientID      string    `json:"c"`
	RedirectURI   string    `json:"r"`
	CodeChallenge string    `json:"p"`
	Pair          tokenPair `json:"t"`
}

// finish issues the authorization code and sends the browser to the client.
func (s *Server) finish(w http.ResponseWriter, r *http.Request, p pending, pair tokenPair, status int) {
	code, err := s.sealer.seal(purposeCode, grant{
		ClientID: p.ClientID, RedirectURI: p.RedirectURI, CodeChallenge: p.CodeChallenge, Pair: pair,
	}, codeTTL)
	if err != nil {
		s.serverError(w, "seal code", err)
		return
	}
	params := url.Values{paramCode: {code}, "iss": {s.issuer}}
	if p.State != "" {
		params.Set("state", p.State)
	}
	http.Redirect(w, r, withQuery(p.RedirectURI, params), status)
}

func (s *Server) redirectError(w http.ResponseWriter, r *http.Request, p pending, code, desc string) {
	params := url.Values{"error": {code}, "error_description": {desc}, "iss": {s.issuer}}
	if p.State != "" {
		params.Set("state", p.State)
	}
	http.Redirect(w, r, withQuery(p.RedirectURI, params), http.StatusFound)
}

func withQuery(base string, params url.Values) string {
	u, _ := url.Parse(base) // validated at registration
	q := u.Query()
	maps.Copy(q, params)
	u.RawQuery = q.Encode()
	return u.String()
}

// ── Token endpoint ──────────────────────────────────────────────────────────

// refreshGrant is what a refresh token carries: the backend's refresh token,
// bound to the client it was issued to.
type refreshGrant struct {
	ClientID string `json:"c"`
	Refresh  string `json:"t"`
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", "form body expected")
		return
	}
	f := r.PostForm
	switch f.Get("grant_type") {
	case grantAuthCode:
		var g grant
		if s.sealer.open(purposeCode, f.Get(paramCode), &g) != nil {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code is invalid or expired")
			return
		}
		if f.Get("client_id") != g.ClientID || f.Get("redirect_uri") != g.RedirectURI {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was issued to another client or redirect URI")
			return
		}
		sum := sha256.Sum256([]byte(f.Get("code_verifier")))
		if subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(g.CodeChallenge)) != 1 {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "code_verifier does not match")
			return
		}
		s.writeTokens(w, g.ClientID, g.Pair)
	case grantRefreshToken:
		var rg refreshGrant
		if s.sealer.open(purposeRefresh, f.Get(grantRefreshToken), &rg) != nil || f.Get("client_id") != rg.ClientID {
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the refresh token is invalid")
			return
		}
		pair, err := s.backend.refresh(r.Context(), s.clientIP(r), rg.Refresh)
		switch {
		case errors.Is(err, errRejected), errors.Is(err, errUnsupported):
			oauthError(w, http.StatusBadRequest, "invalid_grant", "the session has ended; log in again")
			return
		case err != nil:
			s.log.Error("oauth token: backend refresh failed", "error", err)
			oauthError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "RCS is not reachable right now")
			return
		}
		if pair.RefreshToken == "" {
			pair.RefreshToken = rg.Refresh
		}
		s.writeTokens(w, rg.ClientID, pair)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "grant_type must be authorization_code or refresh_token")
	}
}

func (s *Server) writeTokens(w http.ResponseWriter, clientID string, pair tokenPair) {
	out := map[string]any{"access_token": pair.AccessToken, "token_type": "Bearer"}
	if !pair.ExpiresAt.IsZero() {
		out["expires_in"] = max(int64(time.Until(pair.ExpiresAt).Seconds()), 1)
	}
	// LDAP issues no refresh token: the client logs in again on expiry, after
	// the lifetime configured in the backend (auth.ldap token lifetime).
	if pair.RefreshToken != "" {
		rt, err := s.sealer.seal(purposeRefresh, refreshGrant{ClientID: clientID, Refresh: pair.RefreshToken}, 0)
		if err != nil {
			s.serverError(w, "seal refresh token", err)
			return
		}
		out[grantRefreshToken] = rt
	}
	writeJSON(w, http.StatusOK, out)
}

// ── Helpers ─────────────────────────────────────────────────────────────────

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

func (s *Server) serverError(w http.ResponseWriter, what string, err error) {
	s.log.Error("oauth: "+what, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}
