package capps

import (
	"context"
	"fmt"
	"testing"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/dana-team/capp-backend/pkg/k8s"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	knativev1 "knative.dev/serving/pkg/apis/serving/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestPrepareCapp(t *testing.T) {
	const hostname = "app.example.com"

	source := &cappv1alpha1.Capp{
		ObjectMeta: metav1.ObjectMeta{
			Name:            "my-app",
			Namespace:       "source-ns",
			UID:             types.UID("abc-123"),
			ResourceVersion: "999",
			Generation:      5,
			CreationTimestamp: metav1.Time{
				Time: metav1.Now().Time,
			},
			ManagedFields: []metav1.ManagedFieldsEntry{
				{Manager: "controller"},
			},
			OwnerReferences: []metav1.OwnerReference{
				{Name: "parent", UID: "owner-uid"},
			},
			Labels:      map[string]string{"app": "test"},
			Annotations: map[string]string{"existing": "value"},
		},
		Spec: cappv1alpha1.CappSpec{
			ConfigurationSpec: knativev1.ConfigurationSpec{
				Template: knativev1.RevisionTemplateSpec{
					Spec: knativev1.RevisionSpec{
						PodSpec: corev1.PodSpec{
							Containers: []corev1.Container{
								{Image: "nginx:latest"},
							},
						},
					},
				},
			},
		},
		Status: cappv1alpha1.CappStatus{
			StateStatus: cappv1alpha1.StateStatus{State: "enabled"},
		},
	}

	t.Run("strips cluster-specific metadata", func(t *testing.T) {
		result := prepareCapp(source, "target-ns", "")

		assert.Equal(t, types.UID(""), result.UID)
		assert.Empty(t, result.ResourceVersion)
		assert.True(t, result.CreationTimestamp.IsZero())
		assert.Nil(t, result.ManagedFields)
		assert.Nil(t, result.OwnerReferences)
		assert.Equal(t, cappv1alpha1.CappStatus{}, result.Status)
		assert.Zero(t, result.Generation)
		assert.Empty(t, result.GenerateName)
	})

	t.Run("sets target namespace", func(t *testing.T) {
		result := prepareCapp(source, "other-ns", "")
		assert.Equal(t, "other-ns", result.Namespace)
	})

	t.Run("preserves name labels and spec", func(t *testing.T) {
		result := prepareCapp(source, "target-ns", "")

		assert.Equal(t, "my-app", result.Name)
		assert.Equal(t, map[string]string{"app": "test"}, result.Labels)
		assert.Equal(t, "nginx:latest", result.Spec.ConfigurationSpec.Template.Spec.PodSpec.Containers[0].Image)
	})

	t.Run("does not mutate source", func(t *testing.T) {
		original := source.DeepCopy()
		_ = prepareCapp(source, "target-ns", "")

		assert.Equal(t, original.UID, source.UID)
		assert.Equal(t, original.Namespace, source.Namespace)
		assert.Equal(t, original.ResourceVersion, source.ResourceVersion)
	})

	t.Run("adds bypass annotation when hostname is set", func(t *testing.T) {
		withHostname := source.DeepCopy()
		withHostname.Spec.RouteSpec.Hostname = hostname

		result := prepareCapp(withHostname, "target-ns", "")

		require.Contains(t, result.Annotations, migrationBypassAnnotation)
		assert.Equal(t, "true", result.Annotations[migrationBypassAnnotation])
		assert.Equal(t, "value", result.Annotations["existing"])
	})

	t.Run("no bypass annotation when hostname is empty", func(t *testing.T) {
		result := prepareCapp(source, "target-ns", "")
		assert.NotContains(t, result.Annotations, migrationBypassAnnotation)
	})

	t.Run("adds bypass annotation when source has nil annotations", func(t *testing.T) {
		withHostname := source.DeepCopy()
		withHostname.Spec.RouteSpec.Hostname = hostname
		withHostname.Annotations = nil

		result := prepareCapp(withHostname, "target-ns", "")

		require.NotNil(t, result.Annotations)
		assert.Equal(t, "true", result.Annotations[migrationBypassAnnotation])
	})

	t.Run("overrides hostname and skips bypass when targetHostname set", func(t *testing.T) {
		withHostname := source.DeepCopy()
		withHostname.Spec.RouteSpec.Hostname = hostname

		result := prepareCapp(withHostname, "target-ns", "new.example.com")

		assert.Equal(t, "new.example.com", result.Spec.RouteSpec.Hostname)
		assert.NotContains(t, result.Annotations, migrationBypassAnnotation)
	})
}

func TestPrepareDependentResource(t *testing.T) {
	t.Run("strips metadata from Secret", func(t *testing.T) {
		source := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "my-secret",
				Namespace:       "source-ns",
				UID:             types.UID("sec-uid"),
				ResourceVersion: "42",
				Generation:      3,
				CreationTimestamp: metav1.Time{
					Time: metav1.Now().Time,
				},
				ManagedFields: []metav1.ManagedFieldsEntry{
					{Manager: "controller"},
				},
				OwnerReferences: []metav1.OwnerReference{
					{Name: "parent"},
				},
				Labels: map[string]string{"team": "a"},
			},
			Data: map[string][]byte{"password": []byte("secret")},
		}

		result := prepareDependentResource(source, "target-ns")

		assert.Equal(t, "my-secret", result.Name)
		assert.Equal(t, "target-ns", result.Namespace)
		assert.Equal(t, types.UID(""), result.UID)
		assert.Empty(t, result.ResourceVersion)
		assert.True(t, result.CreationTimestamp.IsZero())
		assert.Nil(t, result.ManagedFields)
		assert.Nil(t, result.OwnerReferences)
		assert.Zero(t, result.Generation)
		assert.Equal(t, map[string]string{"team": "a"}, result.Labels)
		assert.Equal(t, []byte("secret"), result.Data["password"])
	})

	t.Run("strips metadata from ConfigMap", func(t *testing.T) {
		source := &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "my-cm",
				Namespace:       "source-ns",
				UID:             types.UID("cm-uid"),
				ResourceVersion: "10",
				Generation:      2,
				CreationTimestamp: metav1.Time{
					Time: metav1.Now().Time,
				},
				ManagedFields: []metav1.ManagedFieldsEntry{
					{Manager: "kubectl"},
				},
				OwnerReferences: []metav1.OwnerReference{
					{Name: "owner"},
				},
			},
			Data: map[string]string{"key": "value"},
		}

		result := prepareDependentResource(source, "target-ns")

		assert.Equal(t, "my-cm", result.Name)
		assert.Equal(t, "target-ns", result.Namespace)
		assert.Equal(t, types.UID(""), result.UID)
		assert.Empty(t, result.ResourceVersion)
		assert.True(t, result.CreationTimestamp.IsZero())
		assert.Nil(t, result.ManagedFields)
		assert.Nil(t, result.OwnerReferences)
		assert.Zero(t, result.Generation)
		assert.Equal(t, "value", result.Data["key"])
	})

	t.Run("does not mutate source", func(t *testing.T) {
		source := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{
				Name:            "keep",
				Namespace:       "source-ns",
				UID:             types.UID("orig"),
				ResourceVersion: "7",
			},
		}
		original := source.DeepCopy()
		_ = prepareDependentResource(source, "target-ns")

		assert.Equal(t, original.UID, source.UID)
		assert.Equal(t, original.Namespace, source.Namespace)
	})
}

