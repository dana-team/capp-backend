package policy_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware"
	requestpolicy "github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/robottoken"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const robotNamespacePath = "/api/v1/clusters/:cluster/namespaces/:namespace"

type robotFixture struct {
	role, namespaceUID string
	expiresAt          time.Time
}

// robotStore runs a robot store over one robot "deployer" of c1/team-a.
func robotStore(t *testing.T, f robotFixture, run bool) (*authorization.RobotStore, string) {
	t.Helper()
	r := authorization.Robot{
		Cluster: "c1", Namespace: "team-a", NamespaceUID: "namespace-uid", Name: "deployer", Role: authorization.RoleEditor,
		CreatedBy: "alice", ExpiresAt: time.Now().Add(time.Hour), TTLDays: 1,
	}
	if f.role != "" {
		r.Role = f.role
	}
	if f.namespaceUID != "" {
		r.NamespaceUID = f.namespaceUID
	}
	if !f.expiresAt.IsZero() {
		r.ExpiresAt = f.expiresAt
	}
	token, hash, err := robottoken.New(robottoken.ID(r.Cluster, r.Namespace, r.Name))
	require.NoError(t, err)
	store, err := authorization.NewRobotStore(fake.NewClientset(authorization.RobotSecret(r, "capp-system", hash)), map[string]string{"c1": "capp-system", "c2": "capp-system"})
	require.NoError(t, err)
	if run {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- store.Run(ctx) }()
		t.Cleanup(func() { cancel(); require.NoError(t, <-done) })
		require.Eventually(t, func() bool {
			synced, _ := store.Health()
			return synced["c1"] && synced["c2"]
		}, 5*time.Second, time.Millisecond)
	}
	return store, token
}

// noUpstream fails the test if any AuthManager sees a request.
func noUpstream(t *testing.T) *testutil.MockAuthManager {
	return &testutil.MockAuthManager{AuthenticateFn: func(context.Context, string, *http.Request) (auth.ClusterCredential, error) {
		t.Error("a robot token reached AuthManager.Authenticate")
		return auth.ClusterCredential{}, auth.ErrUnauthenticated
	}}
}

func twoClusterManager(t *testing.T) *testutil.MockClusterManager {
	t.Helper()
	mgr := policyManager(t, nil)
	clients := map[string]*cluster.ClusterClient{}
	for _, name := range []string{"c1", "c2"} {
		cc := &cluster.ClusterClient{Meta: cluster.ClusterMeta{Name: name}}
		cc.SetHealthy(true)
		clients[name] = cc
	}
	mgr.GetFn = func(name string) (*cluster.ClusterClient, error) {
		if cc, ok := clients[name]; ok {
			return cc, nil
		}
		return nil, cluster.ErrClusterNotFound
	}
	mgr.ListFn = func() []cluster.ClusterMeta { return []cluster.ClusterMeta{{Name: "c1"}, {Name: "c2"}} }
	return mgr
}

// addReadyTeamB adds a Ready team-b, whose policy grants editor to a group and
// whose namespace UID equals the robot's stored one. Only the robot's own
// namespace check then keeps a team-a robot out of team-b, so the "other
// namespace", migration and discovery cases fail without it.
func addReadyTeamB(t *testing.T, store *authorization.Store, observations *fake.Clientset) {
	t.Helper()
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-b", UID: "namespace-uid", Labels: map[string]string{consts.ManagedNameSpaceLabelKey: consts.ManagedLabelValue}}}
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
		Name: authorization.PolicyName("c1", "team-b"), Namespace: "capp-system", UID: "policy-b-uid", ResourceVersion: "1",
		Labels:      map[string]string{"rcs.dana.io/authorization": "backend-policy"},
		Annotations: map[string]string{authorization.NamespaceUIDAnnotation: "namespace-uid"},
	}, Data: map[string]string{"policy.json": `{"version":1,"namespace":"team-b","bindings":[{"kind":"Group","name":"developers","role":"editor"}]}`}}
	_, err := observations.CoreV1().Namespaces().Create(t.Context(), ns, metav1.CreateOptions{})
	require.NoError(t, err)
	_, err = observations.CoreV1().ConfigMaps(cm.Namespace).Create(t.Context(), cm, metav1.CreateOptions{})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return store.Lookup("team-b").Ready() }, 5*time.Second, time.Millisecond)
}

