package capps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/namespaced/boundcapps"
	"github.com/dana-team/capp-backend/pkg/k8s"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/gin-gonic/gin"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// migrationBypassAnnotation tells the operator webhook to skip the DNS
// hostname uniqueness check during migration.
var migrationBypassAnnotation = consts.CappAPIGroup + "/skip-dns-check"

// prepareCapp returns a deep copy of source suitable for creation on the target cluster.
// It strips cluster-specific metadata (UID, resourceVersion, creationTimestamp, status,
// managedFields, ownerReferences) and sets the namespace to targetNamespace.
func prepareCapp(source *cappv1alpha1.Capp, targetNamespace, targetHostname string) *cappv1alpha1.Capp {
	target := source.DeepCopy()
	stripMetadata(target, targetNamespace)
	target.Status = cappv1alpha1.CappStatus{}
	delete(target.Annotations, k8s.AnnotationRollout)

	if targetHostname != "" {
		target.Spec.RouteSpec.Hostname = targetHostname
		return target
	}

	if source.Spec.RouteSpec.Hostname != "" {
		if target.Annotations == nil {
			target.Annotations = map[string]string{}
		}
		target.Annotations[migrationBypassAnnotation] = "true"
	}

	return target
}

// prepareDependentResource returns a deep copy of source with cluster-specific metadata
// stripped for creation on the target cluster. It handles any type that implements
// client.Object (Secret, ConfigMap, etc.).
func prepareDependentResource[T client.Object](source T, targetNamespace string) T {
	copied := source.DeepCopyObject()
	target, ok := copied.(T)
	if !ok {
		panic("DeepCopyObject returned unexpected type")
	}

	stripMetadata(target, targetNamespace)
	return target
}

// stripMetadata removes server-assigned metadata from a K8s object so it
// can be created on a different cluster or namespace.
func stripMetadata(obj client.Object, targetNamespace string) {
	obj.SetUID(types.UID(""))
	obj.SetResourceVersion("")
	obj.SetCreationTimestamp(metav1.Time{})
	obj.SetManagedFields(nil)
	obj.SetOwnerReferences(nil)
	obj.SetNamespace(targetNamespace)
	obj.SetGeneration(0)
	obj.SetGenerateName("")
}

// dependents are the Secrets and ConfigMaps a migration carries with a Capp.
type dependents struct {
	secrets    []corev1.Secret
	configMaps []corev1.ConfigMap
}

// listBoundResources returns the managed Secrets and ConfigMaps the Capp is
// bound to in any way (boundcapps.Referenced, which also counts the log
// shipping password Secret). A bound name that does not exist in the source
// namespace, or exists without the dana.io/capp-managed label, is left out:
// the backend migrates only what it manages.
func listBoundResources(ctx context.Context, k8sClient client.Client, capp *cappv1alpha1.Capp) (dependents, error) {
	secretNames, configMapNames := boundcapps.Referenced(&capp.Spec)
	var d dependents
	for _, name := range secretNames {
		var secret corev1.Secret
		found, err := getManaged(ctx, k8sClient, client.ObjectKey{Namespace: capp.Namespace, Name: name}, &secret)
		if err != nil {
			return dependents{}, err
		}
		if found {
			d.secrets = append(d.secrets, secret)
		}
	}
	for _, name := range configMapNames {
		var configMap corev1.ConfigMap
		found, err := getManaged(ctx, k8sClient, client.ObjectKey{Namespace: capp.Namespace, Name: name}, &configMap)
		if err != nil {
			return dependents{}, err
		}
		if found {
			d.configMaps = append(d.configMaps, configMap)
		}
	}
	return d, nil
}

