package namespaces

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/testutil"
	monitoringv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func testServiceMonitorOptions() *ServiceMonitorOptions {
	return &ServiceMonitorOptions{Port: "http-usermetric", Path: "/metrics", Interval: "30s", Labels: map[string]string{"release": "prometheus"}}
}

func getServiceMonitor(t *testing.T, c client.Client, namespace string) *monitoringv1.ServiceMonitor {
	t.Helper()
	sm := &monitoringv1.ServiceMonitor{}
	require.NoError(t, c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: ServiceMonitorName}, sm))
	return sm
}

func requireNoServiceMonitor(t *testing.T, c client.Client, namespace string) {
	t.Helper()
	err := c.Get(t.Context(), client.ObjectKey{Namespace: namespace, Name: ServiceMonitorName}, &monitoringv1.ServiceMonitor{})
	require.True(t, k8serrors.IsNotFound(err), "want no ServiceMonitor, got %v", err)
}

func requireDesiredServiceMonitor(t *testing.T, sm *monitoringv1.ServiceMonitor) {
	t.Helper()
	require.Equal(t, consts.ManagedLabelValue, sm.Labels[consts.ManagedLabelKey])
	require.Equal(t, "prometheus", sm.Labels["release"])
	require.Equal(t, map[string]string{"networking.internal.knative.dev/serviceType": "Private"}, sm.Spec.Selector.MatchLabels)
	require.Empty(t, sm.Spec.NamespaceSelector.MatchNames, "the ServiceMonitor must select its own namespace only")
	require.False(t, sm.Spec.NamespaceSelector.Any)
	require.Len(t, sm.Spec.Endpoints, 1)
	require.Equal(t, "http-usermetric", sm.Spec.Endpoints[0].Port)
	require.Equal(t, "/metrics", sm.Spec.Endpoints[0].Path)
	require.Equal(t, monitoringv1.Duration("30s"), sm.Spec.Endpoints[0].Interval)
}

// failServiceMonitorCreate makes the first ServiceMonitor create fail, as a
// cluster without the CRD or a missing RBAC verb would.
func failServiceMonitorCreate() interceptor.Funcs {
	failed := false
	return interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		if _, ok := obj.(*monitoringv1.ServiceMonitor); ok && !failed {
			failed = true
			return errors.New("no matches for kind ServiceMonitor")
		}
		return c.Create(ctx, obj, opts...)
	}}
}

func TestServiceMonitorEnsure(t *testing.T) {
	t.Run("nil options write nothing", func(t *testing.T) {
		c := testutil.FakeClient(t)
		var opts *ServiceMonitorOptions
		require.NoError(t, opts.ensure(t.Context(), c, "team-a"))
		requireNoServiceMonitor(t, c, "team-a")
	})

	t.Run("creates", func(t *testing.T) {
		c := testutil.FakeClient(t)
		require.NoError(t, testServiceMonitorOptions().ensure(t.Context(), c, "team-a"))
		requireDesiredServiceMonitor(t, getServiceMonitor(t, c, "team-a"))
	})

	t.Run("unchanged is not written", func(t *testing.T) {
		updates := 0
		c := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{Update: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
			updates++
			return c.Update(ctx, obj, opts...)
		}})
		require.NoError(t, testServiceMonitorOptions().ensure(t.Context(), c, "team-a"))
		require.NoError(t, testServiceMonitorOptions().ensure(t.Context(), c, "team-a"))
		require.Zero(t, updates)
	})

	t.Run("drift is repaired and foreign labels kept", func(t *testing.T) {
		existing := testServiceMonitorOptions().build("team-a")
		existing.Labels["other"] = "keep"
		existing.Spec.Endpoints[0].Port = "http"
		c := testutil.FakeClient(t, existing)
		require.NoError(t, testServiceMonitorOptions().ensure(t.Context(), c, "team-a"))
		sm := getServiceMonitor(t, c, "team-a")
		requireDesiredServiceMonitor(t, sm)
		require.Equal(t, "keep", sm.Labels["other"])
	})

	t.Run("unmanaged object of that name is left alone", func(t *testing.T) {
		foreign := &monitoringv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Name: ServiceMonitorName, Namespace: "team-a"}}
		c := testutil.FakeClient(t, foreign)
		err := testServiceMonitorOptions().ensure(t.Context(), c, "team-a")
		require.ErrorContains(t, err, "not managed by capp-backend")
		require.Empty(t, getServiceMonitor(t, c, "team-a").Spec.Endpoints)
	})
}

func serviceMonitorEngine(t *testing.T, admin client.Client, opts *ServiceMonitorOptions) *testutil.EngineHelper {
	t.Helper()
	return testutil.NewEngineHelperWithAdmin(t, testutil.FakeClientAllowSAR(t), admin,
		cluster.ClusterMeta{Name: "prod"}, New(zap.NewNop()).WithServiceMonitor(opts))
}

