package namespaces

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/tracking"
	"github.com/dana-team/capp-backend/internal/resources/utils"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	authorizationv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	clusterRoleName = "capp-user"
	clusterRoleKind = "ClusterRole"
)

const (
	quotaNameSuffix       = "-quota"
	roleBindingNameSuffix = "-capp-access"
)

// legacyQuotaResources maps each resource a namespace quota caps to the key
// that earlier versions wrote for it. Quotas created before the switch to
// requests still hold limits.cpu/limits.memory: they are read as the namespace's
// quota until the next update replaces them with requests.
var legacyQuotaResources = map[corev1.ResourceName]corev1.ResourceName{
	corev1.ResourceRequestsCPU:    corev1.ResourceLimitsCPU,
	corev1.ResourceRequestsMemory: corev1.ResourceLimitsMemory,
}

// listKubernetes uses the OpenShift Projects API with the user-scoped client,
// which returns only projects the user has access to. On vanilla Kubernetes the
// admin client lists all CAPP-labeled namespaces and a SelfSubjectAccessReview
// filters to those where the user can create Capps.
func (h *Handler) listKubernetes(c *gin.Context) {
	userClient, ok := c.MustGet(string(middleware.K8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("K8sClientKey")))
		return
	}

	adminClient, ok := c.MustGet(string(middleware.AdminK8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("AdminK8sClientKey")))
		return
	}

	meta, ok := c.MustGet(string(middleware.ClusterMetaKey)).(cluster.ClusterMeta)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("ClusterMetaKey")))
		return
	}

	labelSelector := labels.SelectorFromSet(labels.Set{consts.ManagedNameSpaceLabelKey: consts.ManagedLabelValue})
	listOpts := &client.ListOptions{LabelSelector: labelSelector}

	quotaByNS := listQuotaInfoMap(c.Request.Context(), adminClient, h.logger)
	usersByNS := listUsersMap(c.Request.Context(), adminClient, h.logger)

	var items []NamespaceItem
	var err error

	if meta.IsOpenShift {
		items, err = listOpenShiftProjects(c.Request.Context(), userClient, listOpts, quotaByNS, usersByNS)
	} else {
		items, err = listK8sNamespaces(c.Request.Context(), userClient, adminClient, listOpts, quotaByNS, usersByNS)
	}
	if err != nil {
		apierrors.Respond(c, err)
		return
	}

	canCreate, _ := canAccessNamespaces(c.Request.Context(), userClient, "create")

	for i := range items {
		items[i].CanEdit = canCreate
	}

	var missing []drift.Missing
	if canCreate {
		missing = h.missing(c, adminClient, func(string) bool { return true })
	}
	c.JSON(http.StatusOK, NamespaceListResponse{Items: items, Total: len(items), CanCreate: canCreate, Missing: missing})
}

// canCreateCapps performs a SelfSubjectAccessReview to check whether the current
// user (as represented by userClient's credentials) can create Capps in namespace.
func canCreateCapps(ctx context.Context, userClient client.Client, namespace string) (bool, error) {
	sar := &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Namespace: namespace,
				Verb:      "create",
				Group:     consts.CappAPIGroup,
				Resource:  consts.CappResource,
			},
		},
	}
	if err := userClient.Create(ctx, sar); err != nil {
		return false, err
	}
	return sar.Status.Allowed, nil
}

// listOpenShiftProjects lists namespaces via the OpenShift Projects API,
// which automatically filters to projects the user has access to.
func listOpenShiftProjects(
	ctx context.Context, userClient client.Client, opts *client.ListOptions,
	quotaByNS map[string]*QuotaInfo, usersByNS map[string][]string,
) ([]NamespaceItem, error) {
	projectList := &unstructured.UnstructuredList{}
	projectList.SetGroupVersionKind(schema.GroupVersionKind{
		Group: "project.openshift.io", Version: "v1", Kind: "ProjectList",
	})
	if err := userClient.List(ctx, projectList, opts); err != nil {
		return nil, err
	}
	items := make([]NamespaceItem, 0, len(projectList.Items))
	for _, p := range projectList.Items {
		phase, _, _ := unstructured.NestedString(p.Object, "status", "phase")
		item := NamespaceItem{Name: p.GetName(), Status: phase, Quota: quotaByNS[p.GetName()]}
		if users, ok := usersByNS[p.GetName()]; ok {
			item.Users = &users
		}
		items = append(items, item)
	}
	return items, nil
}

