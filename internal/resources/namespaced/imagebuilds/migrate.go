package imagebuilds

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/namespaced"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	apierrorsk8s "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func (h *Handler) migrate(c *gin.Context) {
	var req api.MigrateRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.TargetCluster == "" || req.TargetNamespace == "" {
		apierrors.Respond(c, apierrors.NewBadRequest("targetCluster and targetNamespace are required"))
		return
	}
	if req.TargetCluster == c.Param("cluster") && req.TargetNamespace == c.Param("namespace") {
		apierrors.Respond(c, apierrors.NewBadRequest("cannot migrate to the same cluster and namespace"))
		return
	}
	sourceClient, targetClient, ok := h.migrationClients(c, req)
	if !ok {
		return
	}
	source := newObject(c.Param("namespace"), c.Param("name"))
	if err := sourceClient.Get(c.Request.Context(), client.ObjectKeyFromObject(source), source); err != nil {
		if apierrorsk8s.IsNotFound(err) {
			err = apierrors.NewNotFound(consts.ImageBuildResourceKind, source.GetName())
		}
		apierrors.Respond(c, err)
		return
	}
	annotations := source.GetAnnotations()
	if annotations[consts.ImageBuildGitWebhookSecretNameAnnotation] != "" || annotations[consts.ImageBuildGitWebhookSecretKeyAnnotation] != "" {
		apierrors.Respond(c, apierrors.NewConflict("remove gitWebhook before migration and configure it again at the destination"))
		return
	}
	if !migrationReady(source) {
		apierrors.Respond(c, apierrors.NewConflict("ImageBuild migration requires a terminal build and no pending request"))
		return
	}
	excludeSource := req.DeleteSource && req.TargetCluster == c.Param("cluster")
	if err := checkMigrationOutput(c.Request.Context(), targetClient, source, excludeSource); err != nil {
		apierrors.Respond(c, err)
		return
	}
	target := newObject(req.TargetNamespace, source.GetName())
	state, err := desiredstate.StateOf(source)
	if err == nil {
		err = state.Apply(target)
	}
	if err != nil {
		apierrors.Respond(c, apierrors.NewInternal(err))
		return
	}
	if err := targetClient.Create(c.Request.Context(), target); err != nil {
		apierrors.Respond(c, err)
		return
	}
	warnings := h.tracker.Record(c, imageBuildRefFor(req.TargetCluster, req.TargetNamespace, target.GetName()), targetClient, target)
	if req.DeleteSource {
		uid, resourceVersion := source.GetUID(), source.GetResourceVersion()
		if err := sourceClient.Delete(c.Request.Context(), source, client.Preconditions{UID: &uid, ResourceVersion: &resourceVersion}); err != nil {
			cleanupErr := targetClient.Delete(c.Request.Context(), target)
			_ = h.tracker.Forget(c, imageBuildRefFor(req.TargetCluster, req.TargetNamespace, target.GetName()), targetClient, target)
			if cleanupErr != nil {
				apierrors.Respond(c, apierrors.NewInternal(fmt.Errorf("migration source could not be removed and destination cleanup failed")))
				return
			}
			apierrors.Respond(c, err)
			return
		}
		warnings = append(warnings, h.tracker.Forget(c, imageBuildRef(c, source.GetNamespace(), source.GetName()), sourceClient, source)...)
	}
	c.JSON(http.StatusOK, api.MigrateResponse{
		Name: source.GetName(), SourceCluster: c.Param("cluster"), SourceNamespace: source.GetNamespace(),
		TargetCluster: req.TargetCluster, TargetNamespace: req.TargetNamespace, SourceDeleted: req.DeleteSource, Warnings: warnings,
	})
}

