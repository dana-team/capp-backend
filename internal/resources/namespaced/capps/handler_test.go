package capps

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/dana-team/capp-backend/pkg/k8s"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func makeCapp(name, namespace string) *cappv1alpha1.Capp {
	return &cappv1alpha1.Capp{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace},
	}
}

func makeSizes() config.CappSizes {
	small := config.ResourceSize{
		Requests: config.ResourceQuantities{CPU: "100m", Memory: "128Mi"},
		Limits:   config.ResourceQuantities{CPU: "200m", Memory: "256Mi"},
	}
	medium := config.ResourceSize{
		Requests: config.ResourceQuantities{CPU: "200m", Memory: "256Mi"},
		Limits:   config.ResourceQuantities{CPU: "400m", Memory: "512Mi"},
	}
	large := config.ResourceSize{
		Requests: config.ResourceQuantities{CPU: "400m", Memory: "512Mi"},
		Limits:   config.ResourceQuantities{CPU: "800m", Memory: "1Gi"},
	}
	return config.CappSizes{
		Small:  small,
		Medium: medium,
		Large:  large,
	}
}

// mustHandler calls New and fails the test immediately if it errors, so
// call sites that always pass a valid configuration don't need to repeat
// that check.
func mustHandler(t *testing.T, clusterMgr cluster.ClusterManager, sizes config.CappSizes) *Handler {
	o := config.ObservabilityConfig{}
	t.Helper()
	h, err := New(clusterMgr, sizes, o)
	require.NoError(t, err)
	return h
}

func engine(t *testing.T, objects ...client.Object) *testutil.EngineHelper {
	return testutil.NewEngineHelper(t, testutil.FakeClient(t, objects...), mustHandler(t, nil, makeSizes()))
}

// failWrites returns a fake client whose Update, Patch and Delete calls fail
// while reads succeed.
func failWrites(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	writeErr := errors.New("write failed")
	return fake.NewClientBuilder().
		WithScheme(testutil.TestScheme(t)).
		WithObjects(objects...).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(context.Context, client.WithWatch, client.Object, ...client.UpdateOption) error {
				return writeErr
			},
			Patch: func(context.Context, client.WithWatch, client.Object, client.Patch, ...client.PatchOption) error {
				return writeErr
			},
			Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
				return writeErr
			},
		}).Build()
}

func getCapp(t *testing.T, k8sClient client.Client) (*cappv1alpha1.Capp, error) {
	t.Helper()
	var capp cappv1alpha1.Capp
	err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "ns1", Name: "app1"}, &capp)
	return &capp, err
}

// -- ListAll tests --

func TestListAll_Success(t *testing.T) {
	w := engine(t, makeCapp("app1", "ns1")).Get("/capps")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp CappListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 1, resp.Total)
}

func TestListAll_Empty(t *testing.T) {
	w := engine(t).Get("/capps")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp CappListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 0, resp.Total)
}

// -- List by namespace tests --

func TestList_Success(t *testing.T) {
	w := engine(t, makeCapp("app1", "ns1"), makeCapp("app2", "ns2")).
		Get("/namespaces/ns1/capps")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp CappListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 1, resp.Total)
	assert.Equal(t, "app1", resp.Items[0].Name)
}

// -- Get tests --

func TestGet_Success(t *testing.T) {
	w := engine(t, makeCapp("app1", "ns1")).Get("/namespaces/ns1/capps/app1")

	assert.Equal(t, http.StatusOK, w.Code)
	var resp CappResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "app1", resp.Name)
}

func TestGet_NotFound(t *testing.T) {
	w := engine(t).Get("/namespaces/ns1/capps/missing")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// -- Create tests --

func TestCreate_Success(t *testing.T) {
	w := engine(t).PostJSON("/namespaces/ns1/capps",
		CappRequest{Name: "new-app", Image: "nginx"})

	assert.Equal(t, http.StatusCreated, w.Code)
	var resp CappResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "new-app", resp.Name)
	assert.Equal(t, "ns1", resp.Namespace)
}

