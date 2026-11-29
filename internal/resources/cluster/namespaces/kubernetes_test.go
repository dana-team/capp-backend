package namespaces

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/testutil"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func managedNamespace(name string) *corev1.Namespace {
	return &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   name,
			Labels: map[string]string{consts.ManagedNameSpaceLabelKey: "true"},
		},
		Status: corev1.NamespaceStatus{Phase: corev1.NamespaceActive},
	}
}

func existingRoleBinding(nsName string, users []string) *rbacv1.RoleBinding { //nolint:unparam
	subjects := make([]rbacv1.Subject, 0, len(users))
	for _, u := range users {
		subjects = append(subjects, rbacv1.Subject{Kind: rbacv1.UserKind, Name: u})
	}
	return &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:            fmt.Sprintf("%s-capp-access", nsName),
			Namespace:       nsName,
			ResourceVersion: "1",
		},
		Subjects: subjects,
		RoleRef: rbacv1.RoleRef{
			APIGroup: "rbac.authorization.k8s.io",
			Kind:     clusterRoleKind,
			Name:     clusterRoleName,
		},
	}
}

func existingResourceQuota(nsName, cpu, memory string) *corev1.ResourceQuota {
	hard := corev1.ResourceList{}
	if cpu != "" {
		hard[corev1.ResourceRequestsCPU] = resource.MustParse(cpu)
	}
	if memory != "" {
		hard[corev1.ResourceRequestsMemory] = resource.MustParse(memory)
	}
	return &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{
			Name:            fmt.Sprintf("%s-quota", nsName),
			Namespace:       nsName,
			ResourceVersion: "1",
		},
		Spec: corev1.ResourceQuotaSpec{Hard: hard},
	}
}

// engine builds separate user and admin fake clients with SAR allowed.
// nolint:unparam
func engine(t *testing.T, meta cluster.ClusterMeta, adminObjects []client.Object, userObjects ...client.Object) *testutil.EngineHelper {
	return testutil.NewEngineHelperWithAdmin(t,
		testutil.FakeClientAllowSAR(t, userObjects...),
		testutil.FakeClientAllowSAR(t, adminObjects...),
		meta, New(zap.NewNop()))
}

// -- List (vanilla Kubernetes) tests --

func TestList_VanillaK8s_Success(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod", IsOpenShift: false},
		[]client.Object{managedNamespace("my-ns")})
	w := e.Get("/namespaces")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.NotNil(t, resp.Items)
	assert.Equal(t, 1, resp.Total)
}

func TestList_VanillaK8s_Empty(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod", IsOpenShift: false}, nil)
	w := e.Get("/namespaces")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Empty(t, resp.Items)
	assert.Equal(t, 0, resp.Total)
}

func TestList_VanillaK8s_ReturnsNamespaceItem(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod", IsOpenShift: false},
		[]client.Object{managedNamespace("ns-a")})
	w := e.Get("/namespaces")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "ns-a", resp.Items[0].Name)
	assert.Equal(t, "Active", resp.Items[0].Status)
	assert.True(t, resp.Items[0].CanEdit)
}

func TestList_VanillaK8s_IncludesUsersFromRoleBinding(t *testing.T) {
	ns := managedNamespace("ns-a")
	rb := existingRoleBinding("ns-a", []string{"alice", "bob"})
	e := engine(t, cluster.ClusterMeta{Name: "prod", IsOpenShift: false},
		[]client.Object{ns, rb})
	w := e.Get("/namespaces")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	require.NotNil(t, resp.Items[0].Users)
	assert.ElementsMatch(t, []string{"alice", "bob"}, *resp.Items[0].Users)
}

func TestList_VanillaK8s_CanEditFalseForNonAdmin(t *testing.T) {
	ns := managedNamespace("ns-a")
	// User has namespace access (canCreateCapps) but not admin (canCreateNamespaces)
	e := testutil.NewEngineHelperWithAdmin(t,
		testutil.FakeClientAllowNamespacedSAR(t),
		testutil.FakeClientAllowSAR(t, ns),
		cluster.ClusterMeta{Name: "prod", IsOpenShift: false}, New(zap.NewNop()))
	w := e.Get("/namespaces")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.False(t, resp.Items[0].CanEdit)
	assert.False(t, resp.CanCreate)
}