func robotRouter(t *testing.T, am auth.AuthManager, mode string, robots *authorization.RobotStore, policy func(*corev1.ConfigMap, *corev1.Namespace), operatorUsers []string, logger *zap.Logger) *gin.Engine {
	t.Helper()
	store, observations := policyStore(t, policy)
	addReadyTeamB(t, store, observations)
	target := requestpolicy.Target{Store: store, ExecutionClient: testutil.FakeClient(t), OperatorUsers: operatorUsers}
	rules, err := requestpolicy.NewRoutes("")
	require.NoError(t, err)
	var opts []requestpolicy.Option
	if robots != nil {
		opts = append(opts, requestpolicy.WithRobots(robots))
	}
	r := gin.New()
	r.Use(middleware.Logging(logger), requestpolicy.New(am, mode, twoClusterManager(t), rules, map[string]requestpolicy.Target{"c1": target, "c2": target}, logger, opts...))
	execute := func(c *gin.Context) {
		if requestpolicy.RequireExecution(c) {
			c.Status(http.StatusNoContent)
		}
	}
	r.GET(robotNamespacePath+"/configmaps/:name", execute)
	r.DELETE(robotNamespacePath+"/configmaps/:name", execute)
	r.GET(robotNamespacePath, func(c *gin.Context) {
		if _, _, ok := requestpolicy.RequireNamespaceAccess(c); ok {
			c.Status(http.StatusNoContent)
		}
	})
	r.PUT(robotNamespacePath, func(c *gin.Context) {
		if _, _, ok := requestpolicy.RequireNamespaceAccess(c); ok {
			c.Status(http.StatusNoContent)
		}
	})
	r.POST(robotNamespacePath+"/capps/:name/migrate", func(c *gin.Context) {
		if _, _, ok := requestpolicy.PrepareMigration(c, c.Query("cluster"), c.Query("namespace")); ok {
			c.Status(http.StatusNoContent)
		}
	})
	r.GET("/api/v1/clusters", func(c *gin.Context) {
		if _, _, ok := requestpolicy.RequireDiscovery(c, ""); !ok {
			return
		}
		visible := []string{}
		for _, name := range []string{"c1", "c2"} {
			states, operator, ok := requestpolicy.RequireDiscovery(c, name)
			if !ok {
				return
			}
			if operator || len(states) != 0 {
				visible = append(visible, name)
			}
		}
		c.JSON(http.StatusOK, visible)
	})
	r.GET("/api/v1/clusters/:cluster/namespaces", func(c *gin.Context) {
		states, _, ok := requestpolicy.RequireDiscovery(c, c.Param("cluster"))
		if !ok {
			return
		}
		names := []string{}
		for _, state := range states {
			names = append(names, state.Namespace.Name)
		}
		c.JSON(http.StatusOK, names)
	})
	r.GET("/api/v1/clusters/:cluster/configmaps", func(c *gin.Context) {
		names, err := requestpolicy.AggregateNamespaces(c)
		if err != nil {
			apierrors.Respond(c, err)
			return
		}
		c.JSON(http.StatusOK, names)
	})
	return r
}

