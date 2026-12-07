package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
)

func TestRequestID(t *testing.T) {
	cases := []struct {
		name     string
		incoming string
		keep     bool
	}{
		{name: "generated when absent", incoming: "", keep: false},
		{name: "kept when valid", incoming: "edge-01:7f8e.a_b-c", keep: true},
		{name: "replaced when it could forge a log line", incoming: "abc\nlevel=error", keep: false},
		{name: "replaced when too long", incoming: strings.Repeat("a", 129), keep: false},
		{name: "kept at the length limit", incoming: strings.Repeat("a", 128), keep: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			_, engine := gin.CreateTestContext(w)
			engine.Use(middleware.RequestID())
			engine.GET("/x", func(c *gin.Context) { c.Status(http.StatusOK) })

			req := httptest.NewRequest(http.MethodGet, "/x", nil)
			if tc.incoming != "" {
				req.Header.Set(apierrors.RequestIDHeader, tc.incoming)
			}
			engine.ServeHTTP(w, req)

			seen := w.Header().Get(apierrors.RequestIDHeader)
			if tc.keep {
				assert.Equal(t, tc.incoming, seen)
				return
			}
			_, err := uuid.Parse(seen)
			assert.NoError(t, err, "a generated ID is a UUID")
		})
	}
}