// -- Get tests --

func TestGet_NsNotFound(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	w := e.Get("/namespaces/missing-ns")

	assert.GreaterOrEqual(t, w.Code, 400)
}

func TestGet_ExistingNamespace(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	w := e.Get("/namespaces/my-ns")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "my-ns", resp.Name)
	assert.Equal(t, "Active", resp.Status)
}

func TestGetExistingNamespaceWithQuotaAndUsers(t *testing.T) {
	ns := managedNamespace("my-ns")
	rq := existingResourceQuota("my-ns", "2", "4Gi")
	rb := existingRoleBinding("my-ns", []string{"alice", "bob"})
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns, rq, rb})
	w := e.Get("/namespaces/my-ns")

	assert.Equal(t, http.StatusOK, w.Code)
	for _, field := range []string{"bindings", "policyResourceVersion", "policyState"} {
		assert.NotContains(t, w.Body.String(), field)
	}
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "my-ns", resp.Name)
	assert.Equal(t, "Active", resp.Status)
	require.NotNil(t, resp.Quota)
	assert.Equal(t, "2", resp.Quota.CPU)
	assert.Equal(t, "4Gi", resp.Quota.Memory)
	require.NotNil(t, resp.Users)
	assert.ElementsMatch(t, []string{"alice", "bob"}, *resp.Users)
	assert.True(t, resp.CanEdit)
}

// -- Create tests --

func TestCreate_BadJSON(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	w := e.Post("/namespaces", bytes.NewBufferString("{bad"))

	assert.GreaterOrEqual(t, w.Code, 400)
}

func TestCreate_MinimalRequest(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	body := CreateNamespaceRequest{Name: "new-ns"}
	w := e.PostJSON("/namespaces", body)

	assert.Equal(t, http.StatusCreated, w.Code)
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "new-ns", resp.Name)
	assert.True(t, resp.CanEdit)
	assert.Nil(t, resp.Users)
	assert.Nil(t, resp.Quota)
}

func TestCreate_WithUsersAndQuota(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	users := []string{"alice", "bob"}
	quota := resourceQuota{CPU: "2", Memory: "4Gi"}
	body := CreateNamespaceRequest{Name: "new-ns", Users: &users, Quota: &quota}
	w := e.PostJSON("/namespaces", body)

	assert.Equal(t, http.StatusCreated, w.Code)
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "new-ns", resp.Name)
	assert.True(t, resp.CanEdit)
	require.NotNil(t, resp.Users)
	assert.ElementsMatch(t, []string{"alice", "bob"}, *resp.Users)
	require.NotNil(t, resp.Quota)
	assert.Equal(t, "2", resp.Quota.CPU)
	assert.Equal(t, "4Gi", resp.Quota.Memory)
}

func TestCreate_InvalidCPUQuota(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	users := []string{"alice"}
	quota := resourceQuota{CPU: "not-a-quantity"}
	body := CreateNamespaceRequest{Name: "new-ns", Users: &users, Quota: &quota}
	w := e.PostJSON("/namespaces", body)

	assert.GreaterOrEqual(t, w.Code, 400)
}

func TestCreate_MissingName(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	w := e.PostJSON("/namespaces", map[string]string{})

	assert.Equal(t, http.StatusBadRequest, w.Code)
}

// -- Update (PUT) tests --

func TestUpdate_NsNotFound(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	w := e.PutJSON("/namespaces/missing-ns", UpdateNamespaceRequest{})

	assert.GreaterOrEqual(t, w.Code, 400)
}

func TestUpdate_NilQuotaAndUsers_NoOp(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	w := e.PutJSON("/namespaces/my-ns", UpdateNamespaceRequest{})

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "my-ns", resp.Name)
}

