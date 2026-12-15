// Package apierrors defines the canonical error types used throughout the
// capp-backend HTTP layer.
//
// Every handler calls Respond(c, err) instead of writing JSON directly.
// Respond translates Go errors — including Kubernetes API errors — into a
// consistent JSON envelope that the frontend can reliably parse.
//
// Error envelope shape:
//
//	{
//	  "error": {
//	    "code":    "NOT_FOUND",
//	    "message": "capp \"my-app\" not found in namespace \"default\"",
//	    "status":  404,
//	    "details": {},
//	    "requestId": "7f8e…"
//	  }
//	}
package apierrors

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/dana-team/capp-backend/pkg/api/common"
	"github.com/gin-gonic/gin"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
)

// Error code constants. These are the values that appear in the "code" field
// of the JSON error envelope and are stable across releases. Frontend code
// should switch on these strings rather than HTTP status codes.
const (
	CodeNotFound              = "NOT_FOUND"
	CodeConflict              = "CONFLICT"
	CodeForbidden             = "FORBIDDEN"
	CodeUnauthorized          = "UNAUTHORIZED"
	CodeBadRequest            = "BAD_REQUEST"
	CodeInternal              = "INTERNAL_ERROR"
	CodeClusterNotFound       = "CLUSTER_NOT_FOUND"
	CodeClusterUnhealthy      = "CLUSTER_UNHEALTHY"
	CodeNotSupported          = "NOT_SUPPORTED"
	CodeNamespaceDenied       = "NAMESPACE_DENIED"
	CodePrometheusQueryFailed = "PROMETHEUS_QUERY_FAILED"
	CodePrometheusTimeout     = "PROMETHEUS_TIMEOUT"
	CodeCfuncSourceFailed     = "CFUNC_SOURCE_FAILED"
	CodeCfuncSourceBusy       = "CFUNC_SOURCE_BUSY"
	CodeCfuncRouterFailed     = "CFUNC_ROUTER_FAILED"
	CodeLogStreamsBusy        = "LOG_STREAMS_BUSY"
	CodeDriftDetected         = "DRIFT_DETECTED"
	CodeDesiredStateFailed    = "DESIRED_STATE_FAILED"
)

// RequestIDHeader carries the request's correlation ID. The RequestID
// middleware sets it on every response; Respond copies it into the envelope.
const RequestIDHeader = "X-Request-ID"

// ReasonPolicyDenied is the public reason for an authorization policy denial.
const ReasonPolicyDenied = "POLICY_DENIED"

// ReasonPolicyUnavailable is the public reason when authorization observations
// have not synchronized yet; the client should retry.
const ReasonPolicyUnavailable = "POLICY_UNAVAILABLE"

// APIError is the canonical error type for all HTTP responses. It implements
// the error interface so it can be passed through normal Go error handling
// paths and detected with errors.As.
type APIError struct {
	// Code is a stable, machine-readable error identifier (see the Code* constants).
	Code string `json:"code"`

	// Message is a human-readable description safe to display in the UI.
	Message string `json:"message"`

	// Status is the HTTP status code associated with this error.
	Status int `json:"status"`

	// Details holds optional structured context. May be nil.
	Details map[string]any `json:"details,omitempty"`

	// RequestID is the request's correlation ID, copied by Respond from the
	// X-Request-ID response header, so a user who reports an error gives the
	// ID that finds its log line.
	RequestID string `json:"requestId,omitempty"`

	// cause holds the original error for server-side logging. It is never
	// serialized to JSON or exposed to clients. The logging middleware logs
	// it (with credentials redacted) unless sensitive is set.
	cause error `json:"-"`

	// sensitive keeps cause out of the server logs as well; see
	// NewInternalSensitive.
	sensitive bool `json:"-"`
}

// CauseSensitive reports whether the cause must not be logged.
func (e *APIError) CauseSensitive() bool {
	return e.sensitive
}

// Unwrap returns the underlying cause so errors.Is/As can traverse the chain.
func (e *APIError) Unwrap() error {
	return e.cause
}

// Error implements the error interface.
func (e *APIError) Error() string {
	return fmt.Sprintf("[%s] %s", e.Code, e.Message)
}

// ── Constructors ──────────────────────────────────────────────────────────────

// NewNotFound returns a 404 error for a named resource.
func NewNotFound(resource, name string) *APIError {
	return &APIError{
		Code:    CodeNotFound,
		Message: fmt.Sprintf("%s %q not found", resource, name),
		Status:  http.StatusNotFound,
	}
}

