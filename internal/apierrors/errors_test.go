package apierrors

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// recordResponse runs handler h with a fresh Gin context and returns the
// recorder so tests can inspect status and body.
func recordResponse(t *testing.T, h gin.HandlerFunc) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	h(c)
	return w
}

// decodeError extracts the "error" field from the response body.
func decodeError(t *testing.T, w *httptest.ResponseRecorder) APIError {
	t.Helper()
	var envelope struct {
		Err APIError `json:"error"`
	}
	require.NoError(t, json.NewDecoder(w.Body).Decode(&envelope))
	return envelope.Err
}

// ── Constructor tests ─────────────────────────────────────────────────────────

func TestNewNotFound(t *testing.T) {
	e := NewNotFound("capp", "my-app")
	assert.Equal(t, CodeNotFound, e.Code)
	assert.Equal(t, http.StatusNotFound, e.Status)
	assert.Contains(t, e.Message, "my-app")
}

func TestNewConflict(t *testing.T) {
	e := NewConflict("capp \"my-app\" already exists")
	assert.Equal(t, CodeConflict, e.Code)
	assert.Equal(t, http.StatusConflict, e.Status)
	assert.Equal(t, "capp \"my-app\" already exists", e.Message)
}

func TestNewForbidden(t *testing.T) {
	e := NewForbidden("not allowed")
	assert.Equal(t, CodeForbidden, e.Code)
	assert.Equal(t, http.StatusForbidden, e.Status)
}

func TestNewUnauthorized(t *testing.T) {
	e := NewUnauthorized("no token")
	assert.Equal(t, CodeUnauthorized, e.Code)
	assert.Equal(t, http.StatusUnauthorized, e.Status)
}

func TestNewBadRequest(t *testing.T) {
	e := NewBadRequest("invalid input")
	assert.Equal(t, CodeBadRequest, e.Code)
	assert.Equal(t, http.StatusBadRequest, e.Status)
}

func TestNewInternal(t *testing.T) {
	e := NewInternal(errors.New("db gone"))
	assert.Equal(t, CodeInternal, e.Code)
	assert.Equal(t, http.StatusInternalServerError, e.Status)
	assert.Equal(t, "internal server error", e.Message)
	assert.NotContains(t, e.Message, "db gone")
	assert.ErrorIs(t, e, e.Unwrap())
}

func TestNewInternal_DoesNotLeakDetails(t *testing.T) {
	sensitiveErr := errors.New("connection to https://k8s-api.internal:6443 refused: service-account /var/run/secrets/token not found")
	e := NewInternal(sensitiveErr)
	assert.NotContains(t, e.Message, "k8s-api.internal")
	assert.NotContains(t, e.Message, "/var/run/secrets")
	assert.Equal(t, "internal server error", e.Message)
}

func TestNewClusterNotFound(t *testing.T) {
	e := NewClusterNotFound("staging")
	assert.Equal(t, CodeClusterNotFound, e.Code)
	assert.Equal(t, http.StatusNotFound, e.Status)
	assert.Contains(t, e.Message, "staging")
}

func TestNewClusterUnhealthy(t *testing.T) {
	e := NewClusterUnhealthy("prod")
	assert.Equal(t, CodeClusterUnhealthy, e.Code)
	assert.Equal(t, http.StatusServiceUnavailable, e.Status)
}

func TestNewNotSupported(t *testing.T) {
	e := NewNotSupported("Login")
	assert.Equal(t, CodeNotSupported, e.Code)
	assert.Equal(t, http.StatusNotImplemented, e.Status)
}

func TestNewPrometheusQueryFailed(t *testing.T) {
	cause := errors.New("Get \"http://vm.monitoring.svc:8428/api/v1/query\": connection refused")
	e := NewPrometheusQueryFailed(cause)
	assert.Equal(t, CodePrometheusQueryFailed, e.Code)
	assert.Equal(t, http.StatusBadGateway, e.Status)
	require.ErrorIs(t, e, cause)
	assert.NotContains(t, e.Message, "vm.monitoring.svc", "cause must not leak to clients")
}

func TestNewPrometheusQueryTimeout(t *testing.T) {
	cause := errors.New("context deadline exceeded")
	e := NewPrometheusQueryTimeout(cause)
	assert.Equal(t, CodePrometheusTimeout, e.Code)
	assert.Equal(t, http.StatusGatewayTimeout, e.Status)
	require.ErrorIs(t, e, cause)
	assert.NotEqual(t, CodePrometheusQueryFailed, e.Code, "a timeout must not be reported as the same code as a hard failure")
}

