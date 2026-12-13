package imagebuilds

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/resources/tracking/trackingtest"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestValidate(t *testing.T) {
	valid := imageBuildSpec{
		Source:    source{Type: "Git", Git: gitSource{URL: "https://example.test/repo.git"}},
		BuildFile: buildFile{Mode: "Present"},
		Output:    output{Image: "registry.example.test/team/app:latest"},
	}
	for _, tc := range []struct {
		name string
		edit func(*imageBuildSpec)
	}{
		{name: "unsupported source", edit: func(s *imageBuildSpec) { s.Source.Type = "Archive" }},
		{name: "missing source URL", edit: func(s *imageBuildSpec) { s.Source.Git.URL = "" }},
		{name: "unsupported build file mode", edit: func(s *imageBuildSpec) { s.BuildFile.Mode = "Auto" }},
		{name: "invalid output reference", edit: func(s *imageBuildSpec) { s.Output.Image = "not an image" }},
		{name: "on push without rebuild", edit: func(s *imageBuildSpec) { s.OnPush = &onPush{} }},
		{name: "on push requires secret name and key", edit: func(s *imageBuildSpec) {
			s.Rebuild = &rebuild{Mode: "OnPush"}
			s.OnPush = &onPush{WebhookSecretName: "hook"}
		}},
		{name: "rejects default tag omission", edit: func(s *imageBuildSpec) { s.Output.Image = "registry.example.test/team/app" }},
		{name: "rejects digest output", edit: func(s *imageBuildSpec) {
			s.Output.Image = "registry.example.test/team/app@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := valid
			tc.edit(&input)
			_, err := validate(input)
			assert.Error(t, err)
		})
	}
	_, err := validate(valid)
	require.NoError(t, err)
}

func TestToResponseExcludesUnrelatedStatus(t *testing.T) {
	object := newObject("team-a", "build")
	object.Object["spec"] = map[string]any{"output": map[string]any{"image": "registry.example.test/app:tag", "pushSecret": map[string]any{"name": "push", "data": "must-not-leak"}}}
	object.Object["status"] = map[string]any{
		"buildRef": "build-1", "lastBuildRunRef": "run-1", "buildRunCounter": int64(2),
		"latestImage": "registry.example.test/app:tag", "secretData": "must-not-leak",
		"conditions": []any{map[string]any{"type": "Ready", "message": "built", "secretData": "must-not-leak"}},
		"onPush":     map[string]any{"triggerCounter": int64(3), "secretData": "must-not-leak", "pending": []any{map[string]any{"commitSHA": "abc", "secretData": "must-not-leak"}}, "completedEventKeys": []any{"private-key"}},
	}
	got := toResponse(object)
	assert.Equal(t, "build-1", got.Status["buildRef"])
	assert.Equal(t, "run-1", got.Status["lastBuildRunRef"])
	assert.Equal(t, int64(2), got.Status["buildRunCounter"])
	assert.Equal(t, "registry.example.test/app:tag", got.Status["latestImage"])
	conditions, ok := got.Status["conditions"].([]any)
	require.True(t, ok)
	condition, ok := conditions[0].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, condition, "secretData")
	onPush, ok := got.Status["onPush"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, onPush, "secretData")
	pending, ok := onPush["pending"].([]any)
	require.True(t, ok)
	event, ok := pending[0].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, event, "secretData")
	assert.NotContains(t, onPush, "completedEventKeys")
	assert.NotContains(t, got.Status, "secretData")
	output, ok := got.Spec["output"].(map[string]any)
	require.True(t, ok)
	pushSecret, ok := output["pushSecret"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, pushSecret, "data")
}

func TestCreateRejectsDuplicateOutput(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("existing", "docker.io/library/ubuntu:latest"))
	req := `{"name":"new-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"docker.io/library/ubuntu:stable"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	assert.Equal(t, http.StatusConflict, w.Code)
	created := newObject("team-a", "new-build")
	assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created))
}

func TestCreateRejectsInvalidIntentBeforeWriting(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t)
	req := `{"name":"invalid-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Auto"},"output":{"image":"registry.example.test/team/app:tag"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	created := newObject("team-a", "invalid-build")
	assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created))
}

