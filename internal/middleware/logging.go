package middleware

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

// Logging returns a Gin middleware that emits one structured log entry per
// request after the handler chain completes. Fields included:
//
//   - requestId  — the ID assigned by RequestID (also in the error envelope)
//   - method     — HTTP method
//   - path       — request path (with query string)
//   - status     — HTTP response status code
//   - latency    — handler duration
//   - ip         — client IP address
//   - userAgent  — User-Agent header
//   - cluster    — the cluster name, when the cluster middleware resolved it
//
// When the handler chain recorded errors (apierrors.Respond does), these are
// added:
//
//   - error      — the recorded errors; an APIError shows its client message
//   - errorCode  — the APIError code sent to the client
//   - errorCause — the full cause chain the client never sees
//   - errorType  — the Go types along the cause chain, without plain
//     errors.New/fmt.Errorf wrappers (e.g. "*url.Error > *net.OpError >
//     *os.SyscallError > syscall.Errno"), for filtering by kind of failure
//
// The client response is sanitized; the log is not, because it is the only
// place a failure can be debugged. Credentials are still kept out of it:
// every error string goes through redactSecrets, and the cause of an
// APIError built with apierrors.NewInternalSensitive (identity-provider
// errors) is withheld and only its type is logged.
//
// Log level is determined by the response status:
//   - 5xx → error
//   - 4xx → warn
//   - otherwise → info
func Logging(logger *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()

		c.Next()

		latency := time.Since(start)
		status := c.Writer.Status()

		fields := []zap.Field{
			zap.String("requestId", requestID(c)),
			zap.String("method", c.Request.Method),
			zap.String("path", redactSecrets(c.Request.URL.RequestURI())),
			zap.Int("status", status),
			zap.Duration("latency", latency),
			zap.String("ip", c.ClientIP()),
			zap.String("userAgent", c.Request.UserAgent()),
		}

		// Include the cluster name when it was resolved by the cluster middleware.
		if meta, ok := c.Get(string(ClusterMetaKey)); ok {
			if m, ok := meta.(cluster.ClusterMeta); ok {
				fields = append(fields, zap.String("cluster", m.Name))
			}
		}

		if len(c.Errors) > 0 {
			fields = append(fields, errorFields(c.Errors)...)
		}

		switch {
		case status >= 500:
			logger.Error("request completed", fields...)
		case status >= 400:
			logger.Warn("request completed", fields...)
		default:
			logger.Info("request completed", fields...)
		}
	}
}

// errorFields describes the errors a request recorded with c.Error.
func errorFields(errs []*gin.Error) []zap.Field {
	messages := make([]string, 0, len(errs))
	var causes, types []string
	var code string
	for _, ginErr := range errs {
		messages = append(messages, ginErr.Err.Error())

		var apiErr *apierrors.APIError
		if !errors.As(ginErr.Err, &apiErr) {
			// A plain error: its message above is the whole story.
			types = append(types, typeChain(ginErr.Err))
			continue
		}
		code = apiErr.Code
		cause := errors.Unwrap(apiErr)
		if cause == nil {
			continue
		}
		types = append(types, typeChain(cause))
		if apiErr.CauseSensitive() {
			causes = append(causes, "withheld (sensitive)")
		} else {
			causes = append(causes, cause.Error())
		}
	}

	fields := []zap.Field{zap.String("error", redactSecrets(strings.Join(messages, "; ")))}
	if code != "" {
		fields = append(fields, zap.String("errorCode", code))
	}
	if len(causes) > 0 {
		fields = append(fields, zap.String("errorCause", redactSecrets(strings.Join(causes, "; "))))
	}
	if len(types) > 0 {
		fields = append(fields, zap.String("errorType", strings.Join(types, "; ")))
	}
	return fields
}

// typeChain lists the Go types along err's single-error Unwrap chain,
// leaving out the errors.New and fmt.Errorf types that say nothing about the
// failure. When only those are present, it names the innermost one. An error
// that joins several (errors.Join) ends the chain.
func typeChain(err error) string {
	var types []string
	last := ""
	for ; err != nil; err = errors.Unwrap(err) {
		last = fmt.Sprintf("%T", err)
		if !genericErrorTypes[last] {
			types = append(types, last)
		}
	}
	if len(types) == 0 {
		return last
	}
	return strings.Join(types, " > ")
}

// genericErrorTypes are the standard library error types that carry only a
// message.
var genericErrorTypes = map[string]bool{
	"*errors.errorString": true,
	"*fmt.wrapError":      true,
	"*fmt.wrapErrors":     true,
}