var managedLabels = map[string]string{consts.ManagedLabelKey: consts.ManagedLabelValue}

// boundCapp returns a Capp in ns1 whose pod spec uses each named Secret
// through an env var and each named ConfigMap through envFrom.
func boundCapp(name string, secrets, configMaps []string) *cappv1alpha1.Capp {
	capp := makeCapp(name, "ns1")
	container := corev1.Container{Name: "app", Image: "nginx"}
	for _, s := range secrets {
		container.Env = append(container.Env, corev1.EnvVar{Name: "E_" + s, ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: s}, Key: "k"},
		}})
	}
	for _, cm := range configMaps {
		container.EnvFrom = append(container.EnvFrom, corev1.EnvFromSource{
			ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: cm}},
		})
	}
	capp.Spec.ConfigurationSpec.Template.Spec.Containers = []corev1.Container{container}
	return capp
}

func managedSecret(name, namespace, value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: managedLabels},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"k": []byte(value)},
	}
}

func managedConfigMap(name, namespace, value string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: managedLabels},
		Data:       map[string]string{"k": value},
	}
}

func TestListBoundResources(t *testing.T) {
	ctx := context.Background()

	t.Run("returns only managed objects the Capp is bound to", func(t *testing.T) {
		capp := boundCapp("app", []string{"bound", "unmanaged", "missing"}, []string{"cm"})
		unmanaged := managedSecret("unmanaged", "ns1", "v")
		unmanaged.Labels = nil
		k8sClient := testutil.FakeClient(t,
			managedSecret("bound", "ns1", "v"),
			unmanaged,
			managedSecret("unbound", "ns1", "v"),
			managedConfigMap("cm", "ns1", "v"),
			managedConfigMap("other-cm", "ns1", "v"),
			managedSecret("bound", "other-ns", "v"),
		)

		d, err := listBoundResources(ctx, k8sClient, capp)
		require.NoError(t, err)
		require.Len(t, d.secrets, 1)
		assert.Equal(t, "bound", d.secrets[0].Name)
		require.Len(t, d.configMaps, 1)
		assert.Equal(t, "cm", d.configMaps[0].Name)
	})

	t.Run("includes the log shipping password Secret", func(t *testing.T) {
		capp := makeCapp("app", "ns1")
		capp.Spec.LogSpec.PasswordSecret = "log-creds"
		k8sClient := testutil.FakeClient(t, managedSecret("log-creds", "ns1", "v"))

		d, err := listBoundResources(ctx, k8sClient, capp)
		require.NoError(t, err)
		require.Len(t, d.secrets, 1)
		assert.Equal(t, "log-creds", d.secrets[0].Name)
	})

	t.Run("includes the image update credential Secret", func(t *testing.T) {
		capp := makeCapp("app", "ns1")
		capp.Spec.ImageUpdate = &cappv1alpha1.ImageUpdateSpec{
			CredentialsSecretRef: cappv1alpha1.ImageUpdateSecretReference{Name: "registry-creds"},
		}
		k8sClient := testutil.FakeClient(t, managedSecret("registry-creds", "ns1", "v"))

		d, err := listBoundResources(ctx, k8sClient, capp)
		require.NoError(t, err)
		require.Len(t, d.secrets, 1)
		assert.Equal(t, "registry-creds", d.secrets[0].Name)
	})

	t.Run("a Capp bound to nothing carries nothing", func(t *testing.T) {
		k8sClient := testutil.FakeClient(t, managedSecret("s", "ns1", "v"), managedConfigMap("cm", "ns1", "v"))

		d, err := listBoundResources(ctx, k8sClient, makeCapp("app", "ns1"))
		require.NoError(t, err)
		assert.Empty(t, d.secrets)
		assert.Empty(t, d.configMaps)
	})

	t.Run("returns a read error", func(t *testing.T) {
		k8sClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				return fmt.Errorf("api down")
			},
		})
		_, err := listBoundResources(ctx, k8sClient, boundCapp("app", []string{"s"}, nil))
		require.ErrorContains(t, err, "api down")
	})
}

