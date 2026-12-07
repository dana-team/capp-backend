package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"syscall"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// Recovery returns a Gin middleware that catches panics in downstream
// handlers, logs them with the request ID and the stack of the panicking
// goroutine, and answers 500 with the standard error envelope. Without it a
// panic in a handler brings down the whole server.
//
// A panic unwinds past the logging middleware before that one writes its
// line, so this log entry is the only record of the request.
func Recovery(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			// Room for the stack added below.
			fields := make([]zap.Field, 0, 5)
			fields = append(fields,
				zap.String("requestId", requestID(c)),
				zap.String("method", c.Request.Method),
				zap.String("path", c.Request.URL.Path),
				zap.String("panic", redactSecrets(fmt.Sprint(rec))),
			)

			// A client that went away is not a server bug: no stack, and
			// nothing can be written to the connection.
			if err, ok := rec.(error); ok && brokenConnection(err) {
				logger.Warn("client connection broken", fields...)
				_ = c.Error(err)
				c.Abort()
				return
			}

			// Called from the deferred function while the panic is in
			// progress, so the stack still holds the panicking frames.
			logger.Error("panic recovered", append(fields, zap.Stack("stack"))...)
			if c.Writer.Written() {
				// A streaming handler (SSE) already sent its headers; a JSON
				// body now would corrupt the stream.
				c.Abort()
				return
			}
			apierrors.Respond(c, apierrors.NewInternal(fmt.Errorf("panic: %v", rec)))
		}()
		c.Next()
	}
}

// brokenConnection reports whether err means the client connection is gone.
func brokenConnection(err error) bool {
	return errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, http.ErrAbortHandler)
}