func TestUpdate_CreatesMissingQuota(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	quota := resourceQuota{CPU: "4", Memory: "8Gi"}
	w := e.PutJSON("/namespaces/my-ns", UpdateNamespaceRequest{Quota: &quota})

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.True(t, resp.CanEdit)
	require.NotNil(t, resp.Quota)
	assert.Equal(t, "4", resp.Quota.CPU)
	assert.Equal(t, "8Gi", resp.Quota.Memory)
	assert.Nil(t, resp.Quota.Pods)
}

func TestUpdate_UpdatesExistingQuota(t *testing.T) {
	ns := managedNamespace("my-ns")
	rq := existingResourceQuota("my-ns", "2", "4Gi")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns, rq})
	quota := resourceQuota{CPU: "4", Memory: "8Gi"}
	w := e.PutJSON("/namespaces/my-ns", UpdateNamespaceRequest{Quota: &quota})

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestUpdate_ReplacesLegacyLimitsQuotaWithRequests(t *testing.T) {
	ns := managedNamespace("my-ns")
	rq := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{Name: "my-ns-quota", Namespace: "my-ns", ResourceVersion: "1"},
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceLimitsCPU:    resource.MustParse("4"),
			corev1.ResourceLimitsMemory: resource.MustParse("8Gi"),
		}},
		Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
			corev1.ResourceLimitsCPU:    resource.MustParse("3"),
			corev1.ResourceLimitsMemory: resource.MustParse("6Gi"),
		}},
	}
	admin := testutil.FakeClientAllowSAR(t, ns, rq)
	e := testutil.NewEngineHelperWithAdmin(t, testutil.FakeClientAllowSAR(t), admin,
		cluster.ClusterMeta{Name: "prod"}, New(zap.NewNop()))
	quota := resourceQuota{CPU: "2", Memory: "4Gi"}
	w := e.PutJSON("/namespaces/my-ns", UpdateNamespaceRequest{Quota: &quota})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	stored := &corev1.ResourceQuota{}
	require.NoError(t, admin.Get(context.Background(), client.ObjectKey{Name: "my-ns-quota", Namespace: "my-ns"}, stored))
	assert.Equal(t, corev1.ResourceList{
		corev1.ResourceRequestsCPU:    resource.MustParse("2"),
		corev1.ResourceRequestsMemory: resource.MustParse("4Gi"),
	}, stored.Spec.Hard)
}

func TestUpdate_CreatesMissingRoleBinding(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	users := []string{"alice"}
	w := e.PutJSON("/namespaces/my-ns", UpdateNamespaceRequest{Users: &users})

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestUpdate_UpdatesExistingRoleBinding(t *testing.T) {
	ns := managedNamespace("my-ns")
	rb := existingRoleBinding("my-ns", []string{"alice"})
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns, rb})
	users := []string{"bob"}
	w := e.PutJSON("/namespaces/my-ns", UpdateNamespaceRequest{Users: &users})

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestUpdate_InvalidQuota_Returns400(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	quota := resourceQuota{CPU: "not-valid"}
	w := e.PutJSON("/namespaces/my-ns", UpdateNamespaceRequest{Quota: &quota})

	assert.GreaterOrEqual(t, w.Code, 400)
}

// -- Patch tests --

func TestPatch_BadJSON(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	w := e.Patch("/namespaces/my-ns", bytes.NewBufferString("{bad"))

	assert.GreaterOrEqual(t, w.Code, 400)
}

func TestPatch_NsNotFound(t *testing.T) {
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
	w := e.PatchJSON("/namespaces/missing", PatchNamespaceRequest{})

	assert.GreaterOrEqual(t, w.Code, 400)
}

func TestPatch_NilUsers_ReturnsOK(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	// No users field — req.Users is nil, should not panic or look up RoleBinding.
	w := e.PatchJSON("/namespaces/my-ns", PatchNamespaceRequest{})

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "my-ns", resp.Name)
}