func TestSameContent(t *testing.T) {
	t.Run("secret", func(t *testing.T) {
		a := managedSecret("s", "ns1", "v")
		b := managedSecret("s", "ns2", "v")
		b.Labels = map[string]string{"other": "x"}
		b.Annotations = map[string]string{"a": "b"}
		immutable := true
		b.Immutable = &immutable
		assert.True(t, sameSecret(a, b), "labels, annotations and immutable are ignored")

		b.Data["k"] = []byte("w")
		assert.False(t, sameSecret(a, b), "different value")

		c := managedSecret("s", "ns2", "v")
		c.Data["extra"] = []byte("v")
		assert.False(t, sameSecret(a, c), "extra key")

		d := managedSecret("s", "ns2", "v")
		d.Type = corev1.SecretTypeDockerConfigJson
		assert.False(t, sameSecret(a, d), "different type")

		assert.True(t, sameSecret(&corev1.Secret{Data: nil}, &corev1.Secret{Data: map[string][]byte{}}), "nil equals empty")
	})

	t.Run("configmap", func(t *testing.T) {
		a := managedConfigMap("cm", "ns1", "v")
		b := managedConfigMap("cm", "ns2", "v")
		assert.True(t, sameConfigMap(a, b))

		b.BinaryData = map[string][]byte{"bin": {1}}
		assert.False(t, sameConfigMap(a, b), "binaryData differs")

		c := managedConfigMap("cm", "ns2", "w")
		assert.False(t, sameConfigMap(a, c), "data differs")

		assert.True(t, sameConfigMap(&corev1.ConfigMap{}, &corev1.ConfigMap{Data: map[string]string{}, BinaryData: map[string][]byte{}}), "nil equals empty")
	})
}

func secretsOf(objs ...*corev1.Secret) []corev1.Secret {
	out := make([]corev1.Secret, 0, len(objs))
	for _, o := range objs {
		out = append(out, *o)
	}
	return out
}

func requireConflict(t *testing.T, err error, contains string) {
	t.Helper()
	var apiErr *apierrors.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, apierrors.CodeConflict, apiErr.Code)
	assert.Contains(t, apiErr.Message, contains)
}

