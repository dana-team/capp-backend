// Package boundcapps finds the Capps that reference a Secret or ConfigMap and
// restarts the ones that opted in to reload on change.
//
// A Capp opts in with the annotation consts.BoundResourceRolloutAnnotation set
// to "true". A restart records the resource's resourceVersion in
// consts.BoundResourceVersionsAnnotation on the Capp. That key is deliberately
// outside the rcs.dana.io/ prefix: the operator copies only non-rcs.dana.io
// Capp annotations into the Knative revision template, so changing it is what
// makes Knative create a new revision.
//
// Keying restarts on resourceVersion rather than on a timestamp or a data diff
// makes them exact and idempotent: every update has a new resourceVersion, so
// two updates within the same second each restart the Capp, and retrying a
// PUT whose restarts partly failed restarts only the Capps still behind.
package boundcapps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dana-team/capp-backend/internal/resources/consts"
	api "github.com/dana-team/capp-backend/pkg/api/boundcapps"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	fissionv1 "github.com/fission/fission/pkg/apis/core/v1"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/client-go/util/retry"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Kind is the kind of resource a Capp can be bound to.
type Kind string

const (
	KindSecret    Kind = "Secret"
	KindConfigMap Kind = "ConfigMap"
)

// Response lives in pkg/api/boundcapps so clients can use it without this
// package's Kubernetes dependencies.
type Response = api.Response

// Find lists the Capps in namespace that reference the resource of the given
// kind and name.
//
// Secrets referenced only by spec.logSpec.passwordSecret are bound (so
// deleting them is refused) but never reloaded: the operator reads those
// Secrets for log shipping, not the Capp's pods, so restarting the pods would
// not pick up the change.
func Find(ctx context.Context, k8sClient client.Client, namespace string, kind Kind, name string) (Response, error) {
	cappList := &cappv1alpha1.CappList{}
	if err := k8sClient.List(ctx, cappList, client.InNamespace(namespace)); err != nil {
		return Response{}, err
	}

	resp := Response{BoundCapps: []string{}, ToReload: []string{}}
	for i := range cappList.Items {
		capp := &cappList.Items[i]
		inPods := references(&capp.Spec.ConfigurationSpec.Template.Spec.PodSpec, kind, name)
		if !inPods && !specReferences(&capp.Spec, kind, name) {
			continue
		}
		resp.BoundCapps = append(resp.BoundCapps, capp.Name)
		if inPods && ReloadEnabled(capp.Annotations) {
			resp.ToReload = append(resp.ToReload, capp.Name)
		}
	}
	return resp, nil
}

// FunctionGuard makes a Secret or ConfigMap handler treat cfunc functions as
// users of its resource: delete is refused while one reads it, and the bound
// route lists them. The zero value is off, which is right for a backend that
// does not serve cfunc functions, because the check lists Fission objects.
type FunctionGuard struct {
	Enabled bool
}

// Bound returns the cfunc functions that read the resource, or an empty
// list when the guard is off.
func (g FunctionGuard) Bound(ctx context.Context, k8sClient client.Client, namespace string, kind Kind, name string) ([]string, error) {
	if !g.Enabled {
		return []string{}, nil
	}
	return FindFunctions(ctx, k8sClient, namespace, kind, name)
}

// FindFunctions lists the cfunc functions in namespace that read the resource
// of the given kind and name as files. Fission loads a function's Secrets and
// ConfigMaps when a pod takes the function, so deleting one breaks the next
// pod.
//
// Two answers of the list mean "none that this caller is concerned with" and
// not a failure. A cluster without the Fission CRDs has no functions. And a
// caller who may not list Functions cannot create one either: a Role that
// grants Secrets and ConfigMaps but nothing of Fission worked before
// functions existed and must go on working, so the guard is skipped for it
// and does not turn its delete into a 403.
func FindFunctions(ctx context.Context, k8sClient client.Client, namespace string, kind Kind, name string) ([]string, error) {
	functions := &fissionv1.FunctionList{}
	if err := k8sClient.List(ctx, functions, client.InNamespace(namespace)); err != nil {
		if meta.IsNoMatchError(err) || k8serrors.IsForbidden(err) {
			return []string{}, nil
		}
		return nil, err
	}

	bound := []string{}
	for i := range functions.Items {
		fn := &functions.Items[i]
		if functionReferences(fn, kind, name) {
			bound = append(bound, fn.Name)
		}
	}
	return bound, nil
}

func functionReferences(fn *fissionv1.Function, kind Kind, name string) bool {
	if kind == KindSecret {
		for _, ref := range fn.Spec.Secrets {
			if ref.Name == name {
				return true
			}
		}
		return false
	}
	for _, ref := range fn.Spec.ConfigMaps {
		if ref.Name == name {
			return true
		}
	}
	return false
}

// ReloadEnabled reports whether the Capp annotations opt in to reload on change.
func ReloadEnabled(annotations map[string]string) bool {
	return annotations[consts.BoundResourceRolloutAnnotation] == consts.BoundResourceRolloutEnabled
}

// TriggerRollouts restarts each named Capp that has not yet been restarted for
// resourceVersion of the given resource. Capps that no longer opt in, or that
// already record this resourceVersion, are left unchanged. All failures are
// returned joined; calling it again retries only the Capps that failed.
func TriggerRollouts(ctx context.Context, k8sClient client.Client, namespace string, cappNames []string, kind Kind, resourceName, resourceVersion string) error {
	now := time.Now().UTC().Format(time.RFC3339)
	key := versionKey(kind, resourceName)

	var errs []error
	for _, cappName := range cappNames {
		if err := triggerRollout(ctx, k8sClient, namespace, cappName, key, resourceVersion, now); err != nil {
			errs = append(errs, fmt.Errorf("capp %s: %w", cappName, err))
		}
	}
	return errors.Join(errs...)
}

