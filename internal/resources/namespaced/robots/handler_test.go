package robots_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/namespaced/robots"
	"github.com/dana-team/capp-backend/internal/robottoken"
	"github.com/dana-team/capp-backend/internal/testutil"
	api "github.com/dana-team/capp-backend/pkg/api/robots"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func init() { gin.SetMode(gin.TestMode) }

const (
	base            = "/api/v1/clusters/c1/namespaces/team-a/robots"
	policyNamespace = "policies"
)

var settings = config.RobotsConfig{Enabled: true, DefaultTTLDays: 90, MaxTTLDays: 365, MaxPerNamespace: 3}

type fixture struct {
	engine *gin.Engine
	origin client.Client
	logs   *observer.ObservedLogs
}

// newFixture serves the robot routes behind the real policy chain. The bearer
// token is the username; "operator" is a cluster operator, "alice" an editor,
// "victor" a viewer of team-a, "stranger" has no role.
func newFixture(t *testing.T, funcs *interceptor.Funcs, objects ...client.Object) fixture {
	t.Helper()
	assignment, err := (authorization.Policy{Version: authorization.PolicySchemaVersion, Namespace: "team-a", Bindings: []authorization.Binding{
		{Kind: "User", Name: "alice", Role: authorization.RoleEditor},
		{Kind: "User", Name: "victor", Role: authorization.RoleViewer},
	}}).ConfigMap("c1", policyNamespace, nil, nil)
	require.NoError(t, err)
	assignment.Annotations = map[string]string{authorization.NamespaceUIDAnnotation: "uid-a"}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", UID: "uid-a", Labels: map[string]string{consts.ManagedNameSpaceLabelKey: consts.ManagedLabelValue}}}
	observations := fake.NewClientset(assignment, ns)
	store, err := authorization.NewStore(observations, observations, authorization.StoreOptions{ClusterName: "c1", PolicyNamespace: policyNamespace})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- store.Run(ctx) }()
	t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
	require.Eventually(t, func() bool { return store.Health().Synced }, 5*time.Second, time.Millisecond)

	origin := testutil.FakeClient(t, objects...)
	if funcs != nil {
		origin = testutil.FakeClientWithInterceptors(t, *funcs, objects...)
	}
	cc := &cluster.ClusterClient{Meta: cluster.ClusterMeta{Name: "c1"}}
	cc.SetHealthy(true)
	mgr := &testutil.MockClusterManager{
		GetFn:                func(string) (*cluster.ClusterClient, error) { return cc, nil },
		IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
	}
	am := &testutil.MockAuthManager{AuthenticateFn: func(_ context.Context, _ string, r *http.Request) (auth.ClusterCredential, error) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return auth.ClusterCredential{ImpersonateUser: token, AuthProvider: config.AuthModeLDAP}, nil
	}}
	rules, err := policy.NewRoutes("")
	require.NoError(t, err)
	core, logs := observer.New(zap.InfoLevel)
	logger := zap.New(core)
	engine := gin.New()
	engine.Use(policy.New(am, config.AuthModeLDAP, mgr, rules, map[string]policy.Target{"c1": {Store: store, OperatorUsers: []string{"operator"}}}, logger))
	h := robots.New(logger, settings, map[string]robots.Target{"c1": {Client: origin, PolicyNamespace: policyNamespace}})
	h.RegisterRoutes(engine.Group("/api/v1/clusters/:cluster"))
	return fixture{engine: engine, origin: origin, logs: logs}
}

func (f fixture) do(t *testing.T, user, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body == "" {
		req.ContentLength = 0
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+user)
	w := httptest.NewRecorder()
	f.engine.ServeHTTP(w, req)
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &v), w.Body.String())
	return v
}

func apiError(t *testing.T, w *httptest.ResponseRecorder) apierrors.APIError {
	t.Helper()
	return decode[struct {
		Error apierrors.APIError `json:"error"`
	}](t, w).Error
}

// storedRobot builds a robot Secret as an earlier create would have stored it.
func storedRobot(name, namespaceUID string, expiresAt time.Time, ttlDays int) *corev1.Secret {
	secret := authorization.RobotSecret(authorization.Robot{
		Cluster: "c1", Namespace: "team-a", NamespaceUID: namespaceUID, Name: name, Role: authorization.RoleEditor,
		CreatedBy: "alice", ExpiresAt: expiresAt, TTLDays: ttlDays,
	}, policyNamespace, robottoken.Hash("old-secret"))
	secret.CreationTimestamp = metav1.Now()
	return secret
}