func TestPatch_AddsNewUser(t *testing.T) {
	ns := managedNamespace("my-ns")
	rb := existingRoleBinding("my-ns", []string{"alice"})
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns, rb})
	users := []string{"bob"}
	w := e.PatchJSON("/namespaces/my-ns", PatchNamespaceRequest{Users: &users})

	assert.Equal(t, http.StatusOK, w.Code)
	var resp NamespaceItem
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "my-ns", resp.Name)
	require.NotNil(t, resp.Users)
	assert.ElementsMatch(t, []string{"alice", "bob"}, *resp.Users)
	assert.True(t, resp.CanEdit)
}

func TestPatch_SkipsDuplicateUser(t *testing.T) {
	ns := managedNamespace("my-ns")
	rb := existingRoleBinding("my-ns", []string{"alice"})
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns, rb})
	users := []string{"alice"}
	w := e.PatchJSON("/namespaces/my-ns", PatchNamespaceRequest{Users: &users})

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatch_NamespaceScopedUser_CanAddUsers(t *testing.T) {
	ns := managedNamespace("my-ns")
	rb := existingRoleBinding("my-ns", []string{"alice"})
	// User client allows namespace-scoped SARs (canCreateCapps) but denies
	// cluster-scoped SARs (canCreateNamespaces). This simulates a non-admin
	// user who has access to the namespace.
	e := testutil.NewEngineHelperWithAdmin(t,
		testutil.FakeClientAllowNamespacedSAR(t),
		testutil.FakeClientAllowSAR(t, ns, rb),
		cluster.ClusterMeta{Name: "prod"}, New(zap.NewNop()))
	users := []string{"bob"}
	w := e.PatchJSON("/namespaces/my-ns", PatchNamespaceRequest{Users: &users})

	assert.Equal(t, http.StatusOK, w.Code)
}

func TestPatch_UnauthorizedUser_Returns403(t *testing.T) {
	ns := managedNamespace("my-ns")
	rb := existingRoleBinding("my-ns", []string{"alice"})
	// User client denies all SARs — user has no access at all.
	e := testutil.NewEngineHelperWithAdmin(t,
		testutil.FakeClientDenySAR(t),
		testutil.FakeClientAllowSAR(t, ns, rb),
		cluster.ClusterMeta{Name: "prod"}, New(zap.NewNop()))
	users := []string{"bob"}
	w := e.PatchJSON("/namespaces/my-ns", PatchNamespaceRequest{Users: &users})

	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestPatch_RoleBindingNotFound_Returns400(t *testing.T) {
	ns := managedNamespace("my-ns")
	e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
	users := []string{"alice"}
	w := e.PatchJSON("/namespaces/my-ns", PatchNamespaceRequest{Users: &users})

	assert.GreaterOrEqual(t, w.Code, 400)
}

// -- generateRoleBinding unit tests --

func TestGenerateRoleBinding_HasAPIGroup(t *testing.T) {
	ns := managedNamespace("test-ns")
	rb := generateRoleBinding([]string{"alice"}, ns)
	assert.Equal(t, "rbac.authorization.k8s.io", rb.RoleRef.APIGroup)
	assert.Equal(t, clusterRoleKind, rb.RoleRef.Kind)
	assert.Equal(t, clusterRoleName, rb.RoleRef.Name)
}

func TestGenerateRoleBinding_Subjects(t *testing.T) {
	ns := managedNamespace("test-ns")
	rb := generateRoleBinding([]string{"alice", "bob"}, ns)
	require.Len(t, rb.Subjects, 2)
	assert.Equal(t, rbacv1.UserKind, rb.Subjects[0].Kind)
	assert.Equal(t, "alice", rb.Subjects[0].Name)
	assert.Equal(t, "bob", rb.Subjects[1].Name)
}

// -- generateResourceList unit tests --

func TestGenerateResourceList_ValidQuantities(t *testing.T) {
	list, err := generateResourceList(resourceQuota{CPU: "2", Memory: "4Gi", Pods: 10})
	require.NoError(t, err)
	assert.Contains(t, list, corev1.ResourceRequestsCPU)
	assert.Contains(t, list, corev1.ResourceRequestsMemory)
	assert.Contains(t, list, corev1.ResourcePods)
	assert.NotContains(t, list, corev1.ResourceLimitsCPU)
	assert.NotContains(t, list, corev1.ResourceLimitsMemory)
}

func TestGenerateResourceList_InvalidCPU(t *testing.T) {
	_, err := generateResourceList(resourceQuota{CPU: "not-valid"})
	assert.Error(t, err)
}

func TestGenerateResourceList_InvalidMemory(t *testing.T) {
	_, err := generateResourceList(resourceQuota{Memory: "not-valid"})
	assert.Error(t, err)
}

// -- canUpdateQuota unit tests --

func TestCanUpdateQuota_AllowsIncrease(t *testing.T) {
	existing := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("2"),
		}},
	}
	newQ := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("4"),
		}},
	}
	assert.NoError(t, canUpdateQuota(existing, newQ))
}