func TestCreate_BadJSON(t *testing.T) {
	w := engine(t).Post("/namespaces/ns1/capps", bytes.NewBufferString("{invalid"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestCreate_InvalidImageModeDoesNotWrite(t *testing.T) {
	tag := "stable"
	req := CappRequest{
		Name:          "new-app",
		Image:         "nginx:latest",
		ContainerName: "web",
		ImageUpdate: &ImageUpdate{
			Repository:           "ghcr.io/example/new-app",
			CredentialsSecretRef: "registry-credentials",
			Tag:                  &tag,
		},
	}

	k8sClient := testutil.FakeClient(t)
	e := testutil.NewEngineHelper(t, k8sClient, mustHandler(t, nil, makeSizes()))
	w := e.PostJSON("/namespaces/ns1/capps", req)
	assert.Equal(t, http.StatusBadRequest, w.Code)

	var capps cappv1alpha1.CappList
	require.NoError(t, k8sClient.List(context.Background(), &capps, client.InNamespace("ns1")))
	assert.Empty(t, capps.Items)
}

// -- Update tests --

func TestUpdate_Success(t *testing.T) {
	w := engine(t, makeCapp("app1", "ns1")).PutJSON("/namespaces/ns1/capps/app1",
		CappRequest{Name: "app1", Image: "nginx:2"})
	assert.Equal(t, http.StatusOK, w.Code)
}

func TestUpdate_NotFound(t *testing.T) {
	w := engine(t).PutJSON("/namespaces/ns1/capps/missing",
		CappRequest{Name: "missing", Image: "nginx"})
	assert.Equal(t, http.StatusNotFound, w.Code)
}

func TestUpdate_BadJSON(t *testing.T) {
	w := engine(t, makeCapp("app1", "ns1")).Put("/namespaces/ns1/capps/app1",
		bytes.NewBufferString("{bad"))
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUpdate_InvalidImageModeDoesNotWrite(t *testing.T) {
	tag := "stable"
	existing := makeCapp("app1", "ns1")
	existing.Spec.ConfigurationSpec.Template.Spec.Containers = []corev1.Container{{Image: "nginx:1"}}
	k8sClient := testutil.FakeClient(t, existing)
	e := testutil.NewEngineHelper(t, k8sClient, mustHandler(t, nil, makeSizes()))
	w := e.PutJSON("/namespaces/ns1/capps/app1", CappRequest{
		Name:          "app1",
		Image:         "nginx:latest",
		ContainerName: "web",
		ImageUpdate: &ImageUpdate{
			Repository:           "ghcr.io/example/app1",
			CredentialsSecretRef: "registry-credentials",
			Tag:                  &tag,
		},
	})
	assert.Equal(t, http.StatusBadRequest, w.Code)
	updated, err := getCapp(t, k8sClient)
	require.NoError(t, err)
	assert.Equal(t, "nginx:1", updated.Spec.ConfigurationSpec.Template.Spec.Containers[0].Image)
}

func TestUpdate_PreservesMetadata(t *testing.T) {
	capp := makeCapp("app1", "ns1")
	capp.Labels = map[string]string{k8s.LabelBackupToGit: "true", "team": "alpha"}
	capp.Annotations = map[string]string{"argocd.argoproj.io/tracking-id": "app:rcs.dana.io/Capp:ns1/app1"}
	capp.Finalizers = []string{"dana.io/capp-cleanup"}

	k8sClient := testutil.FakeClient(t, capp)
	e := testutil.NewEngineHelper(t, k8sClient, mustHandler(t, nil, makeSizes()))

	w := e.PutJSON("/namespaces/ns1/capps/app1", CappRequest{Name: "app1", Image: "nginx:2"})
	require.Equal(t, http.StatusOK, w.Code)

	updated, err := getCapp(t, k8sClient)
	require.NoError(t, err)
	assert.Equal(t, capp.Labels, updated.Labels)
	assert.Equal(t, capp.Annotations, updated.Annotations)
	assert.Equal(t, capp.Finalizers, updated.Finalizers)
}

func TestUpdate_OmittedStrategyIsPreserved(t *testing.T) {
	capp := makeCapp("app1", "ns1")
	capp.Spec.RouteSpec.RolloutStrategy = &cappv1alpha1.RolloutStrategy{
		Stages: []cappv1alpha1.RolloutStage{{Percent: 50}},
	}
	k8sClient := testutil.FakeClient(t, capp)
	e := testutil.NewEngineHelper(t, k8sClient, mustHandler(t, nil, makeSizes()))

	w := e.PutJSON("/namespaces/ns1/capps/app1", CappRequest{Name: "app1", Image: "nginx:2"})
	require.Equal(t, http.StatusOK, w.Code)

	updated, err := getCapp(t, k8sClient)
	require.NoError(t, err)
	assert.Equal(t, capp.Spec.RouteSpec.RolloutStrategy, updated.Spec.RouteSpec.RolloutStrategy)
}

func TestCreate_RolloutStage_PercentValidation(t *testing.T) {
	tests := []struct {
		name   string
		stages string
		want   int
	}{
		{"zero percent is blue-green", `[{"percent":0}]`, http.StatusCreated},
		{"missing percent", `[{"duration":"5m"},{"percent":100}]`, http.StatusBadRequest},
		{"above 100", `[{"percent":101}]`, http.StatusBadRequest},
		{"negative", `[{"percent":-1}]`, http.StatusBadRequest},
		{"no stages", `[]`, http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := `{"name":"app1","image":"nginx","routeSpec":{"rolloutStrategy":{"stages":` + tt.stages + `}}}`
			w := engine(t).Post("/namespaces/ns1/capps", bytes.NewBufferString(body))
			assert.Equal(t, tt.want, w.Code, w.Body.String())
		})
	}
}

// -- Delete tests --

func TestDelete_Success(t *testing.T) {
	w := engine(t, makeCapp("app1", "ns1")).Delete("/namespaces/ns1/capps/app1")
	assert.Equal(t, http.StatusNoContent, w.Code)
}

func TestDelete_NotFound(t *testing.T) {
	w := engine(t).Delete("/namespaces/ns1/capps/missing")
	assert.Equal(t, http.StatusNotFound, w.Code)
}

// -- respondList tests --

func TestRespondList_CorrectTotalAndMapping(t *testing.T) {
	w := engine(t, makeCapp("a", "ns1"), makeCapp("b", "ns1")).
		Get("/namespaces/ns1/capps")

	var resp CappListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, 2, resp.Total)
	assert.Len(t, resp.Items, 2)
}

// -- Migrate tests --

// migrateEngine creates an engine for migrate tests. It injects the source K8s
// client, credential, and cluster metadata into the Gin context.
func migrateEngine(t *testing.T, sourceClient client.Client, clusterMgr *testutil.MockClusterManager) *testutil.EngineHelper {
	t.Helper()
	meta := cluster.ClusterMeta{Name: "source-cluster"}
	handler := mustHandler(t, clusterMgr, makeSizes())

	_, engine := gin.CreateTestContext(httptest.NewRecorder())
	engine.Use(func(c *gin.Context) {
		c.Set(string(middleware.K8sClientKey), sourceClient)
		c.Set(string(middleware.AdminK8sClientKey), sourceClient)
		c.Set(string(middleware.ClusterMetaKey), meta)
		c.Set(string(middleware.CredentialKey), auth.ClusterCredential{BearerToken: "test-token"})
		c.Next()
	})
	handler.RegisterRoutes(engine.Group(""))
	return testutil.NewEngineHelperFrom(t, engine)
}

func TestMigrate(t *testing.T) {
	targetCC := &cluster.ClusterClient{}
	targetCC.SetHealthy(true)

	t.Run("success without delete", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		require.Equal(t, http.StatusOK, w.Code)
		var resp MigrateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, "my-app", resp.Name)
		assert.Equal(t, "source-cluster", resp.SourceCluster)
		assert.Equal(t, "ns1", resp.SourceNamespace)
		assert.Equal(t, "target-cluster", resp.TargetCluster)
		assert.Equal(t, "target-ns", resp.TargetNamespace)
		assert.False(t, resp.SourceDeleted)

		// Source still exists
		var src cappv1alpha1.Capp
		require.NoError(t, sourceClient.Get(context.Background(), client.ObjectKey{Namespace: "ns1", Name: "my-app"}, &src))
	})

	t.Run("success with deleteSource", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns", DeleteSource: true,
		})

		require.Equal(t, http.StatusOK, w.Code)
		var resp MigrateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.True(t, resp.SourceDeleted)
	})

	t.Run("success with dependent resources", func(t *testing.T) {
		sourceCapp := boundCapp("my-app", []string{"s1"}, []string{"cm1"})
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Name: "s1", Namespace: "ns1",
			Labels: map[string]string{"dana.io/capp-managed": "true"},
		}}
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Name: "cm1", Namespace: "ns1",
			Labels: map[string]string{"dana.io/capp-managed": "true"},
		}}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp, secret, cm)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		require.Equal(t, http.StatusOK, w.Code)
		var resp MigrateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Equal(t, []string{"s1"}, resp.CopiedSecrets)
		assert.Equal(t, []string{"cm1"}, resp.CopiedConfigMaps)
	})

	t.Run("Capps sharing a Secret migrate one after another", func(t *testing.T) {
		appA := boundCapp("app-a", []string{"shared", "only-a"}, []string{"cm"})
		appB := boundCapp("app-b", []string{"shared"}, []string{"cm"})
		unbound := managedSecret("unbound", "ns1", "v")
		sourceClient := testutil.FakeClient(t, appA, appB,
			managedSecret("shared", "ns1", "v"), managedSecret("only-a", "ns1", "v"),
			managedConfigMap("cm", "ns1", "v"), unbound)
		targetClient := testutil.FakeClient(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}})

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		migrate := func(name string) MigrateResponse {
			w := e.PostJSON("/namespaces/ns1/capps/"+name+"/migrate", MigrateRequest{
				TargetCluster: "target-cluster", TargetNamespace: "target-ns",
			})
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			var resp MigrateResponse
			require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
			return resp
		}

		a := migrate("app-a")
		assert.ElementsMatch(t, []string{"shared", "only-a"}, a.CopiedSecrets)
		assert.Equal(t, []string{"cm"}, a.CopiedConfigMaps)
		assert.Empty(t, a.ReusedSecrets)

		b := migrate("app-b")
		assert.Empty(t, b.CopiedSecrets)
		assert.Empty(t, b.CopiedConfigMaps)
		assert.Equal(t, []string{"shared"}, b.ReusedSecrets)
		assert.Equal(t, []string{"cm"}, b.ReusedConfigMaps)

		err := targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "unbound"}, &corev1.Secret{})
		assert.True(t, k8serrors.IsNotFound(err), "a Secret no migrated Capp is bound to is not copied")
	})

	t.Run("shared Secret changed on the source since the first migration", func(t *testing.T) {
		appB := boundCapp("app-b", []string{"shared"}, nil)
		sourceClient := testutil.FakeClient(t, appB, managedSecret("shared", "ns1", "new"))
		targetClient := testutil.FakeClient(t,
			&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}},
			managedSecret("shared", "target-ns", "old"))

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		w := migrateEngine(t, sourceClient, mgr).PostJSON("/namespaces/ns1/capps/app-b/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})
		assert.Equal(t, http.StatusConflict, w.Code)
		assert.Contains(t, w.Body.String(), "different content")
		assert.NotContains(t, w.Body.String(), "old")

		err := targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "app-b"}, &cappv1alpha1.Capp{})
		assert.True(t, k8serrors.IsNotFound(err), "no Capp is created after a conflict")
	})

	t.Run("failed Capp create keeps reused objects", func(t *testing.T) {
		appB := boundCapp("app-b", []string{"shared", "own"}, nil)
		sourceClient := testutil.FakeClient(t, appB, managedSecret("shared", "ns1", "v"), managedSecret("own", "ns1", "v"))
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*cappv1alpha1.Capp); ok {
					return fmt.Errorf("webhook said no")
				}
				return c.Create(ctx, obj, opts...)
			},
		}, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}, managedSecret("shared", "target-ns", "v"))

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		w := migrateEngine(t, sourceClient, mgr).PostJSON("/namespaces/ns1/capps/app-b/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})
		require.NotEqual(t, http.StatusOK, w.Code)

		ctx := context.Background()
		require.NoError(t, targetClient.Get(ctx, client.ObjectKey{Namespace: "target-ns", Name: "shared"}, &corev1.Secret{}), "reused Secret kept")
		err := targetClient.Get(ctx, client.ObjectKey{Namespace: "target-ns", Name: "own"}, &corev1.Secret{})
		assert.True(t, k8serrors.IsNotFound(err), "created Secret rolled back")
	})

	t.Run("target cluster not found", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		sourceClient := testutil.FakeClient(t, sourceCapp)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) {
				return nil, cluster.ErrClusterNotFound
			},
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "missing", TargetNamespace: "ns",
		})

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("target cluster unhealthy", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		sourceClient := testutil.FakeClient(t, sourceCapp)
		unhealthyCC := &cluster.ClusterClient{}
		unhealthyCC.SetHealthy(false)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return unhealthyCC, nil },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "sick", TargetNamespace: "ns",
		})

		assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	})

	t.Run("target namespace denied", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		sourceClient := testutil.FakeClient(t, sourceCapp)

		mgr := &testutil.MockClusterManager{
			GetFn:                func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return false },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "forbidden-ns",
		})

		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("target namespace missing", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t) // no namespace

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "nonexistent",
		})

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("source capp not found", func(t *testing.T) {
		sourceClient := testutil.FakeClient(t) // no capp
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/missing/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		assert.Equal(t, http.StatusNotFound, w.Code)
	})

	t.Run("capp already exists on target", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		existingTarget := makeCapp("my-app", "target-ns")
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS, existingTarget)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("unmanaged secret of the same name on target", func(t *testing.T) {
		sourceCapp := boundCapp("my-app", []string{"s1"}, nil)
		sourceSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Name: "s1", Namespace: "ns1",
			Labels: map[string]string{"dana.io/capp-managed": "true"},
		}}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		targetSecret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp, sourceSecret)
		targetClient := testutil.FakeClient(t, targetNS, targetSecret)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	t.Run("bad request body", func(t *testing.T) {
		sourceClient := testutil.FakeClient(t)
		mgr := &testutil.MockClusterManager{}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.Post("/namespaces/ns1/capps/my-app/migrate", bytes.NewBufferString(`{}`))

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("same cluster and namespace", func(t *testing.T) {
		sourceClient := testutil.FakeClient(t)
		mgr := &testutil.MockClusterManager{}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "source-cluster", TargetNamespace: "ns1",
		})

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("copy with hostname uses target hostname and skips bypass", func(t *testing.T) {
		sourceCapp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
			Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{Hostname: "app.example.com"}},
		}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
			TargetHostname: "new.example.com",
		})

		require.Equal(t, http.StatusOK, w.Code)
		var created cappv1alpha1.Capp
		require.NoError(t, targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "my-app"}, &created))
		assert.Equal(t, "new.example.com", created.Spec.RouteSpec.Hostname)
		assert.NotContains(t, created.Annotations, migrationBypassAnnotation)
	})

	t.Run("bypass annotation not set without hostname", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		require.Equal(t, http.StatusOK, w.Code)
		var created cappv1alpha1.Capp
		require.NoError(t, targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "my-app"}, &created))
		assert.NotContains(t, created.Annotations, migrationBypassAnnotation)
	})

	t.Run("bypass annotation removed after source delete", func(t *testing.T) {
		sourceCapp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
			Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{Hostname: "app.example.com"}},
		}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns", DeleteSource: true,
		})

		require.Equal(t, http.StatusOK, w.Code)
		var resp MigrateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.True(t, resp.SourceDeleted)

		var created cappv1alpha1.Capp
		require.NoError(t, targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "my-app"}, &created))
		assert.NotContains(t, created.Annotations, migrationBypassAnnotation)
	})

	t.Run("no managed resources in namespace", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		require.Equal(t, http.StatusOK, w.Code)
		var resp MigrateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.Empty(t, resp.CopiedSecrets)
		assert.Empty(t, resp.CopiedConfigMaps)
	})

	t.Run("cleans up copied resources when capp create fails", func(t *testing.T) {
		sourceCapp := boundCapp("my-app", []string{"s1"}, []string{"cm1"})
		secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{
			Name: "s1", Namespace: "ns1",
			Labels: map[string]string{"dana.io/capp-managed": "true"},
		}}
		cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Name: "cm1", Namespace: "ns1",
			Labels: map[string]string{"dana.io/capp-managed": "true"},
		}}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp, secret, cm)
		targetClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
			Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*cappv1alpha1.Capp); ok {
					return errors.New("webhook denied capp")
				}
				return c.Create(ctx, obj, opts...)
			},
		}, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		assert.NotEqual(t, http.StatusOK, w.Code)

		getSecret := targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "s1"}, &corev1.Secret{})
		require.Error(t, getSecret, "secret should have been cleaned up")

		getCM := targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "cm1"}, &corev1.ConfigMap{})
		require.Error(t, getCM, "configmap should have been cleaned up")
	})

	t.Run("unmanaged configmap of the same name on target", func(t *testing.T) {
		sourceCapp := boundCapp("my-app", nil, []string{"cm1"})
		sourceCM := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
			Name: "cm1", Namespace: "ns1",
			Labels: map[string]string{"dana.io/capp-managed": "true"},
		}}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		targetCM := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm1", Namespace: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp, sourceCM)
		targetClient := testutil.FakeClient(t, targetNS, targetCM)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		assert.Equal(t, http.StatusConflict, w.Code)
	})

	failDeleteClient := func(t *testing.T, objs ...client.Object) client.Client {
		t.Helper()
		return fake.NewClientBuilder().
			WithScheme(testutil.TestScheme(t)).
			WithObjects(objs...).
			WithInterceptorFuncs(interceptor.Funcs{
				Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
					return errors.New("simulated delete failure")
				},
			}).Build()
	}

	t.Run("source delete fails after create", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := failDeleteClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns", DeleteSource: true,
		})

		require.Equal(t, http.StatusOK, w.Code)
		var resp MigrateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.False(t, resp.SourceDeleted)

		var created cappv1alpha1.Capp
		require.NoError(t, targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "my-app"}, &created))
	})

	t.Run("bypass annotation kept on source delete failure", func(t *testing.T) {
		sourceCapp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
			Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{Hostname: "app.example.com"}},
		}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := failDeleteClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns", DeleteSource: true,
		})

		require.Equal(t, http.StatusOK, w.Code)
		var resp MigrateResponse
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
		assert.False(t, resp.SourceDeleted)

		var created cappv1alpha1.Capp
		require.NoError(t, targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "my-app"}, &created))
		assert.Equal(t, "true", created.Annotations[migrationBypassAnnotation])
	})

	t.Run("copy with hostname without targetHostname rejected", func(t *testing.T) {
		sourceCapp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
			Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{Hostname: "app.example.com"}},
		}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
		})

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("copy with hostname same targetHostname rejected", func(t *testing.T) {
		sourceCapp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
			Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{Hostname: "app.example.com"}},
		}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
			TargetHostname: "app.example.com",
		})

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("copy without hostname rejects targetHostname", func(t *testing.T) {
		sourceCapp := makeCapp("my-app", "ns1")
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
			TargetHostname: "new.example.com",
		})

		assert.Equal(t, http.StatusBadRequest, w.Code)
	})

	t.Run("move with different targetHostname skips bypass", func(t *testing.T) {
		sourceCapp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
			Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{Hostname: "app.example.com"}},
		}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
			DeleteSource: true, TargetHostname: "new.example.com",
		})

		require.Equal(t, http.StatusOK, w.Code)
		var created cappv1alpha1.Capp
		require.NoError(t, targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "my-app"}, &created))
		assert.Equal(t, "new.example.com", created.Spec.RouteSpec.Hostname)
		assert.NotContains(t, created.Annotations, migrationBypassAnnotation)
	})

	t.Run("move with same targetHostname uses bypass", func(t *testing.T) {
		sourceCapp := &cappv1alpha1.Capp{
			ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
			Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{Hostname: "app.example.com"}},
		}
		targetNS := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
		sourceClient := testutil.FakeClient(t, sourceCapp)
		targetClient := testutil.FakeClient(t, targetNS)

		mgr := &testutil.MockClusterManager{
			GetFn: func(name string) (*cluster.ClusterClient, error) { return targetCC, nil },
			ClientForFn: func(_ *cluster.ClusterClient, _ auth.ClusterCredential) (client.Client, error) {
				return targetClient, nil
			},
			IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return true },
		}
		e := migrateEngine(t, sourceClient, mgr)
		w := e.PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
			TargetCluster: "target-cluster", TargetNamespace: "target-ns",
			DeleteSource: true, TargetHostname: "app.example.com",
		})

		require.Equal(t, http.StatusOK, w.Code)
		var created cappv1alpha1.Capp
		require.NoError(t, targetClient.Get(context.Background(), client.ObjectKey{Namespace: "target-ns", Name: "my-app"}, &created))
		assert.Equal(t, "app.example.com", created.Spec.RouteSpec.Hostname)
		assert.NotContains(t, created.Annotations, migrationBypassAnnotation)
	})
}

