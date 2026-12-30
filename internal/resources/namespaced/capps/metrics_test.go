package capps

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	metricsBase    = "/clusters/prod/namespaces/team-a/capps/web/metrics"
	vectorResponse = `{"status":"success","data":{"resultType":"vector","result":[]}}`
)

func observabilityConfig(queryURL string) config.ObservabilityConfig {
	return config.ObservabilityConfig{
		Enabled:  true,
		QueryURL: queryURL,
		Metrics: []config.MetricsQuery{{
			Name:           "cpu",
			Type:           "gauge",
			Query:          `sum(rate(cpu_seconds_total{$selector}[5m]))`,
			ClusterLabel:   "cluster",
			NamespaceLabel: "namespace",
			ObjectLabel:    "capp",
		}},
	}
}

// metricsEngine mounts the handler under /clusters/:cluster like the real
// router, so the cluster name reaches the query.
func metricsEngine(t *testing.T, obs config.ObservabilityConfig, k8sClient client.Client) *gin.Engine {
	t.Helper()
	_, e := gin.CreateTestContext(httptest.NewRecorder())
	e.Use(func(c *gin.Context) {
		c.Set(string(middleware.K8sClientKey), k8sClient)
		c.Next()
	})
	h, err := New(nil, makeSizes(), obs)
	require.NoError(t, err)
	h.RegisterRoutes(e.Group("/clusters/:cluster"))
	return e
}

func TestMetrics_Disabled(t *testing.T) {
	e := metricsEngine(t, config.ObservabilityConfig{}, testutil.FakeClient(t, makeCapp("web", "team-a")))

	for _, path := range []string{metricsBase, metricsBase + "/cpu"} {
		w := testutil.ServeHTTP(e, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusNotImplemented, w.Code, path)
	}
}

func TestMetrics_ScopedToCapp(t *testing.T) {
	fp := testutil.NewFakePrometheus(t, testutil.RespondJSON(vectorResponse))
	e := metricsEngine(t, observabilityConfig(fp.URL), testutil.FakeClient(t, makeCapp("web", "team-a")))

	w := testutil.ServeHTTP(e, http.MethodGet, metricsBase, nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"items":[{"name":"cpu","type":"gauge","legends":["cpu"]}]}`, w.Body.String())

	w = testutil.ServeHTTP(e, http.MethodGet, metricsBase+"/cpu", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, form := fp.Last(t)
	assert.Equal(t, `sum(rate(cpu_seconds_total{namespace="team-a",capp="web",cluster="prod"}[5m]))`, form.Get("query"))
}

func TestMetrics_CappNotFound(t *testing.T) {
	fp := testutil.NewFakePrometheus(t, testutil.RespondJSON(vectorResponse))
	e := metricsEngine(t, observabilityConfig(fp.URL), testutil.FakeClient(t))

	for _, path := range []string{metricsBase, metricsBase + "/cpu"} {
		w := testutil.ServeHTTP(e, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusNotFound, w.Code, path)
	}
	assert.Zero(t, fp.Calls())
}

func TestMetrics_CappForbidden(t *testing.T) {
	fp := testutil.NewFakePrometheus(t, testutil.RespondJSON(vectorResponse))
	k8sClient := testutil.FakeClientWithInterceptors(t, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return k8serrors.NewForbidden(schema.GroupResource{Group: "rcs.dana.io", Resource: "capps"}, "web", errors.New("denied"))
		},
	})
	e := metricsEngine(t, observabilityConfig(fp.URL), k8sClient)

	for _, path := range []string{metricsBase, metricsBase + "/cpu"} {
		w := testutil.ServeHTTP(e, http.MethodGet, path, nil)
		assert.Equal(t, http.StatusForbidden, w.Code, path)
	}
	assert.Zero(t, fp.Calls(), "prometheus must not be queried for a Capp the caller cannot read")
}