func TestCopyDependentResources(t *testing.T) {
	ctx := context.Background()
	getSecret := func(c client.Client, name string) error {
		return c.Get(ctx, client.ObjectKey{Namespace: "target-ns", Name: name}, &corev1.Secret{})
	}

	t.Run("creates missing objects on the target", func(t *testing.T) {
		src := managedSecret("s1", "src", "v")
		src.UID, src.ResourceVersion = "uid1", "1"
		targetClient := testutil.FakeClient(t)

		res, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets:    secretsOf(src),
			configMaps: []corev1.ConfigMap{*managedConfigMap("cm1", "src", "v")},
		})
		require.NoError(t, err)
		assert.Len(t, res.created.secrets, 1)
		assert.Len(t, res.created.configMaps, 1)
		assert.Empty(t, res.reusedSecrets)

		var s corev1.Secret
		require.NoError(t, targetClient.Get(ctx, client.ObjectKey{Namespace: "target-ns", Name: "s1"}, &s))
		assert.Equal(t, []byte("v"), s.Data["k"])
		require.NoError(t, targetClient.Get(ctx, client.ObjectKey{Namespace: "target-ns", Name: "cm1"}, &corev1.ConfigMap{}))
	})

	t.Run("reuses a managed object with the same content", func(t *testing.T) {
		existing := managedSecret("shared", "target-ns", "v")
		existing.Annotations = map[string]string{"note": "target only"}
		existingCM := managedConfigMap("shared-cm", "target-ns", "v")
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetName() == "shared" || obj.GetName() == "shared-cm" {
					t.Fatalf("reused object %s must not be written", obj.GetName())
				}
				return c.Create(ctx, obj, opts...)
			},
		}, existing, existingCM)

		res, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets:    secretsOf(managedSecret("shared", "src", "v"), managedSecret("own", "src", "v")),
			configMaps: []corev1.ConfigMap{*managedConfigMap("shared-cm", "src", "v")},
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"shared"}, res.reusedSecrets)
		assert.Equal(t, []string{"shared-cm"}, res.reusedConfigMaps)
		require.Len(t, res.created.secrets, 1)
		assert.Equal(t, "own", res.created.secrets[0].Name)
		assert.Empty(t, res.created.configMaps)
	})

	t.Run("conflict on different content, before any write", func(t *testing.T) {
		targetClient := testutil.FakeClient(t, managedSecret("s2", "target-ns", "old"))

		_, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets: secretsOf(managedSecret("s1", "src", "v"), managedSecret("s2", "src", "new")),
		})
		requireConflict(t, err, `Secret "s2" already exists on the target with different content`)
		assert.NotContains(t, err.Error(), "new")
		assert.Error(t, getSecret(targetClient, "s1"), "nothing is created after a conflict")
	})

	t.Run("conflict on an unmanaged object with the same content", func(t *testing.T) {
		unmanaged := managedConfigMap("cm", "target-ns", "v")
		unmanaged.Labels = nil
		targetClient := testutil.FakeClient(t, unmanaged)

		_, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			configMaps: []corev1.ConfigMap{*managedConfigMap("cm", "src", "v")},
		})
		requireConflict(t, err, `ConfigMap "cm" already exists on the target and is not managed`)
	})

	t.Run("succeeds with nothing to copy", func(t *testing.T) {
		res, err := copyDependentResources(ctx, testutil.FakeClient(t), "target-ns", dependents{})
		require.NoError(t, err)
		assert.Empty(t, res.created.secrets)
	})

	t.Run("AlreadyExists from a concurrent create is reused when it qualifies", func(t *testing.T) {
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetName() == "raced" {
					// Another migration creates the same object first.
					require.NoError(t, c.Create(ctx, managedSecret("raced", "target-ns", "v")))
				}
				return c.Create(ctx, obj, opts...)
			},
		})

		res, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets: secretsOf(managedSecret("raced", "src", "v")),
		})
		require.NoError(t, err)
		assert.Equal(t, []string{"raced"}, res.reusedSecrets)
		assert.Empty(t, res.created.secrets)
	})

	t.Run("AlreadyExists with different content is a conflict and rolls back", func(t *testing.T) {
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if obj.GetName() == "raced" {
					require.NoError(t, c.Create(ctx, managedSecret("raced", "target-ns", "other")))
				}
				return c.Create(ctx, obj, opts...)
			},
		})

		_, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets: secretsOf(managedSecret("first", "src", "v"), managedSecret("raced", "src", "v")),
		})
		requireConflict(t, err, `Secret "raced"`)
		require.Error(t, getSecret(targetClient, "first"), "first should have been cleaned up")
		assert.NoError(t, getSecret(targetClient, "raced"), "the other request's object is kept")
	})

	t.Run("rolls back created secrets on later secret create failure", func(t *testing.T) {
		var createCount int
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Secret); ok {
					createCount++
					if createCount == 2 {
						return fmt.Errorf("transient API error")
					}
				}
				return c.Create(ctx, obj, opts...)
			},
		})

		_, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets: secretsOf(managedSecret("s1", "src", "v"), managedSecret("s2", "src", "v")),
		})
		require.ErrorContains(t, err, "transient API error")
		assert.Error(t, getSecret(targetClient, "s1"), "s1 should have been cleaned up")
	})

	t.Run("rolls back created secrets but keeps reused ones on configmap create failure", func(t *testing.T) {
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.ConfigMap); ok {
					return fmt.Errorf("configmap create failed")
				}
				return c.Create(ctx, obj, opts...)
			},
		}, managedSecret("shared", "target-ns", "v"))

		_, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets:    secretsOf(managedSecret("s1", "src", "v"), managedSecret("shared", "src", "v")),
			configMaps: []corev1.ConfigMap{*managedConfigMap("cm1", "src", "v")},
		})
		require.Error(t, err)
		require.Error(t, getSecret(targetClient, "s1"), "s1 should have been cleaned up")
		assert.NoError(t, getSecret(targetClient, "shared"), "a reused object is never deleted")
	})

	t.Run("returns original error when cleanup also fails", func(t *testing.T) {
		var createCount int
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*corev1.Secret); ok {
					createCount++
					if createCount == 2 {
						return fmt.Errorf("create failed")
					}
				}
				return c.Create(ctx, obj, opts...)
			},
			Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
				return fmt.Errorf("delete also failed")
			},
		})

		_, err := copyDependentResources(ctx, targetClient, "target-ns", dependents{
			secrets: secretsOf(managedSecret("s1", "src", "v"), managedSecret("s2", "src", "v")),
		})
		require.ErrorContains(t, err, "create failed", "original error must be returned, not cleanup error")
	})
}