// listK8sNamespaces lists all CAPP-managed namespaces and filters to those
// the user can create Capps in via SelfSubjectAccessReview.
func listK8sNamespaces(
	ctx context.Context, userClient, adminClient client.Client, opts *client.ListOptions,
	quotaByNS map[string]*QuotaInfo, usersByNS map[string][]string,
) ([]NamespaceItem, error) {
	var nsList corev1.NamespaceList
	if err := adminClient.List(ctx, &nsList, opts); err != nil {
		return nil, err
	}
	items := make([]NamespaceItem, 0, len(nsList.Items))
	for _, ns := range nsList.Items {
		allowed, err := canCreateCapps(ctx, userClient, ns.Name)
		if err != nil || !allowed {
			continue
		}
		item := NamespaceItem{Name: ns.Name, Status: string(ns.Status.Phase), Quota: quotaByNS[ns.Name]}
		if users, ok := usersByNS[ns.Name]; ok {
			item.Users = &users
		}
		items = append(items, item)
	}
	return items, nil
}

func (h *Handler) getKubernetes(c *gin.Context) {
	namespaceName := c.Param("namespace")
	userClient, ok := c.MustGet(string(middleware.K8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("K8sClientKey")))
		return
	}

	adminClient, ok := c.MustGet(string(middleware.AdminK8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("AdminK8sClientKey")))
		return
	}

	ns := &corev1.Namespace{}
	if err := adminClient.Get(c.Request.Context(), client.ObjectKey{Name: namespaceName}, ns); err != nil {
		h.respondNamespaceReadError(c, userClient, err)
		return
	}

	allowed, err := canCreateCapps(c.Request.Context(), userClient, namespaceName)
	if err != nil || !allowed {
		apierrors.Respond(c, apierrors.NewForbidden(fmt.Sprintf("not allowed to view namespace %s", namespaceName)))
		return
	}

	item, err := readKubernetesNamespace(c.Request.Context(), adminClient, namespaceName)
	if err != nil {
		apierrors.Respond(c, err)
		return
	}
	item.Status = string(ns.Status.Phase)
	item.CanEdit, _ = canAccessNamespaces(c.Request.Context(), userClient, "create")
	item.Drift = h.inspect(c, ns, item)
	c.JSON(http.StatusOK, item)
}

// respondNamespaceReadError adds the drift of a missing namespace to the error
// for callers who could read the namespace if it existed.
func (h *Handler) respondNamespaceReadError(c *gin.Context, userClient client.Client, err error) {
	if h.tracker.Enabled() && k8serrors.IsNotFound(err) {
		if allowed, reviewErr := canCreateCapps(c.Request.Context(), userClient, c.Param("namespace")); reviewErr == nil && allowed {
			h.tracker.RespondReadError(c, namespaceRef(c), nil, err)
			return
		}
	}
	apierrors.Respond(c, err)
}

// create handles POST /api/v1/clusters/:cluster/namespaces.