func triggerRollout(ctx context.Context, k8sClient client.Client, namespace, cappName, key, resourceVersion, now string) error {
	// The versions annotation is read-modify-write, so use an optimistic Update
	// and retry on conflict: two resources restarting the same Capp at once
	// must not drop each other's entries.
	return retry.RetryOnConflict(retry.DefaultRetry, func() error {
		capp := &cappv1alpha1.Capp{}
		if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: cappName}, capp); err != nil {
			return err
		}
		if !ReloadEnabled(capp.Annotations) {
			return nil
		}

		versions := parseVersions(capp.Annotations[consts.BoundResourceVersionsAnnotation])
		if versions[key] == resourceVersion {
			return nil
		}
		versions[key] = resourceVersion
		pruneVersions(versions, &capp.Spec.ConfigurationSpec.Template.Spec.PodSpec)

		encoded, err := json.Marshal(versions) // map keys are sorted, so the value is stable
		if err != nil {
			return err
		}
		capp.Annotations[consts.BoundResourceVersionsAnnotation] = string(encoded)
		capp.Annotations[consts.RestartedAtAnnotation] = now
		capp.Annotations[consts.RestartReasonAnnotation] = key
		return k8sClient.Update(ctx, capp)
	})
}

func versionKey(kind Kind, name string) string { return string(kind) + "/" + name }

// parseVersions decodes the versions annotation; a missing or malformed value
// yields an empty map, which at worst causes one extra restart.
func parseVersions(raw string) map[string]string {
	versions := map[string]string{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &versions); err != nil {
			return map[string]string{}
		}
	}
	return versions
}

// pruneVersions drops entries for resources the pod spec no longer references,
// so the annotation does not grow as references are removed.
func pruneVersions(versions map[string]string, spec *corev1.PodSpec) {
	for key := range versions {
		kind, name, ok := strings.Cut(key, "/")
		if !ok || !references(spec, Kind(kind), name) {
			delete(versions, key)
		}
	}
}

// specReferences reports whether Capp settings outside the pod template use the
// resource: the log shipping password Secret.
func specReferences(spec *cappv1alpha1.CappSpec, kind Kind, name string) bool {
	return kind == KindSecret && spec.LogSpec.PasswordSecret == name
}

// references reports whether any container or volume in the pod spec uses the resource.
func references(spec *corev1.PodSpec, kind Kind, name string) bool {
	return walkPodSpec(spec, func(k Kind, n string) bool { return k == kind && n == name })
}

// Referenced returns the names of the Secrets and ConfigMaps the Capp is bound
// to in any way: everything Find counts, including the log shipping password
// Secret. Each name appears once, in the order first seen. Migration uses it to
// copy what the Capp needs, so it shares the walk with the delete guard and
// cannot disagree with it.
func Referenced(spec *cappv1alpha1.CappSpec) (secrets, configMaps []string) {
	seen := map[Kind]map[string]bool{KindSecret: {}, KindConfigMap: {}}
	add := func(kind Kind, name string) bool {
		if name == "" || seen[kind][name] {
			return false
		}
		seen[kind][name] = true
		if kind == KindSecret {
			secrets = append(secrets, name)
		} else {
			configMaps = append(configMaps, name)
		}
		return false
	}
	walkPodSpec(&spec.ConfigurationSpec.Template.Spec.PodSpec, add)
	add(KindSecret, spec.LogSpec.PasswordSecret)
	if spec.ImageUpdate != nil {
		add(KindSecret, spec.ImageUpdate.CredentialsSecretRef.Name)
	}
	return secrets, configMaps
}

// walkPodSpec calls visit for every Secret and ConfigMap the pod spec uses and
// stops as soon as visit returns true, which it then returns.
func walkPodSpec(spec *corev1.PodSpec, visit func(Kind, string) bool) bool {
	for _, ps := range spec.ImagePullSecrets {
		if visit(KindSecret, ps.Name) {
			return true
		}
	}
	for _, containers := range [][]corev1.Container{spec.InitContainers, spec.Containers} {
		for i := range containers {
			if walkContainer(&containers[i], visit) {
				return true
			}
		}
	}
	for i := range spec.Volumes {
		if walkVolume(&spec.Volumes[i].VolumeSource, visit) {
			return true
		}
	}
	return false
}

func walkContainer(c *corev1.Container, visit func(Kind, string) bool) bool {
	for _, ef := range c.EnvFrom {
		if ef.SecretRef != nil && visit(KindSecret, ef.SecretRef.Name) {
			return true
		}
		if ef.ConfigMapRef != nil && visit(KindConfigMap, ef.ConfigMapRef.Name) {
			return true
		}
	}
	for _, e := range c.Env {
		if e.ValueFrom == nil {
			continue
		}
		if e.ValueFrom.SecretKeyRef != nil && visit(KindSecret, e.ValueFrom.SecretKeyRef.Name) {
			return true
		}
		if e.ValueFrom.ConfigMapKeyRef != nil && visit(KindConfigMap, e.ValueFrom.ConfigMapKeyRef.Name) {
			return true
		}
	}
	return false
}

func walkVolume(v *corev1.VolumeSource, visit func(Kind, string) bool) bool {
	if v.Secret != nil && visit(KindSecret, v.Secret.SecretName) {
		return true
	}
	if v.ConfigMap != nil && visit(KindConfigMap, v.ConfigMap.Name) {
		return true
	}
	if v.Projected == nil {
		return false
	}
	for _, src := range v.Projected.Sources {
		if src.Secret != nil && visit(KindSecret, src.Secret.Name) {
			return true
		}
		if src.ConfigMap != nil && visit(KindConfigMap, src.ConfigMap.Name) {
			return true
		}
	}
	return false
}