// NewConflict returns a 409 error with the provided message.
func NewConflict(msg string) *APIError {
	return &APIError{Code: CodeConflict, Message: msg, Status: http.StatusConflict}
}

// NewForbidden returns a 403 error.
func NewForbidden(msg string) *APIError {
	return &APIError{Code: CodeForbidden, Message: msg, Status: http.StatusForbidden}
}

// NewUnauthorized returns a 401 error.
func NewUnauthorized(msg string) *APIError {
	return &APIError{Code: CodeUnauthorized, Message: msg, Status: http.StatusUnauthorized}
}

// NewBadRequest returns a 400 error with the provided message.
func NewBadRequest(msg string) *APIError {
	return &APIError{Code: CodeBadRequest, Message: msg, Status: http.StatusBadRequest}
}

// NewInternal returns a generic 500 response. The original error is NOT
// included in the client-facing message to prevent leaking internal
// details (cluster URLs, service-account paths, etc.). Callers that need
// to preserve the original error for server-side logging should use
// Respond, which attaches the original error to the Gin context.
func NewInternal(err error) *APIError {
	return &APIError{
		Code:    CodeInternal,
		Message: "internal server error",
		Status:  http.StatusInternalServerError,
		cause:   err,
	}
}

// NewInternalSensitive is NewInternal for an error whose text must not reach
// the server logs either: errors returned by an identity provider (LDAP
// directory, TokenReview, OAuth server) can carry raw diagnostics, request
// bodies or credentials, which the backend-policy and LDAP contracts forbid
// logging. The cause stays reachable through errors.Is/As; the logs show only
// its Go type. Use NewInternal for everything else, so failures stay
// debuggable.
func NewInternalSensitive(err error) *APIError {
	apiErr := NewInternal(err)
	apiErr.sensitive = true
	return apiErr
}

// NewClusterNotFound returns a 404 error for an unknown cluster name.
func NewClusterNotFound(name string) *APIError {
	return &APIError{
		Code:    CodeClusterNotFound,
		Message: fmt.Sprintf("cluster %q is not configured", name),
		Status:  http.StatusNotFound,
	}
}

// NewClusterUnhealthy returns a 503 error when a cluster is reachable in config
// but failed its last health check.
func NewClusterUnhealthy(name string) *APIError {
	return &APIError{
		Code:    CodeClusterUnhealthy,
		Message: fmt.Sprintf("cluster %q is currently unavailable", name),
		Status:  http.StatusServiceUnavailable,
	}
}

// NewNotSupported returns a 501 error for operations not implemented in the
// current configuration (e.g. Login in passthrough mode).
func NewNotSupported(operation string) *APIError {
	return &APIError{
		Code:    CodeNotSupported,
		Message: fmt.Sprintf("operation %q is not supported in the current configuration", operation),
		Status:  http.StatusNotImplemented,
	}
}

// NewNamespaceDenied returns a 403 error when a namespace is outside the
// allowedNamespaces list for a cluster.
func NewNamespaceDenied(namespace, cluster string) *APIError {
	return &APIError{
		Code:    CodeNamespaceDenied,
		Message: fmt.Sprintf("namespace %q is not accessible on cluster %q", namespace, cluster),
		Status:  http.StatusForbidden,
	}
}

// NewCfuncSourceFailed returns a 502 error when the git server that holds a
// function's code cannot be reached or read. The cause is kept for server
// logs and is not included in the client message.
func NewCfuncSourceFailed(err error) *APIError {
	return &APIError{
		Code:    CodeCfuncSourceFailed,
		Message: "reading the function's code from the git server failed; nothing was changed, retry the request",
		Status:  http.StatusBadGateway,
		cause:   err,
	}
}

// NewCfuncSourceBusy returns a 503 error when the backend had no free slot
// to clone a function's repository. The git server was not contacted.
func NewCfuncSourceBusy(err error) *APIError {
	return &APIError{
		Code:    CodeCfuncSourceBusy,
		Message: "the backend is busy cloning other repositories; nothing was changed, retry the request",
		Status:  http.StatusServiceUnavailable,
		cause:   err,
	}
}

// NewLogStreamsBusy returns a 503 error when the backend serves as many log
// streams as resources.capps.maxLogStreams allows.
func NewLogStreamsBusy() *APIError {
	return &APIError{
		Code:    CodeLogStreamsBusy,
		Message: "the backend serves as many log streams as it allows; retry later",
		Status:  http.StatusServiceUnavailable,
	}
}

