package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"syscall"
	"testing"

	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

func TestRecovery(t *testing.T) {
	newEngine := func(handler gin.HandlerFunc) (*gin.Engine, *observer.ObservedLogs) {
		core, logs := observer.New(zap.DebugLevel)
		engine := gin.New()
		engine.Use(middleware.Recovery(zap.New(core)), middleware.RequestID())
		engine.GET("/test", handler)
		return engine, logs
	}

	t.Run("returns 500 and logs the stack and request ID", func(t *testing.T) {
		engine, logs := newEngine(func(_ *gin.Context) { panic("something broke for Bearer sekret") })
		w := httptest.NewRecorder()

		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/test", nil))

		assert.Equal(t, http.StatusInternalServerError, w.Code)
		apiErr := decodeError(t, w)
		assert.Equal(t, "INTERNAL_ERROR", apiErr.Code)
		assert.NotEmpty(t, apiErr.Message)
		assert.NotContains(t, apiErr.Message, "something broke")
		require.NotEmpty(t, apiErr.RequestID)

		require.Equal(t, 1, logs.Len())
		entry := logs.All()[0]
		assert.Equal(t, zapcore.ErrorLevel, entry.Level)
		fields := entry.ContextMap()
		assert.Equal(t, apiErr.RequestID, fields["requestId"])
		assert.Equal(t, "something broke for Bearer [REDACTED]", fields["panic"])
		assert.Contains(t, fields["stack"], "recovery_test.go", "the stack shows the panicking frame")
	})

	t.Run("does not corrupt a response already started", func(t *testing.T) {
		engine, logs := newEngine(func(c *gin.Context) {
			c.Header("Content-Type", "text/event-stream")
			c.String(http.StatusOK, "event: line\n\n")
			panic("mid-stream")
		})
		w := httptest.NewRecorder()

		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/test", nil))

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Equal(t, "event: line\n\n", w.Body.String())
		assert.Equal(t, 1, logs.Len())
	})

	t.Run("broken connection logs a warning without a stack", func(t *testing.T) {
		engine, logs := newEngine(func(_ *gin.Context) { panic(syscall.EPIPE) })
		w := httptest.NewRecorder()

		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/test", nil))

		assert.Empty(t, w.Body.String())
		require.Equal(t, 1, logs.Len())
		assert.Equal(t, zapcore.WarnLevel, logs.All()[0].Level)
		assert.NotContains(t, logs.All()[0].ContextMap(), "stack")
	})

	t.Run("passes through when handler does not panic", func(t *testing.T) {
		engine, logs := newEngine(func(c *gin.Context) { c.Status(http.StatusOK) })
		w := httptest.NewRecorder()

		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/test", nil))

		assert.Equal(t, http.StatusOK, w.Code)
		assert.Zero(t, logs.Len())
	})
}