func (h *Handler) createKubernetes(c *gin.Context) {
	userClient, ok := c.MustGet(string(middleware.K8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("K8sClientKey")))
		return
	}

	allowed, err := canAccessNamespaces(c.Request.Context(), userClient, "create")
	if err != nil || !allowed {
		apierrors.Respond(c, apierrors.NewForbidden("not allowed to create namespaces"))
		return
	}

	adminClient, ok := c.MustGet(string(middleware.AdminK8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("AdminK8sClientKey")))
		return
	}

	var ns CreateNamespaceRequest
	if err := decodeKubernetesNamespaceRequest(c, &ns); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest(err.Error()))
		return
	}

	write := h.tracker.Begin(c, desiredstate.NamespaceRef(c.Param("cluster"), ns.Name))
	if err := createNamespace(c.Request.Context(), adminClient, ns); err != nil {
		apierrors.Respond(c, err)
		return
	}

	item := buildNamespaceItem(c.Request.Context(), adminClient, ns.Name, string(corev1.NamespaceActive))
	item.CanEdit = true
	item.Warnings = record(c, write, kubernetesAccess(adminClient, ns.Name))
	c.JSON(http.StatusCreated, item)
}

func (h *Handler) updateKubernetes(c *gin.Context) {
	userClient, ok := c.MustGet(string(middleware.K8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("K8sClientKey")))
		return
	}

	allowed, err := canAccessNamespaces(c.Request.Context(), userClient, "create")
	if err != nil || !allowed {
		apierrors.Respond(c, apierrors.NewForbidden("not allowed to update namespaces"))
		return
	}

	adminClient, ok := c.MustGet(string(middleware.AdminK8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("AdminK8sClientKey")))
		return
	}

	req := UpdateNamespaceRequest{}
	if err := decodeKubernetesNamespaceRequest(c, &req); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest(err.Error()))
		return
	}

	nsName := c.Param("namespace")
	ns := &corev1.Namespace{}
	if err := adminClient.Get(c.Request.Context(), client.ObjectKey{Name: nsName}, ns); err != nil {
		apierrors.Respond(c, err)
		return
	}

	access := kubernetesAccess(adminClient, nsName)
	write := h.tracker.Begin(c, namespaceRef(c))
	if !h.resolveDrift(c, write, access) {
		return
	}

	if req.Quota != nil {
		if err := updateNamespaceQuota(c.Request.Context(), adminClient, ns, *req.Quota); err != nil {
			apierrors.Respond(c, err)
			return
		}
	}

	if req.Users != nil {
		if err := updateNamespaceRoleBinding(c.Request.Context(), adminClient, ns, *req.Users); err != nil {
			apierrors.Respond(c, err)
			return
		}
	}

	item := buildNamespaceItem(c.Request.Context(), adminClient, nsName, string(ns.Status.Phase))
	item.CanEdit = true
	item.Warnings = record(c, write, access)
	c.JSON(http.StatusOK, item)
}

func updateNamespaceQuota(ctx context.Context, adminClient client.Client, ns *corev1.Namespace, quota resourceQuota) error {
	newQuotaObj, err := generateResourceQuota(quota, ns)
	if err != nil {
		return apierrors.NewBadRequest(err.Error())
	}

	existingQuota := &corev1.ResourceQuota{}
	err = adminClient.Get(ctx, client.ObjectKey{Name: ns.Name + quotaNameSuffix, Namespace: ns.Name}, existingQuota)
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return adminClient.Create(ctx, newQuotaObj)
		}
		return err
	}

	if err := canUpdateQuota(*existingQuota, *newQuotaObj); err != nil {
		return err
	}
	newQuotaObj.ResourceVersion = existingQuota.ResourceVersion
	return adminClient.Update(ctx, newQuotaObj)
}

func updateNamespaceRoleBinding(ctx context.Context, adminClient client.Client, ns *corev1.Namespace, users []string) error {
	rbName := ns.Name + roleBindingNameSuffix
	existingRB := &rbacv1.RoleBinding{}
	err := adminClient.Get(ctx, client.ObjectKey{Name: rbName, Namespace: ns.Name}, existingRB)
	if err != nil {
		if k8serrors.IsNotFound(err) {
			return adminClient.Create(ctx, generateRoleBinding(users, ns))
		}
		return err
	}

	roleBinding := generateRoleBinding(users, ns)
	roleBinding.ResourceVersion = existingRB.ResourceVersion
	return adminClient.Update(ctx, roleBinding)
}