func TestResolveTargetHostname(t *testing.T) {
	tests := []struct {
		name           string
		sourceHostname string
		targetHostname string
		deleteSource   bool
		want           string
		wantErr        string
	}{
		{
			name:           "copy without hostname succeeds",
			sourceHostname: "", targetHostname: "", deleteSource: false,
			want: "",
		},
		{
			name:           "copy with hostname requires targetHostname",
			sourceHostname: "app.example.com", targetHostname: "", deleteSource: false,
			wantErr: "targetHostname is required",
		},
		{
			name:           "copy with same targetHostname rejected",
			sourceHostname: "app.example.com", targetHostname: "app.example.com", deleteSource: false,
			wantErr: "targetHostname must differ",
		},
		{
			name:           "copy with different targetHostname succeeds",
			sourceHostname: "app.example.com", targetHostname: "new.example.com", deleteSource: false,
			want: "new.example.com",
		},
		{
			name:           "rejects targetHostname when source has no hostname",
			sourceHostname: "", targetHostname: "new.example.com", deleteSource: false,
			wantErr: "targetHostname cannot be set",
		},
		{
			name:           "move with hostname without targetHostname uses bypass",
			sourceHostname: "app.example.com", targetHostname: "", deleteSource: true,
			want: "",
		},
		{
			name:           "move with same targetHostname treated as absent",
			sourceHostname: "app.example.com", targetHostname: "app.example.com", deleteSource: true,
			want: "",
		},
		{
			name:           "move with different targetHostname overrides",
			sourceHostname: "app.example.com", targetHostname: "new.example.com", deleteSource: true,
			want: "new.example.com",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := resolveTargetHostname(tt.sourceHostname, tt.targetHostname, tt.deleteSource)
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestPrepareCapp_StripsRolloutAnnotation(t *testing.T) {
	source := makeCapp("app1", "ns1")
	source.Annotations = map[string]string{k8s.AnnotationRollout: "promote:app-00002", "keep": "me"}
	source.Spec.RouteSpec.RolloutStrategy = &cappv1alpha1.RolloutStrategy{
		Stages: []cappv1alpha1.RolloutStage{{Percent: 50}},
	}

	target := prepareCapp(source, "ns2", "")

	assert.NotContains(t, target.Annotations, k8s.AnnotationRollout)
	assert.Equal(t, "me", target.Annotations["keep"])
	assert.NotNil(t, target.Spec.RouteSpec.RolloutStrategy)
}