// getManaged reads obj and reports whether it exists and carries the
// dana.io/capp-managed label.
func getManaged(ctx context.Context, k8sClient client.Client, key client.ObjectKey, obj client.Object) (bool, error) {
	if err := k8sClient.Get(ctx, key, obj); err != nil {
		if k8serrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return isManaged(obj), nil
}

func isManaged(obj client.Object) bool {
	return obj.GetLabels()[consts.ManagedLabelKey] == consts.ManagedLabelValue
}

// sameSecret reports whether two Secrets hold the same content. stringData is
// write-only (the API server merges it into data), so data covers it; nil and
// empty maps are equal. Labels, annotations and immutable are not compared:
// they differ per cluster without changing what a pod reads.
func sameSecret(a, b *corev1.Secret) bool {
	return a.Type == b.Type && maps.EqualFunc(a.Data, b.Data, bytes.Equal)
}

// sameConfigMap reports whether two ConfigMaps hold the same content, on the
// same terms as sameSecret.
func sameConfigMap(a, b *corev1.ConfigMap) bool {
	return maps.Equal(a.Data, b.Data) && maps.EqualFunc(a.BinaryData, b.BinaryData, bytes.Equal)
}

// cleanupResources deletes the given secrets and configmaps on a best-effort
// basis. Not-found errors are ignored; the first real error is returned.
// Callers pass only objects their own request created, never reused ones,
// because another Capp on the target may run on those.
func cleanupResources(ctx context.Context, k8sClient client.Client, namespace string, secrets []corev1.Secret, configMaps []corev1.ConfigMap) error {
	var cleanupErr error
	for i := range secrets {
		obj := &corev1.Secret{}
		obj.Name = secrets[i].Name
		obj.Namespace = namespace
		if err := k8sClient.Delete(ctx, obj); err != nil && !k8serrors.IsNotFound(err) && cleanupErr == nil {
			cleanupErr = err
		}
	}

	for i := range configMaps {
		obj := &corev1.ConfigMap{}
		obj.Name = configMaps[i].Name
		obj.Namespace = namespace
		if err := k8sClient.Delete(ctx, obj); err != nil && !k8serrors.IsNotFound(err) && cleanupErr == nil {
			cleanupErr = err
		}
	}

	return cleanupErr
}

// copyResult is what copyDependentResources did on the target.
type copyResult struct {
	// created holds the objects this request created: the only ones a
	// rollback may delete and the only ones whose desired state is recorded.
	created          dependents
	reusedSecrets    []string
	reusedConfigMaps []string
}

// copyDependentResources brings the Capp's dependents to the target. A
// dependent missing on the target is created. One that exists, is managed and
// has the same content is reused without a write, so Capps that share a Secret
// or ConfigMap can all be migrated to one target, and a request repeated after
// a partial failure finds its leftovers reusable. Any other existing object is
// a conflict, reported before the first write. If a create fails, the objects
// created so far are best-effort deleted; reused objects are never touched.
func copyDependentResources(ctx context.Context, targetClient client.Client, targetNamespace string, d dependents) (copyResult, error) {
	secrets, reusedSecrets, err := planCopies(ctx, targetClient, targetNamespace, "Secret", d.secrets, sameSecret)
	if err != nil {
		return copyResult{}, err
	}
	configMaps, reusedConfigMaps, err := planCopies(ctx, targetClient, targetNamespace, "ConfigMap", d.configMaps, sameConfigMap)
	if err != nil {
		return copyResult{}, err
	}

	res := copyResult{reusedSecrets: reusedSecrets, reusedConfigMaps: reusedConfigMaps}
	created, reused, err := createCopies(ctx, targetClient, targetNamespace, "Secret", secrets, sameSecret)
	res.created.secrets = created
	res.reusedSecrets = append(res.reusedSecrets, reused...)
	if err != nil {
		_ = cleanupResources(ctx, targetClient, targetNamespace, res.created.secrets, nil)
		return copyResult{}, err
	}
	created2, reused2, err := createCopies(ctx, targetClient, targetNamespace, "ConfigMap", configMaps, sameConfigMap)
	res.created.configMaps = created2
	res.reusedConfigMaps = append(res.reusedConfigMaps, reused2...)
	if err != nil {
		_ = cleanupResources(ctx, targetClient, targetNamespace, res.created.secrets, res.created.configMaps)
		return copyResult{}, err
	}
	return res, nil
}

// objectPtr is a pointer to a Kubernetes object type, so the helpers below can
// work on []corev1.Secret and []corev1.ConfigMap alike.
type objectPtr[T any] interface {
	*T
	client.Object
}

// planCopies splits sources into the ones to create on the target and the
// names of the ones to reuse, or returns the first conflict.
func planCopies[T any, PT objectPtr[T]](ctx context.Context, targetClient client.Client, targetNamespace, kind string, sources []T, same func(a, b PT) bool) ([]T, []string, error) {
	var toCreate []T
	var reused []string
	for i := range sources {
		src := PT(&sources[i])
		reuse, err := reusable(ctx, targetClient, client.ObjectKey{Namespace: targetNamespace, Name: src.GetName()}, kind, src, same)
		if err != nil {
			return nil, nil, err
		}
		if reuse {
			reused = append(reused, src.GetName())
		} else {
			toCreate = append(toCreate, sources[i])
		}
	}
	return toCreate, reused, nil
}

// createCopies creates each source on the target. An AlreadyExists answer
// means a concurrent request created it after planCopies looked, so the object
// is judged again: reused when it qualifies, a conflict otherwise. It returns
// what it created and reused so far, also on error.
func createCopies[T any, PT objectPtr[T]](ctx context.Context, targetClient client.Client, targetNamespace, kind string, sources []T, same func(a, b PT) bool) ([]T, []string, error) {
	var created []T
	var reused []string
	for i := range sources {
		src := PT(&sources[i])
		err := targetClient.Create(ctx, prepareDependentResource(src, targetNamespace))
		if err == nil {
			created = append(created, sources[i])
			continue
		}
		if !k8serrors.IsAlreadyExists(err) {
			return created, reused, err
		}
		reuse, rerr := reusable(ctx, targetClient, client.ObjectKey{Namespace: targetNamespace, Name: src.GetName()}, kind, src, same)
		if rerr != nil {
			return created, reused, rerr
		}
		if !reuse {
			// Gone again since the create; refuse rather than loop.
			return created, reused, apierrors.NewConflict(fmt.Sprintf("%s %q changed on the target during migration", kind, src.GetName()))
		}
		reused = append(reused, src.GetName())
	}
	return created, reused, nil
}

// reusable reports whether the object at key on the target can stand in for
// source: false when it does not exist, true when it is managed and holds the
// same content, and a conflict naming only kind and name otherwise. Values are
// never put in the error.
func reusable[T any, PT objectPtr[T]](ctx context.Context, targetClient client.Client, key client.ObjectKey, kind string, source PT, same func(a, b PT) bool) (bool, error) {
	existing := PT(new(T))
	if err := targetClient.Get(ctx, key, existing); err != nil {
		if k8serrors.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if !isManaged(existing) {
		return false, apierrors.NewConflict(fmt.Sprintf("%s %q already exists on the target and is not managed by capp-backend", kind, key.Name))
	}
	if !same(source, existing) {
		return false, apierrors.NewConflict(fmt.Sprintf("%s %q already exists on the target with different content", kind, key.Name))
	}
	return true, nil
}

// resolveTargetHostname validates the targetHostname field against the source
// Capp's hostname and the deleteSource flag. It returns the effective hostname
// to pass to prepareCapp, or an error if the combination is invalid.
func resolveTargetHostname(sourceHostname, targetHostname string, deleteSource bool) (string, error) {
	if targetHostname != "" && sourceHostname == "" {
		return "", apierrors.NewBadRequest("targetHostname cannot be set when the source Capp has no hostname")
	}

	if sourceHostname != "" && !deleteSource {
		if targetHostname == "" {
			return "", apierrors.NewBadRequest("targetHostname is required when copying a Capp with a custom hostname")
		}
		if targetHostname == sourceHostname {
			return "", apierrors.NewBadRequest("targetHostname must differ from the source hostname")
		}
	}

	if deleteSource && targetHostname == sourceHostname {
		return "", nil
	}

	return targetHostname, nil
}

func (h *Handler) kubernetesMigrationTarget(c *gin.Context, req MigrateRequest) client.Client {
	credVal, exists := c.Get(string(middleware.CredentialKey))
	if !exists {
		apierrors.Respond(c, apierrors.NewInternal(fmt.Errorf("credential not found in context")))
		return nil
	}
	cred, ok := credVal.(auth.ClusterCredential)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(fmt.Errorf("credential has unexpected type in context")))
		return nil
	}

	targetCC, err := h.clusterMgr.Get(req.TargetCluster)
	if err != nil {
		if errors.Is(err, cluster.ErrClusterNotFound) {
			apierrors.Respond(c, apierrors.NewClusterNotFound(req.TargetCluster))
			return nil
		}
		apierrors.Respond(c, apierrors.NewInternal(err))
		return nil
	}
	if !targetCC.IsHealthy() {
		apierrors.Respond(c, apierrors.NewClusterUnhealthy(req.TargetCluster))
		return nil
	}

	if !h.clusterMgr.IsNamespaceAllowed(targetCC, req.TargetNamespace) {
		apierrors.Respond(c, apierrors.NewNamespaceDenied(req.TargetNamespace, req.TargetCluster))
		return nil
	}

	targetClient, err := h.clusterMgr.ClientFor(targetCC, cred)
	if err != nil {
		apierrors.Respond(c, apierrors.NewInternal(fmt.Errorf("build target client: %w", err)))
		return nil
	}

	var targetNS corev1.Namespace
	if err := targetClient.Get(c.Request.Context(), client.ObjectKey{Name: req.TargetNamespace}, &targetNS); err != nil {
		if k8serrors.IsNotFound(err) {
			apierrors.Respond(c, apierrors.NewNotFound("Namespace", req.TargetNamespace))
			return nil
		}
		apierrors.Respond(c, err)
		return nil
	}

	return targetClient
}