func TestCreate(t *testing.T) {
	f := newFixture(t, nil)
	w := f.do(t, "alice", http.MethodPost, base, `{"name":"deployer","role":"editor","ttlDays":30,"description":"github actions"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	created := decode[api.RobotWithToken](t, w)
	require.Equal(t, "deployer", created.Name)
	require.Equal(t, "editor", created.Role)
	require.Equal(t, "alice", created.CreatedBy)
	require.Equal(t, "c1", created.Cluster)
	require.False(t, created.Expired)
	require.False(t, created.Orphaned)
	expires, err := time.Parse(time.RFC3339, created.ExpiresAt)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(30*24*time.Hour), expires, time.Minute)

	// The stored Secret holds only the hash of the returned token.
	id, secretPart, ok := robottoken.Parse(created.Token)
	require.True(t, ok)
	var secret corev1.Secret
	require.NoError(t, f.origin.Get(t.Context(), client.ObjectKey{Namespace: policyNamespace, Name: authorization.RobotSecretName(id)}, &secret))
	robot, hash, ok := authorization.ParseRobot(&secret)
	require.True(t, ok)
	require.Equal(t, robottoken.Hash(secretPart), hash)
	require.Equal(t, "uid-a", robot.NamespaceUID)
	require.Equal(t, 30, robot.TTLDays)
	for _, value := range secret.Annotations {
		require.NotContains(t, value, secretPart)
	}

	// Create, get and list never put the token or hash in a log line.
	for _, entry := range f.logs.All() {
		for _, value := range entry.ContextMap() {
			if s, ok := value.(string); ok {
				require.NotContains(t, s, secretPart)
			}
		}
	}
	audits := f.logs.FilterMessage("robot mutation").All()
	require.Len(t, audits, 1)
	require.Equal(t, "create", audits[0].ContextMap()["action"])
	require.Equal(t, id, audits[0].ContextMap()["robotID"])

	t.Run("a retry after a lost response is a conflict", func(t *testing.T) {
		w := f.do(t, "alice", http.MethodPost, base, `{"name":"deployer","role":"viewer"}`)
		require.Equal(t, http.StatusConflict, w.Code)
		require.Equal(t, robots.ReasonAlreadyExists, apiError(t, w).Details["reason"])
	})
	t.Run("get and list never show the token", func(t *testing.T) {
		w := f.do(t, "victor", http.MethodGet, base+"/deployer", "")
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "token")
		w = f.do(t, "victor", http.MethodGet, base, "")
		require.Equal(t, http.StatusOK, w.Code)
		list := decode[api.RobotListResponse](t, w)
		require.Equal(t, 1, list.Total)
		require.NotContains(t, w.Body.String(), "capp_rbt_")
	})
}

func TestCreateDefaultsAndValidation(t *testing.T) {
	f := newFixture(t, nil)
	w := f.do(t, "alice", http.MethodPost, base, `{"name":"plain","role":"viewer"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	expires, err := time.Parse(time.RFC3339, decode[api.RobotWithToken](t, w).ExpiresAt)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(90*24*time.Hour), expires, time.Minute, "defaultTTLDays applies")

	for name, body := range map[string]string{
		"not json":          `{`,
		"bad name":          `{"name":"Not_DNS","role":"editor"}`,
		"long name":         `{"name":"` + strings.Repeat("a", 64) + `","role":"editor"}`,
		"operator role":     `{"name":"x","role":"operator"}`,
		"no role":           `{"name":"x"}`,
		"zero ttl":          `{"name":"x","role":"editor","ttlDays":0}`,
		"ttl over max":      `{"name":"x","role":"editor","ttlDays":366}`,
		"long description":  `{"name":"x","role":"editor","description":"` + strings.Repeat("d", 257) + `"}`,
		"control character": `{"name":"x","role":"editor","description":"a\nb"}`,
	} {
		t.Run(name, func(t *testing.T) {
			w := f.do(t, "alice", http.MethodPost, base, body)
			require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		})
	}
}

func TestCreateLimit(t *testing.T) {
	// Expired and orphaned robots count toward the limit.
	f := newFixture(t, nil,
		storedRobot("a", "uid-a", time.Now().Add(time.Hour), 1),
		storedRobot("b", "old-uid", time.Now().Add(time.Hour), 1),
		storedRobot("c", "uid-a", time.Now().Add(-time.Hour), 1),
	)
	w := f.do(t, "alice", http.MethodPost, base, `{"name":"d","role":"editor"}`)
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, robots.ReasonLimitReached, apiError(t, w).Details["reason"])
}