// NewCfuncRouterFailed returns a 502 error when the Fission router did not
// answer a function test call. The cause is kept for server logs.
func NewCfuncRouterFailed(err error) *APIError {
	return &APIError{
		Code:    CodeCfuncRouterFailed,
		Message: "the Fission router did not answer the test call",
		Status:  http.StatusBadGateway,
		cause:   err,
	}
}

// NewDriftDetected returns a 409 error when a request was refused because of
// how the live object differs from its desired state. drift is returned to the
// client so it can decide what to do.
func NewDriftDetected(msg string, drift any) *APIError {
	return &APIError{
		Code:    CodeDriftDetected,
		Message: msg,
		Status:  http.StatusConflict,
		Details: map[string]any{"drift": drift},
	}
}

// NewDesiredStateUnavailable returns a 503 error when the desired state store
// cannot be used. Nothing was changed in the cluster. The cause is kept for
// server logs and is not included in the client message.
func NewDesiredStateUnavailable(err error) *APIError {
	return &APIError{
		Code:    CodeDesiredStateFailed,
		Message: "the desired state store is unavailable; nothing was changed, retry the request",
		Status:  http.StatusServiceUnavailable,
		cause:   err,
	}
}

// NewPartialFailure returns a 500 error whose message is safe to show: it
// says which part of a multi-object write is done and which is not, so the
// caller knows a repeated request finishes the rest.
func NewPartialFailure(msg string, err error) *APIError {
	return &APIError{Code: CodeInternal, Message: msg, Status: http.StatusInternalServerError, cause: err}
}

// NewPrometheusQueryFailed returns a 502 error when a PromQL query cannot be
// served by the configured Prometheus-compatible server. The cause is kept
// for server logs and is not included in the client message.
func NewPrometheusQueryFailed(err error) *APIError {
	return &APIError{
		Code:    CodePrometheusQueryFailed,
		Message: "Prometheus query failed",
		Status:  http.StatusBadGateway,
		cause:   err,
	}
}

// NewPrometheusQueryTimeout returns a 504 error when the configured
// Prometheus-compatible server did not answer within the query timeout. It
// is distinct from NewPrometheusQueryFailed so a slow upstream (which a
// caller can retry) is never confused with a broken one in the response or
// in metrics/alerts built on the error code.
func NewPrometheusQueryTimeout(err error) *APIError {
	return &APIError{
		Code:    CodePrometheusTimeout,
		Message: "Prometheus query timed out",
		Status:  http.StatusGatewayTimeout,
		cause:   err,
	}
}

// ── Response helpers ──────────────────────────────────────────────────────────

// Respond translates err into the canonical JSON error envelope and writes it
// to the Gin context. Translation priority:
//  1. *APIError — written as-is.
//  2. Kubernetes API errors — mapped to the nearest APIError.
//  3. Anything else — wrapped as a 500 Internal Error.
//
// The original error is attached to the Gin context (via c.Error) so the
// logging middleware can record it server-side without leaking it to the
// client. The written envelope carries the request ID. Respond calls
// c.Abort() so no further handlers are executed.
func Respond(c *gin.Context, err error) {
	// Attach the original error for server-side logging.
	_ = c.Error(err)

	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		// Translate well-known Kubernetes API status errors; fall back to 500.
		if apiErr = translateK8sError(err); apiErr == nil {
			apiErr = NewInternal(err)
		}
	}
	// Copy before adding the request ID: an *APIError may be a value shared
	// between requests.
	out := *apiErr
	out.RequestID = c.Writer.Header().Get(RequestIDHeader)
	c.AbortWithStatusJSON(out.Status, gin.H{"error": &out})
}

