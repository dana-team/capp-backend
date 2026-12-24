package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

func TestCliDownloads(t *testing.T) {
	gin.SetMode(gin.TestMode)
	checksum := strings.Repeat("a", 64)
	artifacts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.2.3/cappctl-sha256sums":
			_, _ = fmt.Fprintf(w, "%s  cappctl-linux-amd64\n%s  cappctl-windows-amd64.exe\n", checksum, checksum)
		case "/v1.2.5/cappctl-sha256sums":
			_, _ = fmt.Fprintf(w, "%s  cappctl-linux-amd64\n%s  cappctl-windows-amd64.exe\n", checksum, checksum)
		case "/v1.2.6/cappctl-sha256sums":
			_, _ = fmt.Fprintf(w, "%s  cappctl-linux-amd64\n", checksum)
		case "/v1.2.7/cappctl-sha256sums":
			_, _ = fmt.Fprintf(w, "%s  cappctl-linux-amd64\n%s  cappctl-windows-amd64.exe\n", strings.Repeat("z", 64), checksum)
		case "/v1.2.6/cappctl-linux-amd64":
			w.WriteHeader(http.StatusOK)
		case "/v1.2.3/cappctl-linux-amd64", "/v1.2.3/cappctl-windows-amd64.exe":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer artifacts.Close()

	for _, tc := range []struct {
		name, version, base string
		status, count       int
	}{
		{"configured", "v1.2.3", artifacts.URL, http.StatusOK, 2},
		{"disabled", "v1.2.3", "", http.StatusOK, 0},
		{"development", "dev", artifacts.URL, http.StatusOK, 0},
		{"missing release", "v1.2.4", artifacts.URL, http.StatusServiceUnavailable, 0},
		{"missing binary", "v1.2.5", artifacts.URL, http.StatusServiceUnavailable, 0},
		{"unreachable", "v1.2.3", "http://127.0.0.1:1", http.StatusServiceUnavailable, 0},
		{"insecure URL", "v1.2.3", "http://example.com", http.StatusServiceUnavailable, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.GET("/api/v1/cli/downloads", cliDownloadsWithTransport(tc.version, tc.base, artifacts.Client().Transport, zap.NewNop()))
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/cli/downloads", nil))
			require.Equal(t, tc.status, response.Code)
			if tc.status != http.StatusOK {
				return
			}
			var body struct {
				Version   string        `json:"version"`
				Downloads []cliDownload `json:"downloads"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			require.Equal(t, tc.version, body.Version)
			require.NotNil(t, body.Downloads)
			require.Len(t, body.Downloads, tc.count)
			if tc.count > 0 {
				require.Equal(t, []cliDownload{
					{OS: "linux", Arch: "amd64", URL: artifacts.URL + "/v1.2.3/cappctl-linux-amd64", SHA256: checksum},
					{OS: "windows", Arch: "amd64", URL: artifacts.URL + "/v1.2.3/cappctl-windows-amd64.exe", SHA256: checksum},
				}, body.Downloads)
			}
		})
	}
}

func TestCliDownloadsRejectsMissingOrMalformedChecksums(t *testing.T) {
	gin.SetMode(gin.TestMode)
	checksum := strings.Repeat("a", 64)
	artifacts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1.2.6/cappctl-sha256sums":
			_, _ = fmt.Fprintf(w, "%s  cappctl-linux-amd64\n", checksum)
		case "/v1.2.7/cappctl-sha256sums":
			_, _ = fmt.Fprintf(w, "%s  cappctl-linux-amd64\n%s  cappctl-windows-amd64.exe\n", strings.Repeat("z", 64), checksum)
		case "/v1.2.6/cappctl-linux-amd64":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected artifact request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer artifacts.Close()

	for _, version := range []string{"v1.2.6", "v1.2.7"} {
		t.Run(version, func(t *testing.T) {
			router := gin.New()
			router.GET("/api/v1/cli/downloads", cliDownloadsWithTransport(version, artifacts.URL, artifacts.Client().Transport, zap.NewNop()))
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/cli/downloads", nil))
			require.Equal(t, http.StatusServiceUnavailable, response.Code)
		})
	}
}

func TestCliDownloadsRejectsInsecureRedirect(t *testing.T) {
	insecure := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("insecure redirect was followed")
	}))
	defer insecure.Close()
	artifacts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, insecure.URL, http.StatusFound)
	}))
	defer artifacts.Close()
	router := gin.New()
	router.GET("/api/v1/cli/downloads", cliDownloadsWithTransport("v1.2.3", artifacts.URL, artifacts.Client().Transport, zap.NewNop()))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/cli/downloads", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Errorf("cliDownloads redirect: status = %d, want %d", response.Code, http.StatusServiceUnavailable)
	}
}

func TestCliDownloadsLogsUpstreamFailure(t *testing.T) {
	artifacts := httptest.NewTLSServer(http.NotFoundHandler())
	defer artifacts.Close()
	core, logs := observer.New(zap.WarnLevel)
	router := gin.New()
	router.GET("/api/v1/cli/downloads", cliDownloadsWithTransport("v1.2.3", artifacts.URL, artifacts.Client().Transport, zap.New(core)))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v1/cli/downloads", nil))
	require.Equal(t, http.StatusServiceUnavailable, response.Code)
	require.JSONEq(t, `{"error":"CLI downloads unavailable"}`, response.Body.String())
	require.Len(t, logs.All(), 1)
	require.Equal(t, "fetch checksums", logs.All()[0].ContextMap()["stage"])
	require.EqualValues(t, http.StatusNotFound, logs.All()[0].ContextMap()["status"])
}