func (h *Handler) patchKubernetes(c *gin.Context) {
	namespaceName := c.Param("namespace")
	userClient, ok := c.MustGet(string(middleware.K8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("K8sClientKey")))
		return
	}
	allowed, err := canCreateCapps(c.Request.Context(), userClient, namespaceName)
	if err != nil || !allowed {
		apierrors.Respond(c, apierrors.NewForbidden(fmt.Sprintf("not allowed to patch namespace %s", namespaceName)))
		return
	}
	adminClient, ok := c.MustGet(string(middleware.AdminK8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("AdminK8sClientKey")))
		return
	}

	req := PatchNamespaceRequest{}
	if err := decodeKubernetesNamespaceRequest(c, &req); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest(err.Error()))
		return
	}

	ns := &corev1.Namespace{}
	if err := adminClient.Get(c.Request.Context(), client.ObjectKey{Name: namespaceName}, ns); err != nil {
		apierrors.Respond(c, err)
		return
	}

	access := kubernetesAccess(adminClient, namespaceName)
	// Adding users needs less than a revert, which also resets the quota and
	// removes users.
	revert := access.update
	access.update = func(ctx context.Context, desired desiredstate.NamespaceState) error {
		if allowed, err := canAccessNamespaces(ctx, userClient, "create"); err != nil || !allowed {
			return apierrors.NewForbidden("not allowed to revert namespaces")
		}
		return revert(ctx, desired)
	}
	write := h.tracker.Begin(c, namespaceRef(c))
	if !h.resolveDrift(c, write, access) {
		return
	}

	if req.Users != nil {
		existingRoleBinding := &rbacv1.RoleBinding{}
		err = adminClient.Get(c.Request.Context(), client.ObjectKey{Name: namespaceName + roleBindingNameSuffix, Namespace: namespaceName}, existingRoleBinding)
		if err != nil {
			apierrors.Respond(c, err)
			return
		}
		existingSubjects := existingRoleBinding.Subjects
		newSubjects := existingSubjects
		for _, newUser := range *req.Users {
			found := false
			for _, subject := range existingSubjects {
				if subject.Kind == rbacv1.UserKind && subject.Name == newUser {
					found = true
					break
				}
			}
			if !found {
				newSubjects = append(newSubjects, rbacv1.Subject{
					Kind: rbacv1.UserKind,
					Name: newUser,
				})
			}
		}
		existingRoleBinding.Subjects = newSubjects
		if err := adminClient.Update(c.Request.Context(), existingRoleBinding); err != nil {
			apierrors.Respond(c, err)
			return
		}
	}

	item := buildNamespaceItem(c.Request.Context(), adminClient, namespaceName, string(ns.Status.Phase))
	item.Warnings = record(c, write, access)
	canEdit, _ := canAccessNamespaces(c.Request.Context(), userClient, "create")
	item.CanEdit = canEdit
	c.JSON(http.StatusOK, item)
}

// decodeKubernetesNamespaceRequest preserves Kubernetes-mode binding behavior while refusing
// the membership representation that only backend-policy mode understands.
func decodeKubernetesNamespaceRequest(c *gin.Context, req any) error {
	if err := c.ShouldBindBodyWithJSON(req); err != nil {
		return err
	}
	var fields map[string]any
	if err := c.ShouldBindBodyWithJSON(&fields); err != nil {
		return err
	}
	for name := range fields {
		if strings.EqualFold(name, "bindings") {
			return apierrors.NewBadRequest("bindings requires backend-policy authorization")
		}
	}
	return nil
}