// recordMigrated records the desired state of everything a migration created.
// The copies are recorded as they were created, so drift of the source is
// carried over as the target's desired state.
func (h *Handler) recordMigrated(c *gin.Context, targetClient client.Client, req MigrateRequest, capp *cappv1alpha1.Capp, secrets []corev1.Secret, configMaps []corev1.ConfigMap) []Warning {
	if !h.tracker.Enabled() {
		return nil
	}
	ref := func(kind desiredstate.Kind, name string) desiredstate.Ref {
		return desiredstate.Ref{Cluster: req.TargetCluster, Kind: kind, Namespace: req.TargetNamespace, Name: name}
	}
	warnings := h.tracker.Record(c, ref(desiredstate.KindCapp, capp.Name), targetClient, capp)
	for i := range secrets {
		copied := prepareDependentResource(&secrets[i], req.TargetNamespace)
		warnings = append(warnings, h.tracker.Record(c, ref(desiredstate.KindSecret, copied.Name), targetClient, copied)...)
	}
	for i := range configMaps {
		copied := prepareDependentResource(&configMaps[i], req.TargetNamespace)
		warnings = append(warnings, h.tracker.Record(c, ref(desiredstate.KindConfigMap, copied.Name), targetClient, copied)...)
	}
	return warnings
}