func TestCanUpdateQuota_BlocksDecreaseWhenUsed(t *testing.T) {
	existing := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("4"),
		}},
		Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("3"),
		}},
	}
	newQ := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("2"),
		}},
	}
	assert.Error(t, canUpdateQuota(existing, newQ))
}

func TestCanUpdateQuota_AllowsDecreaseWhenUnused(t *testing.T) {
	existing := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("4"),
		}},
		Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("1"),
		}},
	}
	newQ := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU: resource.MustParse("2"),
		}},
	}
	assert.NoError(t, canUpdateQuota(existing, newQ))
}

func TestCanUpdateQuota_ReplacesLegacyLimits(t *testing.T) {
	existing := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceLimitsCPU:    resource.MustParse("4"),
			corev1.ResourceLimitsMemory: resource.MustParse("8Gi"),
		}},
		Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
			corev1.ResourceLimitsCPU:    resource.MustParse("3"),
			corev1.ResourceLimitsMemory: resource.MustParse("6Gi"),
		}},
	}
	newQ := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceRequestsCPU:    resource.MustParse("2"),
			corev1.ResourceRequestsMemory: resource.MustParse("4Gi"),
		}},
	}
	assert.NoError(t, canUpdateQuota(existing, newQ))
}

func TestCanUpdateQuota_DroppedLegacyLimitWithoutReplacementIsADecrease(t *testing.T) {
	existing := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourceLimitsCPU: resource.MustParse("4"),
		}},
		Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
			corev1.ResourceLimitsCPU: resource.MustParse("3"),
		}},
	}
	newQ := corev1.ResourceQuota{
		Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
			corev1.ResourcePods: resource.MustParse("10"),
		}},
	}
	assert.Error(t, canUpdateQuota(existing, newQ))
}

func intPtr(v int) *int { return &v }

