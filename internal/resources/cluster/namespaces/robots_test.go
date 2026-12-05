package namespaces

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/robottoken"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func namespaceRobot(cluster, namespace, name string) *corev1.Secret {
	return authorization.RobotSecret(authorization.Robot{
		Cluster: cluster, Namespace: namespace, NamespaceUID: "namespace-uid", Name: name, Role: authorization.RoleEditor,
		ExpiresAt: time.Now().Add(time.Hour), TTLDays: 1,
	}, "capp-system", robottoken.Hash(name))
}

// robotCleanupRouter is membershipRouter with robot cleanup enabled.
func robotCleanupRouter(t *testing.T, storage client.Client, logger *zap.Logger) *gin.Engine {
	t.Helper()
	store, err := authorization.NewStore(fake.NewClientset(), fake.NewClientset(), authorization.StoreOptions{ClusterName: "c1", PolicyNamespace: "capp-system"})
	require.NoError(t, err)
	admin, err := NewAdministration(storage, storage, "c1", "capp-system", nil, []string{"system:"})
	require.NoError(t, err)
	admin.EnableRobotCleanup()
	rules, err := policy.NewRoutes("")
	require.NoError(t, err)
	cc := &cluster.ClusterClient{Meta: cluster.ClusterMeta{Name: "c1"}}
	cc.SetHealthy(true)
	mgr := &testutil.MockClusterManager{
		GetFn:                func(string) (*cluster.ClusterClient, error) { return cc, nil },
		IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
	}
	identity := &testutil.MockAuthManager{AuthenticateFn: func(context.Context, string, *http.Request) (auth.ClusterCredential, error) {
		return auth.ClusterCredential{ImpersonateUser: "operator"}, nil
	}}
	r := gin.New()
	r.Use(policy.New(identity, config.AuthModePassthrough, mgr, rules, map[string]policy.Target{"c1": {Store: store, OperatorUsers: []string{"operator"}}}, logger))
	NewWithAdministration(logger, map[string]*Administration{"c1": admin}).RegisterRoutes(r.Group("/api/v1/clusters/:cluster"))
	return r
}

func TestDeleteManagedNamespaceDeletesRobots(t *testing.T) {
	ns, cm := membershipObjects(t, []authorization.Binding{})
	keepOtherNamespace := namespaceRobot("c1", "team-b", "deployer")
	keepOtherCluster := namespaceRobot("c2", "team-a", "deployer")
	storage := testutil.FakeClient(t, ns, cm, namespaceRobot("c1", "team-a", "deployer"), namespaceRobot("c1", "team-a", "reader"), keepOtherNamespace, keepOtherCluster)
	w := membershipRequest(robotCleanupRouter(t, storage, zap.NewNop()), http.MethodDelete, ns.Name, "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	var left corev1.SecretList
	require.NoError(t, storage.List(t.Context(), &left, client.InNamespace("capp-system")))
	names := make([]string, 0, len(left.Items))
	for _, secret := range left.Items {
		names = append(names, secret.Name)
	}
	require.ElementsMatch(t, []string{keepOtherNamespace.Name, keepOtherCluster.Name}, names)
}

func TestDeleteManagedNamespaceRobotCleanupIsBestEffort(t *testing.T) {
	ns, cm := membershipObjects(t, []authorization.Binding{})
	storage := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*corev1.SecretList); ok {
			return k8serrors.NewForbidden(corev1.Resource("secrets"), "", errors.New("private-cause"))
		}
		return c.List(ctx, list, opts...)
	}}, ns, cm, namespaceRobot("c1", "team-a", "deployer"))
	core, logs := observer.New(zap.InfoLevel)
	w := membershipRequest(robotCleanupRouter(t, storage, zap.New(core)), http.MethodDelete, ns.Name, "")
	require.Equal(t, http.StatusNoContent, w.Code, "a robot cleanup failure does not fail the namespace delete: %s", w.Body.String())
	warnings := logs.FilterMessage("namespace robots not deleted").All()
	require.Len(t, warnings, 1)
	require.NotContains(t, warnings[0].ContextMap()["reason"], "private-cause")
}

// A robot cleanup that hangs cannot hold the DELETE open: it runs after the
// namespace and policy deletes and gives up after robotCleanupTimeout.
func TestDeleteManagedNamespaceRobotCleanupIsBounded(t *testing.T) {
	previous := robotCleanupTimeout
	robotCleanupTimeout = 50 * time.Millisecond
	t.Cleanup(func() { robotCleanupTimeout = previous })
	ns, cm := membershipObjects(t, []authorization.Binding{})
	storage := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
		if _, ok := list.(*corev1.SecretList); ok {
			<-ctx.Done()
			return ctx.Err()
		}
		return c.List(ctx, list, opts...)
	}}, ns, cm, namespaceRobot("c1", "team-a", "deployer"))
	core, logs := observer.New(zap.InfoLevel)
	started := time.Now()
	w := membershipRequest(robotCleanupRouter(t, storage, zap.New(core)), http.MethodDelete, ns.Name, "")
	require.Equal(t, http.StatusNoContent, w.Code, w.Body.String())
	require.Less(t, time.Since(started), 5*time.Second)
	warnings := logs.FilterMessage("namespace robots not deleted").All()
	require.Len(t, warnings, 1)
	require.Equal(t, "timed out", warnings[0].ContextMap()["reason"])
	var policy corev1.ConfigMap
	require.NoError(t, storage.Get(t.Context(), client.ObjectKeyFromObject(cm), &policy), "the fixture policy has a finalizer")
	require.NotNil(t, policy.DeletionTimestamp, "the policy is deleted before the cleanup runs")
}