func TestCreateWritesIndependentImageBuild(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t)
	req := `{"name":"new-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app:tag"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	assert.Equal(t, http.StatusCreated, w.Code)
	created := newObject("team-a", "new-build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created))
	assert.Empty(t, created.GetAnnotations())
}

func TestListReportsImageBuildDrift(t *testing.T) {
	k8sClient := testutil.FakeClient(t)
	tracker, _ := trackingtest.New(t)
	engine := trackingtest.Engine(t, k8sClient, New().WithTracker(tracker))
	path := "/api/v1/clusters/c1/namespaces/team-a/imagebuilds"
	created := engine.PostJSON(path, request{
		Name: "build",
		Spec: imageBuildSpec{
			Source:    source{Type: "Git", Git: gitSource{URL: "https://example.test/repo.git"}},
			BuildFile: buildFile{Mode: "Present"},
			Output:    output{Image: "registry.example.test/team/app:tag"},
		},
	})
	require.Equal(t, http.StatusCreated, created.Code, created.Body.String())

	live := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(live), live))
	require.NoError(t, unstructured.SetNestedField(live.Object, "registry.example.test/team/app:changed", "spec", "output", "image"))
	require.NoError(t, k8sClient.Update(t.Context(), live))

	listed := engine.Get(path)
	require.Equal(t, http.StatusOK, listed.Code, listed.Body.String())
	var body struct {
		Items []response `json:"items"`
	}
	require.NoError(t, json.Unmarshal(listed.Body.Bytes(), &body))
	require.Len(t, body.Items, 1)
	require.NotNil(t, body.Items[0].Drift)
	assert.Equal(t, "changed", body.Items[0].Drift.State)

	reverted := engine.PostJSON(path+"/build/drift/revert", trackingtest.Action(body.Items[0].Drift))
	require.Equal(t, http.StatusOK, reverted.Code, reverted.Body.String())
	restored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(restored), restored))
	assert.Equal(t, "registry.example.test/team/app:tag", nestedOutputImage(t, restored))
}

func TestUpdateClearsOmittedIntentAndKeepsObservation(t *testing.T) {
	build := imageBuild("build", "registry.example.test/team/app:old")
	build.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:old", "buildRef": "build-run"}
	engine, k8sClient := imageBuildEngine(t, build)
	req := `{"spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Absent"},"output":{"image":"registry.example.test/team/app:new"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPut, "/namespaces/team-a/imagebuilds/build", strings.NewReader(req))
	assert.Equal(t, http.StatusOK, w.Code)
	updated := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(updated), updated))
	assert.Equal(t, "registry.example.test/team/app:new", nestedOutputImage(t, updated))
	spec, ok := updated.Object["spec"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, spec, "rebuild")
	status, ok := updated.Object["status"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "build-run", status["buildRef"])
}

func TestUpdateRejectsDuplicateOutput(t *testing.T) {
	build := imageBuild("build", "registry.example.test/team/app:old")
	engine, k8sClient := imageBuildEngine(t, build, imageBuild("existing", "registry.example.test/team/app:latest"))
	req := `{"spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app:new"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPut, "/namespaces/team-a/imagebuilds/build", strings.NewReader(req))
	assert.Equal(t, http.StatusConflict, w.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Equal(t, "registry.example.test/team/app:old", nestedOutputImage(t, stored))
}

func TestDeleteRemovesImageBuild(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("build", "registry.example.test/team/app:tag"))
	w := testutil.ServeHTTP(engine, http.MethodDelete, "/namespaces/team-a/imagebuilds/build", nil)
	assert.Equal(t, http.StatusNoContent, w.Code)
	deleted := newObject("team-a", "build")
	assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(deleted), deleted))
}

func TestRebuildWritesValidatedRequestAnnotation(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("build", "registry.example.test/team/app:default"))
	request := strings.NewReader(`{"tag":"v1.2.3"}`)
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", request)
	assert.Equal(t, http.StatusAccepted, w.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Equal(t, "v1.2.3", stored.GetAnnotations()[rebuildRequestAnnotation])
}

func TestRebuildRejectsInvalidTagWithoutWriting(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("build", "registry.example.test/team/app:default"))
	request := strings.NewReader(`{"tag":"not a tag"}`)
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", request)
	assert.Equal(t, http.StatusBadRequest, w.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Empty(t, stored.GetAnnotations()[rebuildRequestAnnotation])
}

func TestRebuildWithoutTagWritesEmptyDefaultRequest(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("build", "registry.example.test/team/app:default"))
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", nil)
	assert.Equal(t, http.StatusAccepted, w.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	value, found := stored.GetAnnotations()[rebuildRequestAnnotation]
	assert.True(t, found)
	assert.Empty(t, value)
}

func TestRebuildDoesNotReplacePendingRequest(t *testing.T) {
	build := imageBuild("build", "registry.example.test/team/app:default")
	build.SetAnnotations(map[string]string{rebuildRequestAnnotation: "v1.2.3"})
	engine, k8sClient := imageBuildEngine(t, build)
	request := strings.NewReader(`{"tag":"v2.0.0"}`)
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", request)
	assert.Equal(t, http.StatusConflict, w.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Equal(t, "v1.2.3", stored.GetAnnotations()[rebuildRequestAnnotation])
}

func imageBuildEngine(t *testing.T, objects ...client.Object) (*gin.Engine, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	gv := schema.GroupVersion{Group: apiGroup, Version: apiVersion}
	scheme.AddKnownTypeWithName(imageBuildGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("ImageBuildList"), &unstructured.UnstructuredList{})
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	return testutil.EngineWithClient(t, k8sClient, New()), k8sClient
}

func imageBuild(name, image string) *unstructured.Unstructured {
	object := newObject("team-a", name)
	object.Object["spec"] = map[string]any{"output": map[string]any{"image": image}}
	return object
}

func nestedOutputImage(t *testing.T, object *unstructured.Unstructured) string {
	t.Helper()
	image, found, err := unstructured.NestedString(object.Object, "spec", "output", "image")
	require.NoError(t, err)
	require.True(t, found)
	return image
}
