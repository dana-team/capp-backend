package testutil

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

// FakePrometheus records the path and form values of each request it receives.
type FakePrometheus struct {
	*httptest.Server
	mu       sync.Mutex
	requests []url.Values
	paths    []string
}

// NewFakePrometheus starts a server that records each request and answers it
// with handler.
func NewFakePrometheus(t *testing.T, handler http.HandlerFunc) *FakePrometheus {
	t.Helper()
	fp := &FakePrometheus{}
	fp.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		fp.mu.Lock()
		fp.requests = append(fp.requests, r.Form)
		fp.paths = append(fp.paths, r.URL.Path)
		fp.mu.Unlock()
		handler(w, r)
	}))
	t.Cleanup(fp.Close)
	return fp
}

// RespondJSON returns a handler that answers every request with body.
func RespondJSON(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}
}

// Calls returns how many requests the server received.
func (fp *FakePrometheus) Calls() int {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return len(fp.requests)
}

// Requests returns the form values of every request.
func (fp *FakePrometheus) Requests() []url.Values {
	fp.mu.Lock()
	defer fp.mu.Unlock()
	return append([]url.Values(nil), fp.requests...)
}

// Last returns the path and form values of the latest request.
func (fp *FakePrometheus) Last(t *testing.T) (string, url.Values) {
	t.Helper()
	fp.mu.Lock()
	defer fp.mu.Unlock()
	require.NotEmpty(t, fp.requests, "prometheus was not called")
	return fp.paths[len(fp.paths)-1], fp.requests[len(fp.requests)-1]
}