func (h *Handler) deleteKubernetes(c *gin.Context) {
	namespaceName := c.Param("namespace")
	userClient, ok := c.MustGet(string(middleware.K8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("K8sClientKey")))
		return
	}

	allowed, err := canAccessNamespaces(c.Request.Context(), userClient, "delete")
	if err != nil || !allowed {
		apierrors.Respond(c, apierrors.NewForbidden("not allowed to delete namespaces"))
		return
	}

	adminClient, ok := c.MustGet(string(middleware.AdminK8sClientKey)).(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("AdminK8sClientKey")))
		return
	}

	ns := &corev1.Namespace{}
	if err := adminClient.Get(c.Request.Context(), client.ObjectKey{Name: namespaceName}, ns); err != nil {
		apierrors.Respond(c, err)
		return
	}

	var cappList cappv1alpha1.CappList
	if err := adminClient.List(c.Request.Context(), &cappList, client.InNamespace(namespaceName)); err != nil {
		apierrors.Respond(c, err)
		return
	}
	if count := len(cappList.Items); count > 0 {
		apierrors.Respond(c, apierrors.NewConflict(fmt.Sprintf("namespace %q contains %d Capp(s)", namespaceName, count)))
		return
	}

	if err := adminClient.Delete(c.Request.Context(), ns); err != nil {
		apierrors.Respond(c, err)
		return
	}

	tracking.RespondDeleted(c, h.tracker.DeleteNamespace(c, namespaceName))
}

// buildNamespaceItem returns namespace metadata with quota and users when their
// reads succeed. Failed reads leave the corresponding fields nil.
func buildNamespaceItem(ctx context.Context, adminClient client.Client, nsName, phase string) NamespaceItem {
	item := NamespaceItem{Name: nsName, Status: phase}

	rq := &corev1.ResourceQuota{}
	if err := adminClient.Get(ctx, client.ObjectKey{Name: nsName + quotaNameSuffix, Namespace: nsName}, rq); err == nil {
		item.Quota = quotaInfoFromK8s(rq)
	}

	rb := &rbacv1.RoleBinding{}
	if err := adminClient.Get(ctx, client.ObjectKey{Name: nsName + roleBindingNameSuffix, Namespace: nsName}, rb); err == nil {
		users := make([]string, 0, len(rb.Subjects))
		for _, s := range rb.Subjects {
			if s.Kind == rbacv1.UserKind {
				users = append(users, s.Name)
			}
		}
		item.Users = &users
	}

	return item
}

func canAccessNamespaces(ctx context.Context, userClient client.Client, verb string) (bool, error) {
	sar := &authorizationv1.SelfSubjectAccessReview{
		Spec: authorizationv1.SelfSubjectAccessReviewSpec{
			ResourceAttributes: &authorizationv1.ResourceAttributes{
				Verb:     verb,
				Group:    "",
				Resource: "namespaces",
			},
		},
	}
	if err := userClient.Create(ctx, sar); err != nil {
		return false, err
	}
	return sar.Status.Allowed, nil
}

func createNamespace(ctx context.Context, adminClient client.Client, request CreateNamespaceRequest) error {
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name:   request.Name,
			Labels: map[string]string{consts.ManagedNameSpaceLabelKey: consts.ManagedLabelValue},
		},
	}

	if err := adminClient.Create(ctx, ns); err != nil {
		if k8serrors.IsAlreadyExists(err) {
			return apierrors.NewConflict(fmt.Sprintf("namespace %q already exists", request.Name))
		}
		return err
	}

	var users []string
	if request.Users != nil {
		users = *request.Users
	}
	var quota resourceQuota
	if request.Quota != nil {
		quota = *request.Quota
	}
	return createNSResources(ctx, users, quota, ns, adminClient)
}

// createNSResources creates the resources for a namespace, including quota and role binding.
func createNSResources(ctx context.Context, users []string, quota resourceQuota, ns *corev1.Namespace, adminClient client.Client) error {
	// Create quota before RB so that if it fails, users don't get permissions to an unlimited namespace.
	if quota.CPU != "" || quota.Memory != "" || quota.Pods != 0 {
		quota, err := generateResourceQuota(quota, ns)
		if err != nil {
			return err
		}

		if err := adminClient.Create(ctx, quota); err != nil {
			return err
		}
	}

	if len(users) != 0 {
		userRoleBinding := generateRoleBinding(users, ns)
		if err := adminClient.Create(ctx, userRoleBinding); err != nil {
			return err
		}
	}
	return nil
}