func TestQuotaInfoFromK8s(t *testing.T) {
	tests := []struct {
		name     string
		quota    *corev1.ResourceQuota
		expected *QuotaInfo
	}{
		{
			name: "full hard limits and usage",
			quota: &corev1.ResourceQuota{
				Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("4"),
					corev1.ResourceRequestsMemory: resource.MustParse("8Gi"),
					corev1.ResourcePods:           resource.MustParse("50"),
				}},
				Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("1500m"),
					corev1.ResourceRequestsMemory: resource.MustParse("3Gi"),
					corev1.ResourcePods:           resource.MustParse("10"),
				}},
			},
			expected: &QuotaInfo{
				CPU: "4", Memory: "8Gi", Pods: intPtr(50),
				Used: &UsedQuotaInfo{CPU: "1500m", Memory: "3Gi", Pods: intPtr(10)},
			},
		},
		{
			name: "hard limits only, no usage",
			quota: &corev1.ResourceQuota{
				Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU:    resource.MustParse("2"),
					corev1.ResourceRequestsMemory: resource.MustParse("4Gi"),
				}},
			},
			expected: &QuotaInfo{CPU: "2", Memory: "4Gi"},
		},
		{
			name: "pods hard limit of zero serializes correctly",
			quota: &corev1.ResourceQuota{
				Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
					corev1.ResourcePods: resource.MustParse("0"),
				}},
			},
			expected: &QuotaInfo{Pods: intPtr(0)},
		},
		{
			name: "partial usage (only cpu)",
			quota: &corev1.ResourceQuota{
				Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU: resource.MustParse("4"),
				}},
				Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
					corev1.ResourceRequestsCPU: resource.MustParse("500m"),
				}},
			},
			expected: &QuotaInfo{
				CPU:  "4",
				Used: &UsedQuotaInfo{CPU: "500m"},
			},
		},
		{
			name: "legacy limits quota is read as the quota",
			quota: &corev1.ResourceQuota{
				Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
					corev1.ResourceLimitsCPU:    resource.MustParse("4"),
					corev1.ResourceLimitsMemory: resource.MustParse("8Gi"),
				}},
				Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
					corev1.ResourceLimitsCPU:    resource.MustParse("2"),
					corev1.ResourceLimitsMemory: resource.MustParse("1Gi"),
				}},
			},
			expected: &QuotaInfo{
				CPU: "4", Memory: "8Gi",
				Used: &UsedQuotaInfo{CPU: "2", Memory: "1Gi"},
			},
		},
		{
			name: "requests win over leftover limits",
			quota: &corev1.ResourceQuota{
				Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{
					corev1.ResourceRequestsCPU: resource.MustParse("2"),
					corev1.ResourceLimitsCPU:   resource.MustParse("8"),
				}},
				Status: corev1.ResourceQuotaStatus{Used: corev1.ResourceList{
					corev1.ResourceRequestsCPU: resource.MustParse("500m"),
					corev1.ResourceLimitsCPU:   resource.MustParse("3"),
				}},
			},
			expected: &QuotaInfo{CPU: "2", Used: &UsedQuotaInfo{CPU: "500m"}},
		},
		{
			name: "empty quota spec",
			quota: &corev1.ResourceQuota{
				Spec: corev1.ResourceQuotaSpec{Hard: corev1.ResourceList{}},
			},
			expected: &QuotaInfo{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := quotaInfoFromK8s(tt.quota)
			assert.Equal(t, tt.expected.CPU, result.CPU)
			assert.Equal(t, tt.expected.Memory, result.Memory)
			assert.Equal(t, tt.expected.Pods, result.Pods)
			if tt.expected.Used == nil {
				assert.Nil(t, result.Used)
			} else {
				require.NotNil(t, result.Used)
				assert.Equal(t, tt.expected.Used.CPU, result.Used.CPU)
				assert.Equal(t, tt.expected.Used.Memory, result.Used.Memory)
				assert.Equal(t, tt.expected.Used.Pods, result.Used.Pods)
			}
		})
	}
}

// -- Delete tests --

func TestDelete(t *testing.T) {
	t.Run("succeeds", func(t *testing.T) {
		ns := managedNamespace("my-ns")
		e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns})
		w := e.Delete("/namespaces/my-ns")

		assert.Equal(t, http.StatusNoContent, w.Code)
	})

	t.Run("not found", func(t *testing.T) {
		e := engine(t, cluster.ClusterMeta{Name: "prod"}, nil)
		w := e.Delete("/namespaces/missing-ns")

		assert.GreaterOrEqual(t, w.Code, 400)
	})

	t.Run("blocked by capp", func(t *testing.T) {
		ns := managedNamespace("my-ns")
		capp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "my-ns"},
		}
		e := engine(t, cluster.ClusterMeta{Name: "prod"}, []client.Object{ns, capp})
		w := e.Delete("/namespaces/my-ns")

		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Contains(t, w.Body.String(), "contains")
	})

	t.Run("unauthorized", func(t *testing.T) {
		ns := managedNamespace("my-ns")
		e := testutil.NewEngineHelperWithAdmin(t,
			testutil.FakeClientDenySAR(t),
			testutil.FakeClientAllowSAR(t, ns),
			cluster.ClusterMeta{Name: "prod"}, New(zap.NewNop()))
		w := e.Delete("/namespaces/my-ns")

		assert.Equal(t, http.StatusForbidden, w.Code)
	})
}
