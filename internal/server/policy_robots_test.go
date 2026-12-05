package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources/cluster/namespaces"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/namespaced/robots"
	"github.com/dana-team/capp-backend/internal/robottoken"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// TestRobotRouteWalk sends a robot token to every registered route. The only
// routes that let it through are namespace-scoped routes on its own namespace
// whose rule allows its role, plus discovery and aggregate routes (which then
// show only its namespace, see the policy package tests). Everything else,
// robot management included, is POLICY_DENIED.
func TestRobotRouteWalk(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	assignment, err := (authorization.Policy{Version: authorization.PolicySchemaVersion, Namespace: "team-a", Bindings: []authorization.Binding{}}).ConfigMap("c1", "policies", nil, nil)
	require.NoError(t, err)
	assignment.Annotations = map[string]string{authorization.NamespaceUIDAnnotation: "uid-a"}
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "team-a", UID: "uid-a", Labels: map[string]string{consts.ManagedNameSpaceLabelKey: consts.ManagedLabelValue}}}
	observations := fake.NewClientset(assignment, ns)
	store, err := authorization.NewStore(observations, observations, authorization.StoreOptions{ClusterName: "c1", PolicyNamespace: "policies"})
	require.NoError(t, err)
	go func() { _ = store.Run(ctx) }()

	tokens := map[string]string{}
	secrets := make([]corev1.Secret, 0, 2)
	for _, role := range []string{authorization.RoleViewer, authorization.RoleEditor} {
		robot := authorization.Robot{Cluster: "c1", Namespace: "team-a", NamespaceUID: "uid-a", Name: role + "-bot", Role: role, ExpiresAt: time.Now().Add(time.Hour), TTLDays: 1}
		token, hash, err := robottoken.New(robottoken.ID("c1", "team-a", robot.Name))
		require.NoError(t, err)
		tokens[role] = token
		secrets = append(secrets, *authorization.RobotSecret(robot, "policies", hash))
	}
	robotClient := fake.NewClientset(&secrets[0], &secrets[1])
	robotStore, err := authorization.NewRobotStore(robotClient, map[string]string{"c1": "policies"})
	require.NoError(t, err)
	go func() { _ = robotStore.Run(ctx) }()
	require.Eventually(t, func() bool {
		synced, _ := robotStore.Health()
		return store.Health().Synced && synced["c1"]
	}, 5*time.Second, time.Millisecond)

	cc := &cluster.ClusterClient{Meta: cluster.ClusterMeta{Name: "c1"}}
	cc.SetHealthy(true)
	boundary, err := cluster.New(nil, nil, zap.NewNop())
	require.NoError(t, err)
	mgr := &testutil.MockClusterManager{
		GetFn: func(name string) (*cluster.ClusterClient, error) {
			if name != "c1" {
				return nil, cluster.ErrClusterNotFound
			}
			return cc, nil
		},
		ListFn:               func() []cluster.ClusterMeta { return []cluster.ClusterMeta{{Name: "c1", Healthy: true}} },
		IsNamespaceAllowedFn: boundary.IsNamespaceAllowed,
	}
	noUpstream := &testutil.MockAuthManager{AuthenticateFn: func(context.Context, string, *http.Request) (auth.ClusterCredential, error) {
		t.Error("a robot token reached AuthManager.Authenticate")
		return auth.ClusterCredential{}, auth.ErrUnauthenticated
	}}
	rules, err := policy.NewRoutes("")
	require.NoError(t, err)
	logger := zap.NewNop()
	engine := gin.New()
	engine.Use(middleware.Recovery(logger), policy.New(noUpstream, config.AuthModeLDAP, mgr, rules,
		map[string]policy.Target{"c1": {Store: store, ExecutionClient: testutil.FakeClient(t)}}, logger, policy.WithRobots(robotStore)))
	engine.GET("/api/v1/clusters", listClusters(mgr))
	engine.GET("/api/v1/clusters/:cluster", getCluster(mgr))
	registry := policyRegistry(t, true)
	registry.Register(namespaces.NewWithAdministration(logger, nil))
	registry.Register(robots.New(logger, config.RobotsConfig{Enabled: true, DefaultTTLDays: 1, MaxTTLDays: 1, MaxPerNamespace: 5},
		map[string]robots.Target{"c1": {Client: testutil.FakeClient(t), PolicyNamespace: "policies"}}))
	registry.Mount(engine.Group("/api/v1/clusters/:cluster"))

	fill := strings.NewReplacer(":cluster", "c1", ":namespace", "team-a", ":revision", "1", ":metric", "m", ":name", "x")
	checked := 0
	for _, route := range engine.Routes() {
		rule, exists := rules.Lookup(route.Method, route.Path)
		require.True(t, exists, "%s %s must have a policy rule", route.Method, route.Path)
		if rule.Category == policy.Public {
			continue
		}
		for role, token := range tokens {
			want := false
			switch rule.Category {
			case policy.Namespace, policy.Migration:
				want = slices.Contains(rule.AllowedRoles, role)
			case policy.Discovery, policy.Aggregate:
				want = true
			}
			req := httptest.NewRequest(route.Method, fill.Replace(route.Path), strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			var response struct {
				Error apierrors.APIError `json:"error"`
			}
			_ = json.Unmarshal(w.Body.Bytes(), &response)
			denied := w.Code == http.StatusForbidden && response.Error.Details["reason"] == apierrors.ReasonPolicyDenied
			require.Equal(t, !want, denied, "%s robot: %s %s answered %d %s", role, route.Method, route.Path, w.Code, w.Body.String())
			require.NotEqual(t, http.StatusUnauthorized, w.Code, "%s %s", route.Method, route.Path)
			checked++
		}
	}
	t.Logf("checked %d route/role pairs", checked)
	require.Greater(t, checked, 100, "the walk must cover the registered API")

	// The same tokens on another namespace are denied everywhere.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/clusters/c1/namespaces/team-b/configmaps", nil)
	req.Header.Set("Authorization", "Bearer "+tokens[authorization.RoleEditor])
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	require.Equal(t, http.StatusForbidden, w.Code)
}