func bearer(r http.Handler, method, path, token string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestRobotAuthorization(t *testing.T) {
	const ns = "/api/v1/clusters/c1/namespaces/team-a"
	editor, editorToken := robotStore(t, robotFixture{}, true)
	viewer, viewerToken := robotStore(t, robotFixture{role: authorization.RoleViewer}, true)
	stale, staleToken := robotStore(t, robotFixture{namespaceUID: "old-uid"}, true)
	// A User binding named like the robot grants the robot nothing.
	userNamedLikeRobot := func(cm *corev1.ConfigMap, _ *corev1.Namespace) {
		cm.Data["policy.json"] = `{"version":1,"namespace":"team-a","bindings":[{"kind":"User","name":"robot:team-a/deployer","role":"editor"}]}`
	}
	for _, tc := range []struct {
		name, method, path string
		robots             *authorization.RobotStore
		token              string
		policy             func(*corev1.ConfigMap, *corev1.Namespace)
		operators          []string
		status             int
		reason             string
	}{
		{name: "editor reads own namespace", method: http.MethodGet, path: ns + "/configmaps/x", robots: editor, token: editorToken, status: http.StatusNoContent},
		{name: "editor writes own namespace", method: http.MethodDelete, path: ns + "/configmaps/x", robots: editor, token: editorToken, status: http.StatusNoContent},
		{name: "editor reads namespace detail", method: http.MethodGet, path: ns, robots: editor, token: editorToken, status: http.StatusNoContent},
		{name: "viewer reads", method: http.MethodGet, path: ns + "/configmaps/x", robots: viewer, token: viewerToken, status: http.StatusNoContent},
		{name: "viewer cannot write", method: http.MethodDelete, path: ns + "/configmaps/x", robots: viewer, token: viewerToken, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "viewer with same-named user binding cannot write", method: http.MethodDelete, path: ns + "/configmaps/x", robots: viewer, token: viewerToken, policy: userNamedLikeRobot, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "other namespace", method: http.MethodGet, path: "/api/v1/clusters/c1/namespaces/team-b/configmaps/x", robots: editor, token: editorToken, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "other cluster", method: http.MethodGet, path: "/api/v1/clusters/c2/namespaces/team-a/configmaps/x", robots: editor, token: editorToken, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "recreated namespace", method: http.MethodGet, path: ns + "/configmaps/x", robots: stale, token: staleToken, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "administration", method: http.MethodPut, path: ns, robots: editor, token: editorToken, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "listed as operator user is still no operator", method: http.MethodPut, path: ns, robots: editor, token: editorToken, operators: []string{"robot:team-a/deployer"}, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "migration to another cluster", method: http.MethodPost, path: ns + "/capps/x/migrate?cluster=c2&namespace=team-a", robots: editor, token: editorToken, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "migration to another namespace", method: http.MethodPost, path: ns + "/capps/x/migrate?cluster=c1&namespace=team-b", robots: editor, token: editorToken, status: http.StatusForbidden, reason: apierrors.ReasonPolicyDenied},
		{name: "robots disabled", method: http.MethodGet, path: ns + "/configmaps/x", token: editorToken, status: http.StatusUnauthorized},
		{name: "malformed robot token", method: http.MethodGet, path: ns + "/configmaps/x", robots: editor, token: "capp_rbt_garbage", status: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, mode := range []string{config.AuthModePassthrough, config.AuthModeLDAP, config.AuthModeOpenShift} {
				r := robotRouter(t, noUpstream(t), mode, tc.robots, tc.policy, tc.operators, zap.NewNop())
				w := bearer(r, tc.method, tc.path, tc.token)
				require.Equal(t, tc.status, w.Code, "%s: %s", mode, w.Body.String())
				if tc.reason != "" {
					requirePolicyError(t, w, apierrors.CodeForbidden, tc.reason)
				}
			}
		})
	}
}

func TestRobotDiscovery(t *testing.T) {
	robots, token := robotStore(t, robotFixture{}, true)
	for _, mode := range []string{config.AuthModePassthrough, config.AuthModeLDAP} {
		t.Run(mode, func(t *testing.T) {
			r := robotRouter(t, noUpstream(t), mode, robots, nil, nil, zap.NewNop())
			var names []string
			w := bearer(r, http.MethodGet, "/api/v1/clusters", token)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &names))
			require.Equal(t, []string{"c1"}, names, "only its own cluster")

			w = bearer(r, http.MethodGet, "/api/v1/clusters/c1/namespaces", token)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &names))
			require.Equal(t, []string{"team-a"}, names)

			w = bearer(r, http.MethodGet, "/api/v1/clusters/c2/namespaces", token)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &names))
			require.Empty(t, names, "nothing on another cluster")

			w = bearer(r, http.MethodGet, "/api/v1/clusters/c1/configmaps", token)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &names))
			require.Equal(t, []string{"team-a"}, names)
		})
	}
}