func TestListFlags(t *testing.T) {
	other := authorization.RobotSecret(authorization.Robot{Cluster: "c1", Namespace: "team-b", NamespaceUID: "uid-b", Name: "elsewhere", Role: "editor", ExpiresAt: time.Now().Add(time.Hour)}, policyNamespace, robottoken.Hash("x"))
	f := newFixture(t, nil,
		storedRobot("current", "uid-a", time.Now().Add(time.Hour), 1),
		storedRobot("orphan", "old-uid", time.Now().Add(time.Hour), 1),
		storedRobot("stale", "uid-a", time.Now().Add(-time.Hour), 1),
		other,
	)
	w := f.do(t, "victor", http.MethodGet, base, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	list := decode[api.RobotListResponse](t, w)
	require.Equal(t, 3, list.Total, "robots of other namespaces are not listed")
	flags := map[string][2]bool{}
	for _, robot := range list.Items {
		flags[robot.Name] = [2]bool{robot.Expired, robot.Orphaned}
	}
	require.Equal(t, map[string][2]bool{"current": {false, false}, "orphan": {false, true}, "stale": {true, false}}, flags)
}

func TestRotate(t *testing.T) {
	stored := storedRobot("deployer", "uid-a", time.Now().Add(time.Hour), 400)
	f := newFixture(t, nil, stored, storedRobot("orphan", "old-uid", time.Now().Add(time.Hour), 1))

	w := f.do(t, "alice", http.MethodPost, base+"/deployer/rotate", "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	rotated := decode[api.RobotWithToken](t, w)
	expires, err := time.Parse(time.RFC3339, rotated.ExpiresAt)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(365*24*time.Hour), expires, time.Minute, "a stored ttl over the max is capped")

	_, secretPart, ok := robottoken.Parse(rotated.Token)
	require.True(t, ok)
	var secret corev1.Secret
	require.NoError(t, f.origin.Get(t.Context(), client.ObjectKeyFromObject(stored), &secret))
	_, hash, ok := authorization.ParseRobot(&secret)
	require.True(t, ok)
	require.Equal(t, robottoken.Hash(secretPart), hash, "the old hash is replaced")
	require.Equal(t, "alice", secret.Annotations[authorization.RobotCreatedByAnnotation], "rotate keeps the identity")

	w = f.do(t, "alice", http.MethodPost, base+"/deployer/rotate", `{"ttlDays":7}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	expires, err = time.Parse(time.RFC3339, decode[api.RobotWithToken](t, w).ExpiresAt)
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().Add(7*24*time.Hour), expires, time.Minute)

	w = f.do(t, "alice", http.MethodPost, base+"/deployer/rotate", `{"ttlDays":999}`)
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = f.do(t, "alice", http.MethodPost, base+"/orphan/rotate", "")
	require.Equal(t, http.StatusConflict, w.Code)
	require.Equal(t, robots.ReasonOrphaned, apiError(t, w).Details["reason"])

	w = f.do(t, "alice", http.MethodPost, base+"/missing/rotate", "")
	require.Equal(t, http.StatusNotFound, w.Code)
}

func TestRotateConflict(t *testing.T) {
	stored := storedRobot("deployer", "uid-a", time.Now().Add(time.Hour), 1)
	f := newFixture(t, &interceptor.Funcs{Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
		return k8serrors.NewConflict(schema.GroupResource{Resource: "secrets"}, stored.Name, nil)
	}}, stored)
	w := f.do(t, "alice", http.MethodPost, base+"/deployer/rotate", "")
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "capp_rbt_", "no token is returned when the rotate did not land")
}

func TestDelete(t *testing.T) {
	f := newFixture(t, nil, storedRobot("deployer", "uid-a", time.Now().Add(time.Hour), 1), storedRobot("other", "uid-a", time.Now().Add(time.Hour), 1))
	w := f.do(t, "alice", http.MethodDelete, base+"/deployer", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	w = f.do(t, "alice", http.MethodGet, base+"/deployer", "")
	require.Equal(t, http.StatusNotFound, w.Code)
	w = f.do(t, "alice", http.MethodDelete, base+"/deployer", "")
	require.Equal(t, http.StatusNotFound, w.Code, "a repeated delete is a 404")
	// An operator with no namespace role can revoke.
	w = f.do(t, "operator", http.MethodDelete, base+"/other", "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
}

func TestWhoMayCallWhat(t *testing.T) {
	f := newFixture(t, nil, storedRobot("deployer", "uid-a", time.Now().Add(time.Hour), 1))
	for _, tc := range []struct {
		user, method, path, body string
		allowed                  bool
	}{
		{"alice", http.MethodGet, base, "", true},
		{"victor", http.MethodGet, base, "", true},
		{"victor", http.MethodGet, base + "/deployer", "", true},
		{"victor", http.MethodPost, base, `{"name":"x","role":"viewer"}`, false},
		{"victor", http.MethodPost, base + "/deployer/rotate", "", false},
		{"victor", http.MethodDelete, base + "/deployer", "", false},
		{"operator", http.MethodGet, base, "", true},
		{"operator", http.MethodGet, base + "/deployer", "", true},
		{"operator", http.MethodPost, base, `{"name":"x","role":"viewer"}`, false},
		{"operator", http.MethodPost, base + "/deployer/rotate", "", false},
		{"stranger", http.MethodGet, base, "", false},
		{"stranger", http.MethodDelete, base + "/deployer", "", false},
		{"alice", http.MethodGet, "/api/v1/clusters/c1/namespaces/team-b/robots", "", false},
	} {
		t.Run(tc.user+" "+tc.method+" "+tc.path, func(t *testing.T) {
			w := f.do(t, tc.user, tc.method, tc.path, tc.body)
			denied := w.Code == http.StatusForbidden && apiError(t, w).Details["reason"] == apierrors.ReasonPolicyDenied
			require.Equal(t, !tc.allowed, denied, "%d %s", w.Code, w.Body.String())
		})
	}
}

func TestStorageErrors(t *testing.T) {
	f := newFixture(t, &interceptor.Funcs{List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
		return k8serrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, "", nil)
	}})
	// The origin's 403 is the backend's missing RBAC, not the caller's.
	w := f.do(t, "alice", http.MethodGet, base, "")
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
}
