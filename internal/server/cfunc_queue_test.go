package server

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	cappapi "github.com/dana-team/capp-backend/api"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	requestpolicy "github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources"
	"github.com/dana-team/capp-backend/internal/resources/namespaced/cfunc/functions"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/yaml"
)

const (
	kafkaKinds = `{"items":["kafka"],"total":1}`
	noKinds    = `{"items":[],"total":0}`
)

// queueKindsConfig has functions on, Kafka enabled on cluster c1 and nothing
// enabled on c2.
const queueKindsConfig = `
auth: {mode: passthrough}
clusters:
  - name: c1
    credential: {inline: {apiServer: "https://c1.example"}}
    cfuncQueueKinds: [kafka]
  - name: c2
    credential: {inline: {apiServer: "https://c2.example"}}
resources:
  cfunc:
    enabled: true
    defaultSize: small
    sizes:
      small:
        requests: {cpu: 100m, memory: 128Mi}
        limits: {cpu: 200m, memory: 256Mi}
    flavors:
      python: {image: "python-env:1.35.0"}
    functions:
      enabled: true
      git: {baseURL: "https://git.example"}
      queue:
        maxReplicas: 4
        maxRetries: 5
        connectorResources:
          requests: {cpu: 60m, memory: 70Mi}
          limits: {cpu: 300m, memory: 140Mi}
`

func loadQueueConfig(t *testing.T, content []byte) *config.Config {
	t.Helper()
	t.Setenv("CAPP_RESOURCES_CFUNC_FUNCTIONS_GIT_TOKEN", "test-token")
	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, content, 0o600))
	cfg, err := config.Load(path)
	require.NoError(t, err)
	require.NoError(t, config.Validate(cfg))
	return cfg
}

// queueServer is a server in Kubernetes authorization mode for cfg, with two
// healthy clusters, c1 and c2.
func queueServer(t *testing.T, cfg *config.Config, am auth.AuthManager) http.Handler {
	t.Helper()
	handler, err := functions.New(cfg.Resources.Cfunc, cfg.Clusters)
	require.NoError(t, err)
	registry := resources.NewRegistry(map[string]bool{"cfuncfunctions": true})
	registry.Register(handler)
	clusters := &testutil.MockClusterManager{GetFn: func(name string) (*cluster.ClusterClient, error) {
		if name != "c1" && name != "c2" {
			return nil, cluster.ErrClusterNotFound
		}
		cc := &cluster.ClusterClient{Meta: cluster.ClusterMeta{Name: name}}
		cc.SetHealthy(true)
		return cc, nil
	}}
	srv, err := New(cfg, "dev", am, clusters, registry, zap.NewNop())
	require.NoError(t, err)
	return srv.httpServer.Handler
}

func queueKindsPath(cluster string) string {
	return "/api/v1/clusters/" + cluster + "/cfunc/queuekinds"
}

func TestQueueKinds(t *testing.T) {
	cfg := loadQueueConfig(t, []byte(queueKindsConfig))
	unauthenticated := &testutil.MockAuthManager{
		AuthenticateFn: func(context.Context, string, *http.Request) (auth.ClusterCredential, error) {
			return auth.ClusterCredential{}, auth.ErrUnauthenticated
		},
	}

	for _, tc := range []struct {
		name, cluster string
		auth          auth.AuthManager
		status        int
		// body is the expected JSON; empty means it is not checked.
		body string
	}{
		{name: "cluster with kafka", cluster: "c1", auth: &testutil.MockAuthManager{}, status: http.StatusOK, body: kafkaKinds},
		{
			name: "cluster with no kind has an empty list, not null", cluster: "c2",
			auth: &testutil.MockAuthManager{}, status: http.StatusOK, body: noKinds,
		},
		{name: "caller who is not logged in", cluster: "c1", auth: unauthenticated, status: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := policyRequest(queueServer(t, cfg, tc.auth), http.MethodGet, queueKindsPath(tc.cluster), "")
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.body != "" {
				assert.JSONEq(t, tc.body, w.Body.String())
			}
		})
	}
}

