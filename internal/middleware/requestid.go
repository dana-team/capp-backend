package middleware

import (
	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// maxRequestIDLength bounds a caller-supplied X-Request-ID.
const maxRequestIDLength = 128

// RequestID returns a Gin middleware that gives every request a correlation
// ID. A caller-supplied X-Request-ID is kept when it is short and made only of
// safe characters, so a proxy or client can trace one call across services;
// anything else is replaced by a random UUID. The ID is set as the
// X-Request-ID response header, which is its only store: the logging and
// recovery middleware read it from there (requestID), and so does
// apierrors.Respond for the "requestId" of every error envelope, so the ID a
// user reports finds the matching server log line.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(apierrors.RequestIDHeader)
		if !validRequestID(id) {
			id = uuid.NewString()
		}
		c.Header(apierrors.RequestIDHeader, id)
		c.Next()
	}
}

// requestID returns the ID that RequestID set on the response, or "" when
// the middleware is not installed.
func requestID(c *gin.Context) string {
	return c.Writer.Header().Get(apierrors.RequestIDHeader)
}

// validRequestID accepts 1–128 characters of [A-Za-z0-9._:-]. The value is
// written to logs and response headers, so anything that could forge a log
// line or a header is refused.
func validRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLength {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '_', r == ':', r == '-':
		default:
			return false
		}
	}
	return true
}
