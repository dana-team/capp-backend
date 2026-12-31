package imagebuilds

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"

	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestConvertCoverage(t *testing.T) {
	req := request{Name: "build", Spec: imageBuildSpec{
		Source:     source{Type: "Git", Git: gitSource{URL: "https://example.test/repo.git", Revision: "main", CloneSecret: "clone"}, ContextDir: "app"},
		BuildFile:  buildFile{Mode: "Present"},
		Output:     output{Image: "registry.example.test/team/app", PushSecret: "push"},
		GitWebhook: &api.GitWebhook{SecretName: "git-hook", SecretKey: "secret"},
	}}
	requireImageBuildFieldsSet(t, reflect.ValueOf(req))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", nil)
	c.Params = gin.Params{{Key: "namespace", Value: "team"}}
	k8sClient := fake.NewClientBuilder().Build()
	object, err := New().toObject(c, k8sClient, req, nil)
	require.NoError(t, err)
	require.Equal(t, "build", object.GetName())
	require.Equal(t, "team", object.GetNamespace())
	require.Equal(t, map[string]any{
		"source":    map[string]any{"type": "Git", "git": map[string]any{"url": req.Spec.Source.Git.URL, "revision": "main", "cloneSecret": map[string]any{"name": "clone"}}, "contextDir": "app"},
		"buildFile": map[string]any{"mode": "Present"},
		"output":    map[string]any{"image": req.Spec.Output.Image, "pushSecret": map[string]any{"name": "push"}},
	}, object.Object["spec"])
	resp := toResponse(object)
	require.Equal(t, "team", resp.Namespace)
	raw, err := json.Marshal(resp)
	require.NoError(t, err)
	var roundTrip request
	require.NoError(t, json.Unmarshal(raw, &roundTrip))
	require.Equal(t, req, roundTrip)
}

// Require populated nested fields so additions must be covered by the round trip.
func requireImageBuildFieldsSet(t *testing.T, value reflect.Value) {
	t.Helper()
	if value.Kind() == reflect.Pointer {
		require.False(t, value.IsNil())
		value = value.Elem()
	}
	if value.Kind() != reflect.Struct {
		return
	}
	for i := range value.NumField() {
		field := value.Type().Field(i)
		if !field.IsExported() {
			continue
		}
		v := value.Field(i)
		require.Falsef(t, v.IsZero(), "%s.%s must be populated", value.Type().Name(), field.Name)
		requireImageBuildFieldsSet(t, v)
	}
}