func TestRobotVerificationErrors(t *testing.T) {
	const path = "/api/v1/clusters/c1/namespaces/team-a/configmaps/x"
	expired, expiredToken := robotStore(t, robotFixture{expiresAt: time.Now().Add(-time.Minute)}, true)
	unsynced, unsyncedToken := robotStore(t, robotFixture{}, false)
	running, _ := robotStore(t, robotFixture{}, true)
	unknown, _, err := robottoken.New(robottoken.ID("c1", "team-a", "nobody"))
	require.NoError(t, err)
	for _, tc := range []struct {
		name    string
		robots  *authorization.RobotStore
		token   string
		status  int
		message string
		reason  string
	}{
		{name: "expired", robots: expired, token: expiredToken, status: http.StatusUnauthorized, message: "token has expired"},
		{name: "unknown id", robots: running, token: unknown, status: http.StatusUnauthorized, message: "request is not authenticated"},
		{name: "unsynced", robots: unsynced, token: unsyncedToken, status: http.StatusServiceUnavailable, reason: apierrors.ReasonPolicyUnavailable},
		{name: "unsynced unknown id", robots: unsynced, token: unknown, status: http.StatusServiceUnavailable, reason: apierrors.ReasonPolicyUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			core, logs := observer.New(zap.InfoLevel)
			r := robotRouter(t, noUpstream(t), config.AuthModePassthrough, tc.robots, nil, nil, zap.New(core))
			w := bearer(r, http.MethodGet, path, tc.token)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			var response struct {
				Error apierrors.APIError `json:"error"`
			}
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
			if tc.message != "" {
				require.Equal(t, tc.message, response.Error.Message)
			}
			if tc.reason != "" {
				require.Equal(t, tc.reason, response.Error.Details["reason"])
			}
			for _, entry := range logs.All() {
				for _, value := range entry.ContextMap() {
					if s, ok := value.(string); ok {
						require.NotContains(t, s, tc.token, "the token is never logged")
					}
				}
			}
		})
	}
}

func TestRobotAudit(t *testing.T) {
	robots, token := robotStore(t, robotFixture{}, true)
	core, logs := observer.New(zap.InfoLevel)
	r := robotRouter(t, noUpstream(t), config.AuthModeLDAP, robots, nil, nil, zap.New(core))
	w := bearer(r, http.MethodGet, "/api/v1/clusters/c1/namespaces/team-a/configmaps/x", token)
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	audits := logs.FilterMessage("authorization decision").All()
	require.Len(t, audits, 1)
	fields := audits[0].ContextMap()
	require.Equal(t, "robot:team-a/deployer", fields["caller"])
	require.Equal(t, "robot", fields["authProvider"])
	require.Equal(t, "robot:c1", fields["identityAuthority"])
	require.Equal(t, "allowed", fields["outcome"])
}

func robotAuthCounts(t *testing.T) map[string]float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	require.NoError(t, err)
	counts := map[string]float64{}
	for _, family := range families {
		if family.GetName() != "capp_backend_robot_auth_total" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "result" {
					counts[label.GetValue()] = metric.GetCounter().GetValue()
				}
			}
		}
	}
	return counts
}

func TestRobotAuthMetric(t *testing.T) {
	const path = "/api/v1/clusters/c1/namespaces/team-a/configmaps/x"
	running, token := robotStore(t, robotFixture{}, true)
	expired, expiredToken := robotStore(t, robotFixture{expiresAt: time.Now().Add(-time.Minute)}, true)
	unsynced, unsyncedToken := robotStore(t, robotFixture{}, false)
	before := robotAuthCounts(t)
	for _, tc := range []struct {
		robots *authorization.RobotStore
		token  string
	}{{running, token}, {running, "capp_rbt_bad"}, {expired, expiredToken}, {unsynced, unsyncedToken}} {
		bearer(robotRouter(t, noUpstream(t), config.AuthModeLDAP, tc.robots, nil, nil, zap.NewNop()), http.MethodGet, path, tc.token)
	}
	after := robotAuthCounts(t)
	for _, result := range []string{"ok", "invalid", "expired", "unavailable"} {
		require.InDelta(t, before[result]+1, after[result], 0, result)
	}
}
