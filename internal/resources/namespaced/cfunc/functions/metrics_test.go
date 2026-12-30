package functions

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/testutil"
	fissionv1 "github.com/fission/fission/pkg/apis/core/v1"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const metricsBase = "/clusters/prod/namespaces/team-a/cfunc/functions/shop/metrics"

func metricsConfig(queryURL string) config.ObservabilityConfig {
	return config.ObservabilityConfig{
		Enabled:  true,
		QueryURL: queryURL,
		Metrics: []config.MetricsQuery{{
			Name: "latency", Type: "gauge", Query: `kn{$selector}`,
			NamespaceLabel: "namespace", ObjectLabel: "service",
		}},
		FunctionMetrics: []config.MetricsQuery{{
			Name: "calls", Type: "counter", Unit: "requests/s",
			Query:        `sum(rate(fission_function_calls_total{$selector}[5m]))`,
			ClusterLabel: "cluster", NamespaceLabel: "function_namespace", ObjectLabel: "function_name",
		}},
	}
}

// metricsEngine mounts the handler under /clusters/:cluster like the real
// router, so the cluster name reaches the query.
func metricsEngine(t *testing.T, obs config.ObservabilityConfig, k8sClient client.Client) *gin.Engine {
	t.Helper()
	h, err := New(config.CfuncConfig{
		Functions: config.CfuncFunctionsConfig{Git: config.CfuncGitConfig{BaseURL: "https://git.example"}},
	}, nil, obs)
	require.NoError(t, err)
	_, e := gin.CreateTestContext(httptest.NewRecorder())
	e.Use(func(c *gin.Context) { c.Set(string(middleware.K8sClientKey), k8sClient) })
	h.RegisterRoutes(e.Group("/clusters/:cluster"))
	return e
}

func shopFunction() *fissionv1.Function {
	return &fissionv1.Function{ObjectMeta: metav1.ObjectMeta{Name: "shop", Namespace: "team-a"}}
}

func TestMetrics_ScopedToFunction(t *testing.T) {
	fp := testutil.NewFakePrometheus(t, testutil.RespondJSON(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	e := metricsEngine(t, metricsConfig(fp.URL), testutil.FakeClient(t, shopFunction()))

	w := testutil.ServeHTTP(e, http.MethodGet, metricsBase, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"items":[{"name":"calls","type":"counter","unit":"requests/s","legends":["calls"]}]}`, w.Body.String())

	w = testutil.ServeHTTP(e, http.MethodGet, metricsBase+"/calls", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, form := fp.Last(t)
	assert.Equal(t,
		`sum(rate(fission_function_calls_total{function_namespace="team-a",function_name="shop",cluster="prod"}[5m]))`,
		form.Get("query"))

	w = testutil.ServeHTTP(e, http.MethodGet, metricsBase+"/latency", nil)
	assert.Equal(t, http.StatusNotFound, w.Code, "a Capp metric is not a function metric")
	assert.Equal(t, 1, fp.Calls())
}

func TestMetrics_NotConfigured(t *testing.T) {
	cappsOnly := metricsConfig("http://prometheus")
	cappsOnly.FunctionMetrics = nil
	disabled := metricsConfig("http://prometheus")
	disabled.Enabled = false

	for name, obs := range map[string]config.ObservabilityConfig{"no function metrics": cappsOnly, "disabled": disabled} {
		t.Run(name, func(t *testing.T) {
			e := metricsEngine(t, obs, testutil.FakeClient(t, shopFunction()))
			for _, path := range []string{metricsBase, metricsBase + "/calls"} {
				w := testutil.ServeHTTP(e, http.MethodGet, path, nil)
				assert.Equal(t, http.StatusNotImplemented, w.Code, path)
			}
		})
	}
}

func TestMetrics_FunctionNotReadable(t *testing.T) {
	forbidden := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return k8serrors.NewForbidden(schema.GroupResource{Group: "fission.io", Resource: "functions"}, "shop", errors.New("denied"))
		},
	})
	for name, tt := range map[string]struct {
		client client.Client
		status int
	}{
		"missing":   {testutil.FakeClient(t), http.StatusNotFound},
		"forbidden": {forbidden, http.StatusForbidden},
	} {
		t.Run(name, func(t *testing.T) {
			fp := testutil.NewFakePrometheus(t, testutil.RespondJSON(`{}`))
			e := metricsEngine(t, metricsConfig(fp.URL), tt.client)
			for _, path := range []string{metricsBase, metricsBase + "/calls"} {
				w := testutil.ServeHTTP(e, http.MethodGet, path, nil)
				assert.Equal(t, tt.status, w.Code, path)
			}
			assert.Zero(t, fp.Calls(), "prometheus must not be queried for a function the caller cannot read")
		})
	}
}
