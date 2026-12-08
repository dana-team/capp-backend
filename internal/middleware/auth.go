package middleware

import (
	"context"
	"errors"
	"net/http"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/gin-gonic/gin"
)

// StatusClientClosedRequest records a canceled request without counting it as a server error.
const StatusClientClosedRequest = 499

// Auth returns a Gin middleware that validates the incoming request using the
// provided AuthManager and attaches the resulting ClusterCredential to the
// Gin context under CredentialKey.
//
// The cluster name is extracted from the :cluster URL parameter. If the auth
// middleware is applied on routes without a :cluster parameter (e.g. the
// /api/v1/clusters listing endpoint), pass an empty string as the cluster name
// to the AuthManager — all implementations handle this gracefully.
//
// On failure the middleware calls Respond and aborts the chain; no downstream
// handler is invoked.
func Auth(mgr auth.AuthManager) gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, ok := Authenticate(c, mgr); !ok {
			return
		}
		c.Next()
	}
}

// Authenticate validates the request, stores its credential, and reports errors.
// On failure it aborts the request and returns false.
func Authenticate(c *gin.Context, mgr auth.AuthManager) (auth.ClusterCredential, bool) {
	if AbortIfCanceled(c) {
		return auth.ClusterCredential{}, false
	}
	// Cluster-list routes omit the :cluster parameter.
	clusterName := c.Param("cluster")

	var cred auth.ClusterCredential
	var err error
	if token, ok := auth.RequestBearerToken(c.Request); ok && auth.IsRobotToken(token) {
		// A robot token never reaches an AuthManager, so it is never sent to
		// LDAP, an OpenShift reviewer or a TokenReview. Without a verifier
		// (Kubernetes mode, or robots disabled) it is a plain 401.
		err = auth.ErrUnauthenticated
		if verifier, ok := mgr.(auth.RobotVerifier); ok {
			cred, err = verifier.VerifyRobot(token)
		}
	} else {
		cred, err = mgr.Authenticate(c.Request.Context(), clusterName, c.Request)
	}
	if AbortIfCanceled(c) {
		return auth.ClusterCredential{}, false
	}
	if err != nil {
		if diagnostic := auth.TokenReviewDiagnostic(err); diagnostic != "" {
			_ = c.Error(errors.New(diagnostic))
		}
		switch {
		case errors.Is(err, auth.ErrUnauthenticated):
			apierrors.Respond(c, apierrors.NewUnauthorized(auth.ErrUnauthenticated.Error()))
		case errors.Is(err, auth.ErrTokenExpired):
			apierrors.Respond(c, apierrors.NewUnauthorized(auth.ErrTokenExpired.Error()))
		case errors.Is(err, auth.ErrDirectoryUnavailable):
			apierrors.Respond(c, &apierrors.APIError{
				Code: apierrors.CodeInternal, Message: auth.ErrDirectoryUnavailable.Error(), Status: http.StatusServiceUnavailable,
			})
		case errors.Is(err, auth.ErrRobotUnavailable):
			apierrors.Respond(c, &apierrors.APIError{
				Code: apierrors.CodeInternal, Message: auth.ErrRobotUnavailable.Error(), Status: http.StatusServiceUnavailable,
				Details: map[string]any{"reason": apierrors.ReasonPolicyUnavailable},
			})
		case errors.Is(err, auth.ErrIdentityUnavailable):
			apierrors.Respond(c, &apierrors.APIError{
				Code: apierrors.CodeInternal, Message: auth.ErrIdentityUnavailable.Error(), Status: http.StatusServiceUnavailable,
			})
		default:
			// Raw reviewer and directory errors must never be logged; the
			// sanitized TokenReviewDiagnostic above is what the log gets.
			apierrors.Respond(c, apierrors.NewInternalSensitive(err))
		}
		return auth.ClusterCredential{}, false
	}

	c.Set(string(CredentialKey), cred)
	return cred, true
}

// AbortIfCanceled stops a canceled request before a response is written.
// It records status 499 without an error body; deadlines retain their existing handling.
func AbortIfCanceled(c *gin.Context) bool {
	if !errors.Is(c.Request.Context().Err(), context.Canceled) {
		return false
	}
	c.AbortWithStatus(StatusClientClosedRequest)
	return true
}
