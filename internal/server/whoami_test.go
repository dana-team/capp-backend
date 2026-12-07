package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	requestpolicy "github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

// kubernetesModeWhoAmI serves GET /api/v1/auth/whoami from a Kubernetes-mode
// server whose auth manager resolves every request with authenticate.
func kubernetesModeWhoAmI(t *testing.T, authenticate func(context.Context, string, *http.Request) (auth.ClusterCredential, error)) *httptest.ResponseRecorder {
	t.Helper()
	cfg := &config.Config{}
	cfg.Auth.Mode = config.AuthModeLDAP
	srv, err := New(cfg, "dev", &testutil.MockAuthManager{AuthenticateFn: authenticate}, &testutil.MockClusterManager{}, resources.NewRegistry(nil), zap.NewNop())
	require.NoError(t, err)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/whoami", nil)
	req.Header.Set("Authorization", "Bearer caller-token")
	w := httptest.NewRecorder()
	srv.httpServer.Handler.ServeHTTP(w, req)
	return w
}

func identity(cred auth.ClusterCredential) func(context.Context, string, *http.Request) (auth.ClusterCredential, error) {
	return func(context.Context, string, *http.Request) (auth.ClusterCredential, error) { return cred, nil }
}

func TestWhoAmI_ReturnsVerifiedIdentity(t *testing.T) {
	w := kubernetesModeWhoAmI(t, identity(auth.ClusterCredential{ImpersonateUser: "alice", ImpersonateGroups: []string{"team-a"}, AuthProvider: "ldap"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.JSONEq(t, `{"username":"alice","groups":["team-a"],"authProvider":"ldap"}`, w.Body.String())
}

func TestWhoAmI_NoGroupsIsEmptyArray(t *testing.T) {
	w := kubernetesModeWhoAmI(t, identity(auth.ClusterCredential{ImpersonateUser: "alice"}))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.JSONEq(t, `{"username":"alice","groups":[]}`, w.Body.String())
}

func TestWhoAmI_PassthroughIsNotSupported(t *testing.T) {
	w := kubernetesModeWhoAmI(t, identity(auth.ClusterCredential{BearerToken: "caller-token"}))
	require.Equal(t, http.StatusNotImplemented, w.Code, w.Body.String())
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, apierrors.CodeNotSupported, body.Error.Code, w.Body.String())
}

func TestWhoAmI_Unauthenticated(t *testing.T) {
	w := kubernetesModeWhoAmI(t, func(context.Context, string, *http.Request) (auth.ClusterCredential, error) {
		return auth.ClusterCredential{}, auth.ErrUnauthenticated
	})
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}

// policyModeWhoAmI serves GET /api/v1/auth/whoami through the backend-policy
// chain in the given auth mode, with one target and no policy bindings.
func policyModeWhoAmI(t *testing.T, mode string, am auth.AuthManager) *httptest.ResponseRecorder {
	t.Helper()
	return policyModeWhoAmILogged(t, mode, am, zap.NewNop())
}

func policyModeWhoAmILogged(t *testing.T, mode string, am auth.AuthManager, logger *zap.Logger) *httptest.ResponseRecorder {
	t.Helper()
	rules, err := requestpolicy.NewRoutes("")
	require.NoError(t, err)
	mgr := policyManager(t, nil)
	mgr.ListFn = func() []cluster.ClusterMeta { return []cluster.ClusterMeta{{Name: "c1"}} }
	r := gin.New()
	r.Use(requestpolicy.New(am, mode, mgr, rules, map[string]requestpolicy.Target{"c1": {}}, logger))
	r.GET("/api/v1/auth/whoami", whoamiHandler)
	return policyRequest(r, http.MethodGet, "/api/v1/auth/whoami", "")
}

func TestPolicy_WhoAmIWithoutBindings(t *testing.T) {
	for _, mode := range []string{config.AuthModeLDAP, config.AuthModeOpenShift} {
		t.Run(mode, func(t *testing.T) {
			w := policyModeWhoAmI(t, mode, policyIdentity("alice"))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.JSONEq(t, `{"username":"alice","groups":[]}`, w.Body.String())
		})
	}
}

func TestPolicy_WhoAmIUnauthenticated(t *testing.T) {
	am := &testutil.MockAuthManager{AuthenticateFn: func(context.Context, string, *http.Request) (auth.ClusterCredential, error) {
		return auth.ClusterCredential{}, auth.ErrUnauthenticated
	}}
	w := policyModeWhoAmI(t, config.AuthModeLDAP, am)
	require.Equal(t, http.StatusUnauthorized, w.Code, w.Body.String())
}

// Passthrough has no identity shared across targets, so there is no single
// caller to describe.
func TestPolicy_WhoAmIPassthroughIsNotSupported(t *testing.T) {
	w := policyModeWhoAmI(t, config.AuthModePassthrough, policyIdentity("alice"))
	require.Equal(t, http.StatusNotImplemented, w.Code, w.Body.String())
}

// The policy audit must not record a whoami the middleware cannot answer as
// an allowed request by an anonymous caller.
func TestPolicy_WhoAmIAudit(t *testing.T) {
	for _, tc := range []struct {
		mode, outcome, caller, authority string
		status                           int
	}{
		{mode: config.AuthModeLDAP, outcome: "allowed", caller: "alice", authority: "identity", status: http.StatusOK},
		{mode: config.AuthModePassthrough, outcome: "denied", caller: "", authority: "none", status: http.StatusNotImplemented},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			core, logs := observer.New(zap.InfoLevel)
			w := policyModeWhoAmILogged(t, tc.mode, policyIdentity("alice"), zap.New(core))
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusNotImplemented {
				require.Contains(t, w.Body.String(), apierrors.CodeNotSupported)
			}
			decisions := logs.FilterMessage("authorization decision").All()
			require.Len(t, decisions, 1)
			fields := decisions[0].ContextMap()
			require.Equal(t, tc.outcome, fields["outcome"])
			require.Equal(t, tc.caller, fields["caller"])
			require.Equal(t, tc.authority, fields["authority"])
		})
	}
}
