package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/dana-team/capp-backend/pkg/api/drift"
	"github.com/dana-team/capp-backend/pkg/clientversion"
)

// maxResponseBytes leaves room for the largest answer, the logs of a function:
// 256 KiB for each of up to 20 pods, before JSON escaping.
const maxResponseBytes = 16 << 20

// APIError is returned when the server responds with a structured error body.
type APIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Status  int    `json:"status"`

	// Details is the structured context of some errors.
	Details json.RawMessage `json:"details,omitempty"`
}

// Drift returns the drift an error carries, or nil.
func (e *APIError) Drift() *drift.Drift {
	var details struct {
		Drift *drift.Drift `json:"drift"`
	}
	if len(e.Details) == 0 || json.Unmarshal(e.Details, &details) != nil {
		return nil
	}
	return details.Drift
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s (code: %s)", e.Message, e.Code)
}

type errorEnvelope struct {
	Error APIError `json:"error"`
}

// TokenPair holds an access/refresh token pair returned by login and refresh endpoints.
type TokenPair struct {
	AccessToken  string    `json:"accessToken"`
	RefreshToken string    `json:"refreshToken"`
	ExpiresAt    time.Time `json:"expiresAt"`
}

// Client sends authenticated JSON requests to the capp-backend API.
type Client struct {
	baseURL              string
	token                string
	httpClient           *http.Client
	requireSuccessStatus bool
	userAgent            string
	onWarning            func(string)
}

// New creates a Client targeting baseURL with the given bearer token.
// Set insecure=true to skip TLS certificate verification.
func New(baseURL, token string, insecure bool) *Client {
	transport := http.DefaultTransport
	if insecure {
		if t, ok := http.DefaultTransport.(*http.Transport); ok {
			t = t.Clone()
			if t.TLSClientConfig == nil {
				t.TLSClientConfig = &tls.Config{}
			}
			t.TLSClientConfig.InsecureSkipVerify = true
			transport = t
		} else {
			transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} //nolint:gosec
		}
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		token:      token,
		httpClient: &http.Client{Timeout: 30 * time.Second, Transport: transport},
	}
}

// WithToken returns a shallow copy of the client with a different bearer token.
func (c *Client) WithToken(token string) *Client {
	cp := *c
	cp.token = token
	return &cp
}

// WithTimeout returns a copy whose requests may take up to timeout.
func (c *Client) WithTimeout(timeout time.Duration) *Client {
	cp := *c
	httpClient := *c.httpClient
	httpClient.Timeout = timeout
	cp.httpClient = &httpClient
	return &cp
}

// WithClientVersion returns a copy that identifies itself to the backend as
// app at version (User-Agent "<name>/<version>") and calls onWarning with the
// backend's upgrade warning when the response carries one. The warning is
// reported for error responses too. onWarning may be nil.
func (c *Client) WithClientVersion(app clientversion.Client, version string, onWarning func(string)) *Client {
	cp := *c
	cp.userAgent = app.UserAgent(version)
	cp.onWarning = onWarning
	return &cp
}

// WithoutRedirects returns a copy that requires a 2xx response and rejects
// redirects without changing the original client. Use it for credential
// requests that must not be replayed.
func (c *Client) WithoutRedirects() *Client {
	cp := *c
	cp.requireSuccessStatus = true
	httpClient := *c.httpClient
	httpClient.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return fmt.Errorf("redirects are not allowed for this request")
	}
	cp.httpClient = &httpClient
	return &cp
}

// Get sends a GET to path and decodes the JSON response into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodGet, path, nil, out)
}

// Post sends a POST to path with body as JSON, decoding the response into out.
func (c *Client) Post(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPost, path, body, out)
}

// Put sends a PUT to path with body as JSON, decoding the response into out.
func (c *Client) Put(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPut, path, body, out)
}

// Patch sends a PATCH to path with body as JSON, decoding the response into out.
func (c *Client) Patch(ctx context.Context, path string, body, out any) error {
	return c.do(ctx, http.MethodPatch, path, body, out)
}

// Delete sends a DELETE to path, decoding the response into out (nil to discard it).
func (c *Client) Delete(ctx context.Context, path string, out any) error {
	return c.do(ctx, http.MethodDelete, path, nil, out)
}

func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var bodyReader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshaling request body: %w", err)
		}
		bodyReader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("building request: %w", err)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.userAgent != "" {
		req.Header.Set("User-Agent", c.userAgent)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close() //nolint:errcheck

	if warning := resp.Header.Get(clientversion.WarningHeader); warning != "" && c.onWarning != nil {
		c.onWarning(warning)
	}

	// CheckRedirect is not called for redirects without a Location header.
	// Preserve the structured API error handling below for 4xx/5xx responses.
	if c.requireSuccessStatus && (resp.StatusCode < http.StatusOK ||
		(resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest)) {
		return fmt.Errorf("server returned unexpected HTTP status %d", resp.StatusCode)
	}

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode >= 400 {
		var env errorEnvelope
		if jsonErr := json.Unmarshal(respBody, &env); jsonErr == nil && env.Error.Code != "" {
			return &env.Error
		}
		return fmt.Errorf("server returned %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}

	if out != nil && resp.StatusCode != http.StatusNoContent && len(respBody) > 0 {
		if err := json.Unmarshal(respBody, out); err != nil {
			return fmt.Errorf("decoding response: %w", err)
		}
	}
	return nil
}