func TestAPIError_ErrorString(t *testing.T) {
	e := NewNotFound("capp", "foo")
	assert.Contains(t, e.Error(), CodeNotFound)
	assert.Contains(t, e.Error(), "foo")
}

// ── Respond tests ─────────────────────────────────────────────────────────────

func TestRespond_APIError(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, NewForbidden("nope"))
	})
	assert.Equal(t, http.StatusForbidden, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeForbidden, e.Code)
}

func TestRespond_K8sNotFound(t *testing.T) {
	gr := schema.GroupResource{Group: "rcs.dana.io", Resource: "capps"}
	k8sErr := k8serrors.NewNotFound(gr, "my-app")

	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, k8sErr)
	})
	assert.Equal(t, http.StatusNotFound, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeNotFound, e.Code)
	assert.Contains(t, e.Message, "my-app")
	assert.NotContains(t, e.Message, "rcs.dana.io")
}

func TestRespond_K8sNoMatch(t *testing.T) {
	noMatch := &meta.NoKindMatchError{GroupKind: schema.GroupKind{Group: "fission.io", Kind: "Environment"}}

	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, fmt.Errorf("listing: %w", noMatch))
	})
	assert.Equal(t, http.StatusNotImplemented, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeNotSupported, e.Code)
	assert.NotContains(t, e.Message, "fission.io")
}

func TestRespond_K8sAlreadyExists(t *testing.T) {
	gr := schema.GroupResource{Resource: "capps"}
	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, k8serrors.NewAlreadyExists(gr, "app"))
	})
	assert.Equal(t, http.StatusConflict, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeConflict, e.Code)
	assert.Contains(t, e.Message, "app")
}

func TestRespond_K8sConflict(t *testing.T) {
	gr := schema.GroupResource{Group: "rcs.dana.io", Resource: "capps"}
	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, k8serrors.NewConflict(gr, "app", errors.New("changed")))
	})
	assert.Equal(t, http.StatusConflict, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeConflict, e.Code)
	assert.NotContains(t, e.Message, "rcs.dana.io")
}

func TestRespond_K8sForbidden(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, k8serrors.NewForbidden(schema.GroupResource{}, "x", fmt.Errorf("denied")))
	})
	assert.Equal(t, http.StatusForbidden, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeForbidden, e.Code)
	assert.Equal(t, "forbidden: denied", e.Message)
}

func TestRespond_K8sForbidden_RBAC_StripsIdentity(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, k8serrors.NewForbidden(
			schema.GroupResource{Group: "rcs.dana.io", Resource: "capps"},
			"my-app",
			fmt.Errorf(`User "system:serviceaccount:capp-platform-system:sa" cannot get resource "capps" in API group "rcs.dana.io" in the namespace "ns"`),
		))
	})
	e := decodeError(t, w)
	assert.Equal(t, CodeForbidden, e.Code)
	assert.NotContains(t, e.Message, "serviceaccount")
	assert.NotContains(t, e.Message, "User ")
	assert.Contains(t, e.Message, `cannot get resource "capps"`)
}

func TestRespond_K8sForbidden_AdmissionWebhookDenied(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, &k8serrors.StatusError{ErrStatus: metav1.Status{
			Status:  metav1.StatusFailure,
			Code:    http.StatusForbidden,
			Message: `admission webhook "vcapp.kb.io" denied the request: metadata.name: Invalid value: "Invalid_Name!": must be a valid DNS-1123 label`,
		}})
	})
	assert.Equal(t, http.StatusForbidden, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeForbidden, e.Code)
	assert.Equal(t, `metadata.name: Invalid value: "Invalid_Name!": must be a valid DNS-1123 label`, e.Message)
}