// In backend-policy mode the route follows GET /clusters/:cluster: whoever has
// a role in some namespace of the cluster may read it, and for anyone else the
// cluster does not exist.
func TestQueueKinds_BackendPolicy(t *testing.T) {
	cfg := loadQueueConfig(t, []byte(queueKindsConfig))
	store, _, _ := policyStore(t, nil)

	for _, tc := range []struct {
		name, user string
		status     int
	}{
		{name: "viewer", user: "alice", status: http.StatusOK},
		{name: "editor", user: "editor", status: http.StatusOK},
		{name: "no role on the cluster", user: "outsider", status: http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler, err := functions.New(cfg.Resources.Cfunc, cfg.Clusters)
			require.NoError(t, err)
			// The answer comes from the configuration, so the backend's own
			// credential must not be used.
			target := requestpolicy.Target{Store: store, ExecutionClient: &clientThatMustNotRun{t: t}}
			router := policyRouter(t, policyIdentity(tc.user), policyManager(t, nil), target, zap.NewNop())
			handler.RegisterRoutes(router.Group("/api/v1/clusters/:cluster"))

			w := policyRequest(router, http.MethodGet, queueKindsPath("c1"), "")
			require.Equal(t, tc.status, w.Code, w.Body.String())
			if tc.status == http.StatusOK {
				assert.JSONEq(t, kafkaKinds, w.Body.String())
				return
			}
			requirePolicyError(t, w, "CLUSTER_NOT_FOUND", "")
		})
	}
}

// The chart copies settings key by key, so one it does not know is dropped
// without an error.
func TestQueueConfig_ThroughHelm(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("Helm is required for chart-to-server configuration coverage")
	}
	var values map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(queueKindsConfig), &values))
	rendered := renderProviderConfig(t, helm, values, map[string]any{"cfuncGitToken": "test-token", "jwtSecretKey": "test-secret"})

	t.Run("queue kinds of each cluster", func(t *testing.T) {
		handler := queueServer(t, loadQueueConfig(t, rendered), &testutil.MockAuthManager{})
		for name, want := range map[string]string{"c1": kafkaKinds, "c2": noKinds} {
			w := policyRequest(handler, http.MethodGet, queueKindsPath(name), "")
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
			assert.JSONEq(t, want, w.Body.String(), name)
		}
	})
	t.Run("queue limits", func(t *testing.T) {
		var got map[string]any
		require.NoError(t, yaml.Unmarshal(rendered, &got))
		path := []string{"resources", "cfunc", "functions", "queue"}
		want, found, err := unstructured.NestedMap(values, path...)
		require.NoError(t, err)
		require.True(t, found)
		queue, found, err := unstructured.NestedMap(got, path...)
		require.NoError(t, err)
		require.True(t, found, "the rendered configuration has no %v", path)
		assert.Equal(t, want, queue)
	})
}

func TestOpenAPI_QueueTrigger(t *testing.T) {
	var spec map[string]any
	require.NoError(t, yaml.Unmarshal(cappapi.Spec, &spec))

	t.Run("queuekinds route", func(t *testing.T) {
		_, found, err := unstructured.NestedMap(spec, "paths", "/api/v1/clusters/{cluster}/cfunc/queuekinds", "get")
		require.NoError(t, err)
		assert.True(t, found)
	})

	trigger := schemaProperties(t, spec, map[string]any{"$ref": "#/components/schemas/CfuncFunctionTrigger"})
	t.Run("trigger type", func(t *testing.T) {
		enum, found, err := unstructured.NestedStringSlice(trigger, "type", "enum")
		require.NoError(t, err)
		require.True(t, found)
		assert.Contains(t, enum, "queue")
	})
	t.Run("queue fields", func(t *testing.T) {
		require.Contains(t, trigger, "queue")
		queue := schemaProperties(t, spec, trigger["queue"])
		for _, name := range []string{
			"kind", "topic", "errorTopic", "responseTopic", "contentType", "maxRetries", "secret", "minReplicas",
			"maxReplicas", "pollingIntervalSeconds", "cooldownPeriodSeconds", "resources", "kafka",
		} {
			assert.Contains(t, queue, name)
		}
		require.Contains(t, queue, "kafka")
		kafka := schemaProperties(t, spec, queue["kafka"])
		for _, name := range []string{"bootstrapServers", "consumerGroup", "offsetResetPolicy", "lagThreshold"} {
			assert.Contains(t, kafka, name)
		}
	})
}

// schemaProperties returns the properties of an OpenAPI schema, which may be
// written inline or as a $ref to a component.
func schemaProperties(t *testing.T, spec map[string]any, value any) map[string]any {
	t.Helper()
	schema, ok := value.(map[string]any)
	require.True(t, ok, "not a schema: %v", value)
	if ref, ok := schema["$ref"].(string); ok {
		name := filepath.Base(ref)
		component, found, err := unstructured.NestedMap(spec, "components", "schemas", name)
		require.NoError(t, err)
		require.True(t, found, "no schema %s", name)
		schema = component
	}
	properties, ok := schema["properties"].(map[string]any)
	require.True(t, ok, "schema has no properties")
	return properties
}