func TestCappMigrationLeavesImageBuildInSourceCluster(t *testing.T) {
	sourceCapp := makeCapp("my-app", "ns1")
	sourceBuild := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": consts.ImageBuildAPIGroup + "/" + consts.ImageBuildAPIVersion, "kind": consts.ImageBuildResourceKind,
		"metadata": map[string]any{"name": "build", "namespace": "ns1"},
		"spec":     map[string]any{"output": map[string]any{"image": "registry.example.test/team/app"}},
	}}
	scheme := testutil.TestScheme(t)
	groupVersion := schema.GroupVersion{Group: consts.ImageBuildAPIGroup, Version: consts.ImageBuildAPIVersion}
	scheme.AddKnownTypeWithName(groupVersion.WithKind(consts.ImageBuildResourceKind), &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(groupVersion.WithKind(consts.ImageBuildResourceKind+"List"), &unstructured.UnstructuredList{})
	sourceClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(sourceCapp, sourceBuild).Build()
	targetNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target-ns"}}
	targetClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(targetNamespace).Build()
	targetCC := &cluster.ClusterClient{}
	targetCC.SetHealthy(true)
	manager := &testutil.MockClusterManager{
		GetFn:                func(string) (*cluster.ClusterClient, error) { return targetCC, nil },
		ClientForFn:          func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) { return targetClient, nil },
		IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
	}
	w := migrateEngine(t, sourceClient, manager).PostJSON("/namespaces/ns1/capps/my-app/migrate", MigrateRequest{
		TargetCluster: "target-cluster", TargetNamespace: "target-ns",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST Capp migration = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKeyFromObject(sourceBuild), sourceBuild); err != nil {
		t.Errorf("Get(source ImageBuild) error = %v, want ImageBuild retained", err)
	}
	targetBuild := &unstructured.Unstructured{}
	targetBuild.SetGroupVersionKind(groupVersion.WithKind(consts.ImageBuildResourceKind))
	err := targetClient.Get(t.Context(), client.ObjectKey{Namespace: "target-ns", Name: "build"}, targetBuild)
	if !k8serrors.IsNotFound(err) {
		t.Errorf("Get(target ImageBuild) error = %v, want not found", err)
	}
}
