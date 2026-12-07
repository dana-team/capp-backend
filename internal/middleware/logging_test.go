package middleware_test

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"syscall"
	"testing"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// TestLogging_ErrorFields covers what a failed request logs: the full cause
// of any APIError (not only an allowlisted few), with credentials redacted,
// and nothing of a cause marked sensitive.
func TestLogging_ErrorFields(t *testing.T) {
	cases := []struct {
		name       string
		err        error
		wantCode   string
		wantCause  string
		wantType   string
		mustNotLog []string
	}{
		{
			name:      "internal error cause and its type chain are logged",
			err:       apierrors.NewInternal(fmt.Errorf("get capp: %w", &url.Error{Op: "Get", URL: "https://api.c1", Err: &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}})),
			wantCode:  apierrors.CodeInternal,
			wantCause: `get capp: Get "https://api.c1": dial: connection refused`,
			wantType:  "*url.Error > *net.OpError > syscall.Errno",
		},
		{
			name:       "the cause goes through redaction",
			err:        apierrors.NewInternal(errors.New("review failed: Bearer sekret-token")),
			wantCode:   apierrors.CodeInternal,
			wantCause:  "review failed: Bearer [REDACTED]",
			mustNotLog: []string{"sekret-token"},
		},
		{
			name:       "sensitive cause is withheld",
			err:        apierrors.NewInternalSensitive(errors.New("LDAP Result Code 49: 80090308: LdapErr: DSID-0C09044E, data 52e")),
			wantCode:   apierrors.CodeInternal,
			wantCause:  "withheld (sensitive)",
			wantType:   "*errors.errorString",
			mustNotLog: []string{"LdapErr", "52e"},
		},
		{
			name:     "plain error passed to Respond is logged as is",
			err:      errors.New("list capps: the server is currently unable to handle the request"),
			wantType: "*errors.errorString",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			_, engine := gin.CreateTestContext(w)
			core, logs := observer.New(zap.DebugLevel)
			engine.Use(middleware.Logging(zap.New(core)))
			engine.GET("/x", func(c *gin.Context) { apierrors.Respond(c, tc.err) })

			engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

			require.Equal(t, 1, logs.Len())
			fields := logs.All()[0].ContextMap()
			if tc.wantCode != "" {
				assert.Equal(t, tc.wantCode, fields["errorCode"])
			}
			switch {
			case tc.wantCause != "":
				assert.Equal(t, tc.wantCause, fields["errorCause"])
				assert.Equal(t, "[INTERNAL_ERROR] internal server error", fields["error"],
					"the error field shows the client message, not the cause")
			case tc.wantCode == "":
				assert.NotContains(t, fields, "errorCause")
				assert.Equal(t, tc.err.Error(), fields["error"])
			}
			if tc.wantType != "" {
				assert.Equal(t, tc.wantType, fields["errorType"])
			}
			all := fmt.Sprint(fields)
			for _, secret := range tc.mustNotLog {
				assert.NotContains(t, all, secret)
			}
		})
	}
}

// TestLogging_RequestIDMatchesEnvelope checks that the ID a client gets in
// an error response is the one on the log line.
func TestLogging_RequestIDMatchesEnvelope(t *testing.T) {
	w := httptest.NewRecorder()
	_, engine := gin.CreateTestContext(w)
	core, logs := observer.New(zap.DebugLevel)
	engine.Use(middleware.RequestID(), middleware.Logging(zap.New(core)))
	engine.GET("/x", func(c *gin.Context) { apierrors.Respond(c, apierrors.NewInternal(errors.New("boom"))) })

	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))

	apiErr := decodeError(t, w)
	require.NotEmpty(t, apiErr.RequestID)
	require.Equal(t, 1, logs.Len())
	assert.Equal(t, apiErr.RequestID, logs.All()[0].ContextMap()["requestId"])
}

func TestLogging_RedactsPath(t *testing.T) {
	w := httptest.NewRecorder()
	_, engine := gin.CreateTestContext(w)
	core, logs := observer.New(zap.DebugLevel)
	engine.Use(middleware.Logging(zap.New(core)))
	engine.GET("/x", func(c *gin.Context) { c.Status(http.StatusOK) })

	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x?access_token=abc123&page=2", nil))

	require.Equal(t, 1, logs.Len())
	assert.Equal(t, "/x?access_token=[REDACTED]&page=2", logs.All()[0].ContextMap()["path"])
}