func generateRoleBinding(users []string, ns *corev1.Namespace) *rbacv1.RoleBinding {
	subjects := make([]rbacv1.Subject, 0, len(users))
	for _, u := range users {
		subjects = append(subjects, rbacv1.Subject{
			Kind: rbacv1.UserKind,
			Name: u,
		})
	}

	userRoleBinding := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ns.Name + roleBindingNameSuffix,
			Namespace: ns.Name,
		},
		Subjects: subjects,
		RoleRef: rbacv1.RoleRef{
			APIGroup: rbacv1.GroupName,
			Kind:     clusterRoleKind,
			Name:     clusterRoleName,
		},
	}
	return userRoleBinding
}

func generateResourceQuota(quota resourceQuota, ns *corev1.Namespace) (*corev1.ResourceQuota, error) {
	resourceList, err := generateResourceList(quota)
	if err != nil {
		return nil, fmt.Errorf("failed to generate resource list: %w", err)
	}
	quotaObj := &corev1.ResourceQuota{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ns.Name + quotaNameSuffix,
			Namespace: ns.Name,
		},
		Spec: corev1.ResourceQuotaSpec{
			Hard: resourceList,
			Scopes: []corev1.ResourceQuotaScope{
				corev1.ResourceQuotaScopeNotTerminating,
			},
		},
	}
	return quotaObj, nil
}

// generateResourceList converts the resourceQuota from the request into a Kubernetes ResourceList for the ResourceQuota spec.
func generateResourceList(quota resourceQuota) (corev1.ResourceList, error) {
	resList := corev1.ResourceList{}

	if quota.CPU != "" {
		cpu, err := resource.ParseQuantity(quota.CPU)
		if err != nil {
			return nil, fmt.Errorf("invalid CPU quota: %w", err)
		}
		resList[corev1.ResourceRequestsCPU] = cpu
	}
	if quota.Memory != "" {
		memory, err := resource.ParseQuantity(quota.Memory)
		if err != nil {
			return nil, fmt.Errorf("invalid memory quota: %w", err)
		}
		resList[corev1.ResourceRequestsMemory] = memory
	}
	if quota.Pods != 0 {
		pods, err := resource.ParseQuantity(fmt.Sprintf("%d", quota.Pods))
		if err != nil {
			return nil, fmt.Errorf("invalid pods quota: %w", err)
		}
		resList[corev1.ResourcePods] = pods
	}
	return resList, nil
}

// listUsersMap lists all RoleBindings named <ns>-capp-access cluster-wide and
// returns a map of namespace -> user list. Namespaces without a RoleBinding are
// absent from the map. Errors are logged and result in an empty map.
func listUsersMap(ctx context.Context, adminClient client.Client, logger *zap.Logger) map[string][]string {
	var rbList rbacv1.RoleBindingList
	if err := adminClient.List(ctx, &rbList); err != nil {
		logger.Warn("failed to list role bindings", zap.Error(err))
		return map[string][]string{}
	}

	result := make(map[string][]string, len(rbList.Items))
	for i := range rbList.Items {
		rb := &rbList.Items[i]
		expectedName := rb.Namespace + roleBindingNameSuffix
		if rb.Name != expectedName {
			continue
		}
		users := make([]string, 0, len(rb.Subjects))
		for _, s := range rb.Subjects {
			if s.Kind == rbacv1.UserKind {
				users = append(users, s.Name)
			}
		}
		result[rb.Namespace] = users
	}
	return result
}

