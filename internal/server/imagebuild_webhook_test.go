package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestWebhookCluster(t *testing.T) {
	healthy := &cluster.ClusterClient{}
	healthy.SetHealthy(true)
	unhealthy := &cluster.ClusterClient{}
	for _, tc := range []struct {
		name    string
		mgr     *testutil.MockClusterManager
		targets map[string]policy.Target
	}{
		{name: "unknown cluster", mgr: &testutil.MockClusterManager{}},
		{name: "unhealthy cluster", mgr: &testutil.MockClusterManager{GetFn: func(string) (*cluster.ClusterClient, error) { return unhealthy, nil }}},
		{name: "denied namespace", mgr: &testutil.MockClusterManager{GetFn: func(string) (*cluster.ClusterClient, error) { return healthy, nil }, IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return false }}},
		{name: "client failure", mgr: &testutil.MockClusterManager{GetFn: func(string) (*cluster.ClusterClient, error) { return healthy, nil }, ClientForFn: func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) {
			return nil, errors.New("unavailable")
		}}},
		{name: "missing policy target", mgr: &testutil.MockClusterManager{GetFn: func(string) (*cluster.ClusterClient, error) { return healthy, nil }}, targets: map[string]policy.Target{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.POST("/:cluster/:namespace", webhookCluster(tc.mgr, tc.targets), func(c *gin.Context) { c.Status(http.StatusNoContent) })
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/one/team-a", nil))
			if response.Code != http.StatusUnauthorized || response.Body.Len() != 0 {
				t.Errorf("webhookCluster(%s) = %d %q, want 401 with empty body", tc.name, response.Code, response.Body.String())
			}
		})
	}
}

func TestBackendPolicyImagebuildWebhook(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	t.Cleanup(upstream.Close)
	cfg, mgr := authorizationConfig(t, upstream.URL)
	cfg.Resources.Imagebuilds.Enabled = true
	mgr.IsNamespaceAllowedFn = func(_ *cluster.ClusterClient, namespace string) bool { return namespace == "team-a" }
	gv := schema.GroupVersion{Group: consts.ImageBuildAPIGroup, Version: consts.ImageBuildAPIVersion}
	gvk := gv.WithKind(consts.ImageBuildResourceKind)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	scheme.AddKnownTypeWithName(gvk, &unstructured.Unstructured{})
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{gv, corev1.SchemeGroupVersion})
	mapper.Add(gvk, meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Secret"), meta.RESTScopeNamespace)
	object := &unstructured.Unstructured{}
	object.SetGroupVersionKind(gvk)
	object.SetNamespace("team-a")
	object.SetName("build")
	object.Object["spec"] = map[string]any{"onPush": map[string]any{"webhookSecretRef": map[string]any{"name": "hook", "key": "token"}}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "hook"}, Data: map[string][]byte{"token": []byte("secret")}}
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(object, secret).Build()
	srv, err := newServer(cfg, "dev", &testutil.MockAuthManager{}, mgr, policyRegistry(t, true), zap.NewNop(), serverOptions{}, func() (*rest.Config, error) {
		return &rest.Config{Host: upstream.URL}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stopPolicyServer(t, srv) })
	target := srv.authorization.targets["one"]
	target.ExecutionClient = k8sClient
	srv.authorization.targets["one"] = target
	request := func(namespace, token string) int {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/one/namespaces/"+namespace+"/imagebuilds/build/git-webhook", strings.NewReader(`{"tag":"release-1"}`))
		r.Header.Set("X-Gitlab-Token", token)
		w := httptest.NewRecorder()
		srv.httpServer.Handler.ServeHTTP(w, r)
		return w.Code
	}
	if got := request("team-a", "wrong"); got != http.StatusUnauthorized {
		t.Fatalf("invalid token status = %d, want %d", got, http.StatusUnauthorized)
	}
	if got := request("team-b", "secret"); got != http.StatusUnauthorized {
		t.Fatalf("disallowed namespace status = %d, want %d", got, http.StatusUnauthorized)
	}
	if got := request("team-a", "secret"); got != http.StatusAccepted {
		t.Fatalf("webhook status = %d, want %d", got, http.StatusAccepted)
	}
	if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(object), object); err != nil {
		t.Fatal(err)
	}
	if got := object.GetAnnotations()[consts.ImageBuildRebuildRequestAnnotation]; got != "release-1" {
		t.Errorf("rebuild tag = %q, want release-1", got)
	}
}