// translateK8sError maps a Kubernetes API error to an APIError with a safe,
// generic client-facing message. The original error is preserved as the cause
// for server-side logging. Returns nil if err is not a Kubernetes API error.
func translateK8sError(err error) *APIError {
	switch {
	case meta.IsNoMatchError(err):
		return &APIError{Code: CodeNotSupported, Message: "the cluster does not serve this resource type", Status: http.StatusNotImplemented, cause: err}
	case k8serrors.IsNotFound(err):
		return &APIError{Code: CodeNotFound, Message: k8sSafeMessage(err, "resource not found"), Status: http.StatusNotFound, cause: err}
	case k8serrors.IsAlreadyExists(err):
		return &APIError{Code: CodeConflict, Message: k8sSafeMessage(err, "resource already exists"), Status: http.StatusConflict, cause: err}
	case k8serrors.IsConflict(err):
		return &APIError{Code: CodeConflict, Message: "the resource was modified concurrently; re-read it and try again", Status: http.StatusConflict, cause: err}
	case k8serrors.IsForbidden(err):
		return &APIError{Code: CodeForbidden, Message: k8sForbiddenMessage(err), Status: http.StatusForbidden, cause: err}
	case k8serrors.IsUnauthorized(err):
		return &APIError{Code: CodeUnauthorized, Message: "unauthorized", Status: http.StatusUnauthorized, cause: err}
	case k8serrors.IsInvalid(err):
		return invalidError(err)
	case k8serrors.IsServiceUnavailable(err):
		return &APIError{Code: CodeInternal, Message: "service temporarily unavailable", Status: http.StatusServiceUnavailable, cause: err}
	case k8serrors.IsTimeout(err), k8serrors.IsServerTimeout(err):
		return &APIError{Code: CodeInternal, Message: "request timed out", Status: http.StatusGatewayTimeout, cause: err}
	default:
		if k8serrors.IsInternalError(err) {
			return &APIError{Code: CodeInternal, Message: "internal server error", Status: http.StatusInternalServerError, cause: err}
		}
		return nil
	}
}

// invalidError maps a Kubernetes 422 Invalid error to a 400 that says which
// fields were rejected and why. The causes describe only the request the
// caller sent (kubectl shows the same), so they are safe to return. They are
// listed in details.causes for clients that point at the field, and appended
// to the message for clients that show only the message (cappctl, capp-mcp).
func invalidError(err error) *APIError {
	apiErr := &APIError{Code: CodeBadRequest, Message: "request validation failed", Status: http.StatusBadRequest, cause: err}
	var statusErr *k8serrors.StatusError
	if !errors.As(err, &statusErr) || statusErr.Status().Details == nil || len(statusErr.Status().Details.Causes) == 0 {
		return apiErr
	}
	k8sCauses := statusErr.Status().Details.Causes
	causes := make([]common.FieldCause, 0, len(k8sCauses))
	texts := make([]string, 0, len(k8sCauses))
	for _, cause := range k8sCauses {
		causes = append(causes, common.FieldCause{Field: cause.Field, Reason: string(cause.Type), Message: cause.Message})
		text := cause.Message
		if cause.Field != "" {
			text = cause.Field + ": " + text
		}
		texts = append(texts, text)
	}
	apiErr.Message += ": " + strings.Join(texts, "; ")
	apiErr.Details = map[string]any{"causes": causes}
	return apiErr
}

var admissionWebhookDeniedRe = regexp.MustCompile(`^admission webhook "[^"]+" denied the request: (.+)$`)
var rbacIdentityRe = regexp.MustCompile(`User "[^"]*" `)

// k8sForbiddenMessage returns a safe message for Kubernetes Forbidden errors.
// Admission webhook denials are returned as-is; RBAC messages lose the
// caller identity. Falls back to "access denied" when no message is available.
func k8sForbiddenMessage(err error) string {
	var statusErr *k8serrors.StatusError
	if !errors.As(err, &statusErr) {
		return "access denied"
	}
	msg := statusErr.Status().Message
	if msg == "" {
		return "access denied"
	}
	if match := admissionWebhookDeniedRe.FindStringSubmatch(msg); match != nil {
		return match[1]
	}
	return rbacIdentityRe.ReplaceAllString(msg, "")
}

// k8sSafeMessage extracts the resource name from a K8s StatusError (if
// available) and builds a safe client-facing message. Falls back to
// fallback when structured details are absent.
func k8sSafeMessage(err error, fallback string) string {
	var statusErr *k8serrors.StatusError
	if !errors.As(err, &statusErr) {
		return fallback
	}
	details := statusErr.Status().Details
	if details == nil || details.Name == "" {
		return fallback
	}
	return fmt.Sprintf("%s: %q", fallback, details.Name)
}

// RespondOK writes a 200 response with data as the JSON body.
func RespondOK(c *gin.Context, data any) {
	c.JSON(http.StatusOK, data)
}

// RespondCreated writes a 201 response with data as the JSON body.
func RespondCreated(c *gin.Context, data any) {
	c.JSON(http.StatusCreated, data)
}

// RespondNoContent writes a 204 response with no body.
func RespondNoContent(c *gin.Context) {
	c.AbortWithStatus(http.StatusNoContent)
}