// listQuotaInfoMap lists all ResourceQuotas cluster-wide and returns a map
// keyed by namespace. Namespaces without a quota are absent from the map.
// Errors are logged and result in an empty map rather than failing the request.
func listQuotaInfoMap(ctx context.Context, adminClient client.Client, logger *zap.Logger) map[string]*QuotaInfo {
	var quotaList corev1.ResourceQuotaList
	if err := adminClient.List(ctx, &quotaList); err != nil {
		logger.Warn("failed to list resource quotas", zap.Error(err))
		return map[string]*QuotaInfo{}
	}

	result := make(map[string]*QuotaInfo, len(quotaList.Items))
	for i := range quotaList.Items {
		q := &quotaList.Items[i]
		if _, exists := result[q.Namespace]; exists {
			continue
		}
		result[q.Namespace] = quotaInfoFromK8s(q)
	}
	return result
}

// quotaInfoFromK8s converts a Kubernetes ResourceQuota into a QuotaInfo DTO.
// CPU and memory are the requests.* entries; a quota that has none of them but
// the limits.* entry an earlier version wrote reports that one instead, with its
// own usage, so a namespace created before the switch shows its quota and no
// drift until it is next updated.
func quotaInfoFromK8s(quota *corev1.ResourceQuota) *QuotaInfo {
	info := &QuotaInfo{}
	used := &UsedQuotaInfo{}
	hasUsed := false

	cpuKey := quotaKey(quota, corev1.ResourceRequestsCPU)
	if cpu, ok := quota.Spec.Hard[cpuKey]; ok {
		info.CPU = cpu.String()
	}
	if cpu, ok := quota.Status.Used[cpuKey]; ok {
		used.CPU = cpu.String()
		hasUsed = true
	}
	memoryKey := quotaKey(quota, corev1.ResourceRequestsMemory)
	if mem, ok := quota.Spec.Hard[memoryKey]; ok {
		info.Memory = mem.String()
	}
	if mem, ok := quota.Status.Used[memoryKey]; ok {
		used.Memory = mem.String()
		hasUsed = true
	}
	if pods, ok := quota.Spec.Hard[corev1.ResourcePods]; ok {
		v := int(pods.Value())
		info.Pods = &v
	}
	if pods, ok := quota.Status.Used[corev1.ResourcePods]; ok {
		v := int(pods.Value())
		used.Pods = &v
		hasUsed = true
	}
	if hasUsed {
		info.Used = used
	}

	return info
}

// quotaKey returns the key the quota holds for a requests resource: the key
// itself, or its legacy limits key when only that one is set.
func quotaKey(quota *corev1.ResourceQuota, requests corev1.ResourceName) corev1.ResourceName {
	if _, ok := quota.Spec.Hard[requests]; ok {
		return requests
	}
	if legacy := legacyQuotaResources[requests]; legacy != "" {
		if _, ok := quota.Spec.Hard[legacy]; ok {
			return legacy
		}
	}
	return requests
}

// canUpdateQuota checks if the new quota is valid and can be applied to the existing quota.
// A missing resource key in new is treated as a decrease to zero, except for a
// legacy limits.* key that new replaces with its requests.* key: the quota does
// not track requests usage yet, so there is nothing to compare the new value
// with, and the API server counts it once the quota is updated.
func canUpdateQuota(existing, new corev1.ResourceQuota) error {
	zero := resource.MustParse("0")
	for resName, existingQty := range existing.Spec.Hard {
		newQty, exists := new.Spec.Hard[resName]
		if !exists {
			if replacedByRequests(resName, new) {
				continue
			}
			newQty = zero
		} else if newQty.Cmp(existingQty) >= 0 {
			continue
		}
		usedQty, usedExists := existing.Status.Used[resName]
		if usedExists && usedQty.Cmp(newQty) > 0 {
			return fmt.Errorf("cannot decrease %s quota because current usage (%s) exceeds the new quota (%s)", resName, usedQty.String(), newQty.String())
		}
	}
	return nil
}

// replacedByRequests reports whether name is a legacy limits key whose
// requests key the new quota sets.
func replacedByRequests(name corev1.ResourceName, new corev1.ResourceQuota) bool {
	for requests, legacy := range legacyQuotaResources {
		if legacy == name {
			_, ok := new.Spec.Hard[requests]
			return ok
		}
	}
	return false
}