func TestRespond_K8sInvalid(t *testing.T) {
	withCauses := k8serrors.NewInvalid(schema.GroupKind{Group: "rcs.dana.io", Kind: "Capp"}, "web", field.ErrorList{
		field.NotSupported(field.NewPath("spec", "scaleMetric"), "foo", []string{"cpu", "memory"}),
		field.Required(field.NewPath("spec", "configurationSpec"), ""),
	})
	// A cause that is not tied to one field, as some webhooks return.
	withCauses.ErrStatus.Details.Causes = append(withCauses.ErrStatus.Details.Causes,
		metav1.StatusCause{Type: metav1.CauseTypeFieldValueInvalid, Message: "at most one of cpu or rps may be set"})

	cases := map[string]struct {
		err      error
		wantBody string
	}{
		"causes are listed and appended to the message": {
			err: withCauses,
			wantBody: `{"error":{"code":"BAD_REQUEST","status":400,
				"message":"request validation failed: spec.scaleMetric: Unsupported value: \"foo\": supported values: \"cpu\", \"memory\"; spec.configurationSpec: Required value; at most one of cpu or rps may be set",
				"details":{"causes":[
					{"field":"spec.scaleMetric","reason":"FieldValueNotSupported","message":"Unsupported value: \"foo\": supported values: \"cpu\", \"memory\""},
					{"field":"spec.configurationSpec","reason":"FieldValueRequired","message":"Required value"},
					{"reason":"FieldValueInvalid","message":"at most one of cpu or rps may be set"}]}}}`,
		},
		"no causes keeps the generic message": {
			err:      &k8serrors.StatusError{ErrStatus: metav1.Status{Status: metav1.StatusFailure, Code: http.StatusUnprocessableEntity, Reason: metav1.StatusReasonInvalid}},
			wantBody: `{"error":{"code":"BAD_REQUEST","status":400,"message":"request validation failed"}}`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			w := recordResponse(t, func(c *gin.Context) { Respond(c, tc.err) })
			assert.Equal(t, http.StatusBadRequest, w.Code)
			assert.JSONEq(t, tc.wantBody, w.Body.String())
		})
	}
}

func TestRespond_GenericError(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		Respond(c, errors.New("connection to internal-api:6443 refused"))
	})
	assert.Equal(t, http.StatusInternalServerError, w.Code)
	e := decodeError(t, w)
	assert.Equal(t, CodeInternal, e.Code)
	assert.Equal(t, "internal server error", e.Message)
	assert.NotContains(t, e.Message, "internal-api")
}

func TestRespond_AttachesErrorToGinContext(t *testing.T) {
	originalErr := errors.New("database connection lost")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	Respond(c, originalErr)
	require.Len(t, c.Errors, 1)
	assert.Equal(t, originalErr.Error(), c.Errors[0].Err.Error())
}

func TestRespond_Aborts(t *testing.T) {
	// Respond must call c.Abort() so subsequent handlers are not called.
	called := false
	w := httptest.NewRecorder()
	c, engine := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	engine.GET("/", func(c *gin.Context) {
		Respond(c, NewNotFound("x", "y"))
	}, func(c *gin.Context) {
		called = true
	})
	engine.ServeHTTP(w, c.Request)
	assert.False(t, called, "handler after Respond should not be called")
}

func TestRespondOK(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		RespondOK(c, gin.H{"key": "value"})
	})
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestRespondCreated(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		RespondCreated(c, gin.H{"name": "new-app"})
	})
	assert.Equal(t, http.StatusCreated, w.Code)
}

func TestRespondNoContent(t *testing.T) {
	w := recordResponse(t, func(c *gin.Context) {
		RespondNoContent(c)
	})
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestRespond_IncludesRequestIDWithoutMutatingSharedError(t *testing.T) {
	shared := NewForbidden("nope")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	c.Header(RequestIDHeader, "req-1")

	Respond(c, shared)

	assert.Equal(t, "req-1", decodeError(t, w).RequestID)
	assert.Empty(t, shared.RequestID, "an APIError value may be shared between requests")
}

func TestRespond_OmitsEmptyRequestID(t *testing.T) {
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)

	Respond(c, NewBadRequest("bad"))

	assert.NotContains(t, w.Body.String(), "requestId")
}

func TestNewInternalSensitive(t *testing.T) {
	cause := errors.New("raw directory diagnostic")
	err := NewInternalSensitive(cause)
	assert.True(t, err.CauseSensitive())
	assert.False(t, NewInternal(cause).CauseSensitive())
	require.ErrorIs(t, err, cause, "the cause stays reachable for errors.Is")
	assert.Equal(t, CodeInternal, err.Code)
	assert.Equal(t, http.StatusInternalServerError, err.Status)
}