func TestKubernetesCreateWritesServiceMonitor(t *testing.T) {
	admin := testutil.FakeClient(t)
	w := serviceMonitorEngine(t, admin, testServiceMonitorOptions()).PostJSON("/namespaces", CreateNamespaceRequest{Name: "new-ns"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	requireDesiredServiceMonitor(t, getServiceMonitor(t, admin, "new-ns"))
}

func TestKubernetesCreateWithoutServiceMonitor(t *testing.T) {
	admin := testutil.FakeClient(t)
	w := serviceMonitorEngine(t, admin, nil).PostJSON("/namespaces", CreateNamespaceRequest{Name: "new-ns"})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	requireNoServiceMonitor(t, admin, "new-ns")
}

func TestKubernetesServiceMonitorFailureIsRepairedByPut(t *testing.T) {
	admin := testutil.FakeClientWithInterceptors(t, failServiceMonitorCreate())
	e := serviceMonitorEngine(t, admin, testServiceMonitorOptions())
	users := []string{"alice"}

	w := e.PostJSON("/namespaces", CreateNamespaceRequest{Name: "new-ns", Users: &users})
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), "a PUT of the namespace writes it")
	require.NotContains(t, w.Body.String(), "no matches for kind")
	requireNoServiceMonitor(t, admin, "new-ns")

	// A repeated create cannot finish it: the namespace exists.
	w = e.PostJSON("/namespaces", CreateNamespaceRequest{Name: "new-ns", Users: &users})
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())

	w = e.PutJSON("/namespaces/new-ns", UpdateNamespaceRequest{Users: &users})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	requireDesiredServiceMonitor(t, getServiceMonitor(t, admin, "new-ns"))
}

func TestKubernetesPutSkipsUnmanagedNamespace(t *testing.T) {
	ns := managedNamespace("plain")
	ns.Labels = nil
	admin := testutil.FakeClient(t, ns)
	w := serviceMonitorEngine(t, admin, testServiceMonitorOptions()).PutJSON("/namespaces/plain", UpdateNamespaceRequest{})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	requireNoServiceMonitor(t, admin, "plain")
}

func TestKubernetesPatchDoesNotWriteServiceMonitor(t *testing.T) {
	admin := testutil.FakeClient(t, managedNamespace("my-ns"), existingRoleBinding("my-ns", []string{"bob"}))
	users := []string{"alice"}
	w := serviceMonitorEngine(t, admin, testServiceMonitorOptions()).PatchJSON("/namespaces/my-ns", PatchNamespaceRequest{Users: &users})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	requireNoServiceMonitor(t, admin, "my-ns")
}

func serviceMonitorPolicyRouter(t *testing.T, storage client.Client) http.Handler {
	t.Helper()
	store, err := authorization.NewStore(fake.NewClientset(), authorization.StoreOptions{PolicyNamespace: "capp-system"})
	require.NoError(t, err)
	return membershipRouterWith(t, storage, "operator", zap.NewNop(), nil, store, testServiceMonitorOptions())
}

func TestPolicyCreateWritesServiceMonitorLast(t *testing.T) {
	var writes []string
	storage := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
		writes = append(writes, fmt.Sprintf("%T", obj))
		return c.Create(ctx, obj, opts...)
	}})
	w := membershipRequest(serviceMonitorPolicyRouter(t, storage), http.MethodPost, "", `{"name":"team-a"}`)
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	require.Equal(t, []string{"*v1.Namespace", "*v1.ConfigMap", "*v1.ServiceMonitor"}, writes)
	requireDesiredServiceMonitor(t, getServiceMonitor(t, storage, "team-a"))
}

func TestPolicyServiceMonitorFailureIsRepairedByPut(t *testing.T) {
	storage := testutil.FakeClientWithInterceptors(t, failServiceMonitorCreate())
	r := serviceMonitorPolicyRouter(t, storage)

	w := membershipRequest(r, http.MethodPost, "", `{"name":"team-a","users":["alice"]}`)
	require.Equal(t, http.StatusInternalServerError, w.Code, w.Body.String())
	requireCompletedSteps(t, w.Body.Bytes(), []string{"namespaceCreated", stepPolicySaved})
	requireNoServiceMonitor(t, storage, "team-a")

	w = membershipRequest(r, http.MethodPatch, "team-a", `{"users":["alice"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	requireNoServiceMonitor(t, storage, "team-a")

	w = membershipRequest(r, http.MethodPut, "team-a", `{"users":["alice"]}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	requireDesiredServiceMonitor(t, getServiceMonitor(t, storage, "team-a"))
}