func (h *Handler) migrationClients(c *gin.Context, req api.MigrateRequest) (client.Client, client.Client, bool) {
	if policy.Enabled(c) {
		source, target, ok := policy.PrepareMigration(c, req.TargetCluster, req.TargetNamespace)
		return source, target, ok
	}
	source := namespaced.ExtractClient(c)
	if source == nil {
		return nil, nil, false
	}
	if h.clusterMgr == nil {
		apierrors.Respond(c, apierrors.NewInternal(fmt.Errorf("cluster manager is unavailable")))
		return nil, nil, false
	}
	credentialValue, found := c.Get(string(middleware.CredentialKey))
	credential, valid := credentialValue.(auth.ClusterCredential)
	if !found || !valid {
		apierrors.Respond(c, apierrors.NewInternal(fmt.Errorf("request credential is unavailable")))
		return nil, nil, false
	}
	clusterClient, err := h.clusterMgr.Get(req.TargetCluster)
	if err != nil {
		if errors.Is(err, cluster.ErrClusterNotFound) {
			apierrors.Respond(c, apierrors.NewClusterNotFound(req.TargetCluster))
		} else {
			apierrors.Respond(c, apierrors.NewInternal(err))
		}
		return nil, nil, false
	}
	if !clusterClient.IsHealthy() {
		apierrors.Respond(c, apierrors.NewClusterUnhealthy(req.TargetCluster))
		return nil, nil, false
	}
	if !h.clusterMgr.IsNamespaceAllowed(clusterClient, req.TargetNamespace) {
		apierrors.Respond(c, apierrors.NewNamespaceDenied(req.TargetNamespace, req.TargetCluster))
		return nil, nil, false
	}
	target, err := h.clusterMgr.ClientFor(clusterClient, credential)
	if err != nil {
		apierrors.Respond(c, apierrors.NewInternal(err))
		return nil, nil, false
	}
	var namespace corev1.Namespace
	if err := target.Get(c.Request.Context(), client.ObjectKey{Name: req.TargetNamespace}, &namespace); err != nil {
		if apierrorsk8s.IsNotFound(err) {
			err = apierrors.NewNotFound("Namespace", req.TargetNamespace)
		}
		apierrors.Respond(c, err)
		return nil, nil, false
	}
	return source, target, true
}

func migrationReady(source *unstructured.Unstructured) bool {
	spec, _, _ := unstructured.NestedMap(source.Object, "spec")
	if _, onPush := spec["onPush"]; onPush {
		return false
	}
	if rebuild, found, _ := unstructured.NestedString(source.Object, "spec", "rebuild", "mode"); found && rebuild == "OnPush" {
		return false
	}
	if source.GetAnnotations()[rebuildRequestAnnotation] != "" {
		return false
	}
	pending, found, _ := unstructured.NestedSlice(source.Object, "status", "pendingRebuildRequests")
	if found && len(pending) > 0 {
		return false
	}
	conditions, found, _ := unstructured.NestedSlice(source.Object, "status", "conditions")
	for _, item := range conditions {
		condition, ok := item.(map[string]any)
		if !ok {
			return false
		}
		status, valid := condition["status"].(string)
		if !valid || status != "True" && status != "False" {
			return false
		}
	}
	if found && len(conditions) > 0 {
		return true
	}
	latest, found, _ := unstructured.NestedString(source.Object, "status", "latestImage")
	return found && latest != ""
}

func checkMigrationOutput(ctx context.Context, target client.Client, source *unstructured.Unstructured, excludeSource bool) error {
	image, found, err := unstructured.NestedString(source.Object, "spec", "output", "image")
	if err != nil || !found {
		return apierrors.NewBadRequest("ImageBuild output image is invalid")
	}
	wanted, err := imageRepository(image)
	if err != nil {
		return apierrors.NewBadRequest("ImageBuild output image is invalid")
	}
	excludeNamespace, excludeName := "", ""
	if excludeSource {
		excludeNamespace, excludeName = source.GetNamespace(), source.GetName()
	}
	conflict, malformed, err := imageBuildRepositoryConflict(ctx, target, wanted, excludeNamespace, excludeName)
	if err != nil {
		return err
	}
	if malformed != nil {
		return apierrors.NewInternal(malformed)
	}
	if conflict {
		return apierrors.NewConflict("an ImageBuild already owns this output repository on the target cluster")
	}
	return nil
}

func imageBuildRefFor(clusterName, namespace, name string) desiredstate.Ref {
	return desiredstate.Ref{Cluster: clusterName, Kind: desiredstate.KindImageBuild, Namespace: namespace, Name: name}
}
