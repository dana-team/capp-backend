package main

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestServePlugin(t *testing.T) {
	for _, tc := range []struct {
		name      string
		publicURL string
		oauthOn   bool
		want      int
		warns     bool
	}{
		{"public URL and OAuth", "https://mcp.example.com", true, http.StatusOK, false},
		// The plugin has no token: without the OAuth challenge on /mcp a
		// user could install it and never sign in.
		{"public URL without OAuth", "https://mcp.example.com", false, http.StatusNotFound, true},
		{"no public URL", "", false, http.StatusNotFound, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			mux := http.NewServeMux()
			require.NoError(t, servePlugin(mux, tc.publicURL, tc.oauthOn, slog.New(slog.NewTextHandler(&logs, nil))))
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/plugin.zip", nil))
			assert.Equal(t, tc.want, w.Code)
			assert.Equal(t, tc.warns, bytes.Contains(logs.Bytes(), []byte("--oauth-key")))
		})
	}
}
