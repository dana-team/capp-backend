package imagebuilds

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/desiredstate/desiredstatetest"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/tracking/trackingtest"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrorsk8s "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

func TestValidate(t *testing.T) {
	valid := imageBuildSpec{
		Source:    source{Type: "Git", Git: gitSource{URL: "https://example.test/repo.git"}},
		BuildFile: buildFile{Mode: "Present"},
		Output:    output{Image: "registry.example.test/team/app"},
	}
	for _, tc := range []struct {
		name string
		edit func(*imageBuildSpec)
	}{
		{name: "unsupported source", edit: func(s *imageBuildSpec) { s.Source.Type = "Archive" }},
		{name: "missing source URL", edit: func(s *imageBuildSpec) { s.Source.Git.URL = "" }},
		{name: "unsupported build file mode", edit: func(s *imageBuildSpec) { s.BuildFile.Mode = "Auto" }},
		{name: "invalid output reference", edit: func(s *imageBuildSpec) { s.Output.Image = "not an image" }},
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
	object.Object["spec"] = map[string]any{
		"source": map[string]any{"type": "Git", "git": map[string]any{
			"url": "https://example.test/repo.git", "cloneSecret": map[string]any{"name": "clone", "data": "must-not-leak"},
		}},
		"output": map[string]any{"image": "registry.example.test/app:tag", "pushSecret": map[string]any{"name": "push", "data": "must-not-leak"}},
		"onPush": map[string]any{"webhookSecretRef": map[string]any{"name": "hook", "key": "token", "data": "must-not-leak"}},
	}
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
	assert.NotContains(t, got.Status, "onPush")
	assert.NotContains(t, got.Status, "secretData")
	source, ok := got.Spec["source"].(map[string]any)
	require.True(t, ok)
	git, ok := source["git"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "clone", git["cloneSecret"])
	output, ok := got.Spec["output"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "push", output["pushSecret"])
	assert.NotContains(t, got.Spec, "onPush")
}

func TestCreateRejectsNativePushConfiguration(t *testing.T) {
	for _, field := range []string{`"onPush":{"webhookSecretName":"hook","webhookSecretKey":"token"}`, `"rebuild":{"mode":"OnPush"}`} {
		t.Run(field, func(t *testing.T) {
			engine, k8sClient := imageBuildEngine(t)
			body := `{"name":"build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"},` + field + `}}`
			w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(body))
			require.Equal(t, http.StatusBadRequest, w.Code)
			assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKey{Namespace: "team-a", Name: "build"}, newObject("team-a", "build")))
		})
	}
}

func TestUpdateRejectsExistingNativePushConfiguration(t *testing.T) {
	for _, field := range []string{"onPush", "rebuild"} {
		t.Run(field, func(t *testing.T) {
			existing := imageBuild("build", "registry.example.test/team/app")
			require.NoError(t, unstructured.SetNestedMap(existing.Object, map[string]any{"mode": "OnPush"}, "spec", field))
			engine, k8sClient := imageBuildEngine(t, existing)
			body := `{"spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
			w := testutil.ServeHTTP(engine, http.MethodPut, "/namespaces/team-a/imagebuilds/build", strings.NewReader(body))
			require.Equal(t, http.StatusConflict, w.Code)
			actual := newObject("team-a", "build")
			require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(actual), actual))
			_, found, err := unstructured.NestedMap(actual.Object, "spec", field)
			require.NoError(t, err)
			require.True(t, found)
		})
	}
}

func TestCreateRejectsDuplicateOutput(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("existing", "docker.io/library/ubuntu"))
	req := `{"name":"new-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"docker.io/library/ubuntu"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	assert.Equal(t, http.StatusConflict, w.Code)
	created := newObject("team-a", "new-build")
	assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created))
}

func TestCreateRejectsInvalidIntentBeforeWriting(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t)
	req := `{"name":"invalid-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Auto"},"output":{"image":"registry.example.test/team/app"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	assert.Equal(t, http.StatusBadRequest, w.Code)
	created := newObject("team-a", "invalid-build")
	assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created))
}

func TestCreateWritesIndependentImageBuild(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t)
	req := `{"name":"new-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	assert.Equal(t, http.StatusCreated, w.Code)
	created := newObject("team-a", "new-build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created))
	assert.Empty(t, created.GetAnnotations())
	got := testutil.ServeHTTP(engine, http.MethodGet, "/namespaces/team-a/imagebuilds/new-build", nil)
	assert.Equal(t, http.StatusOK, got.Code)
	listed := testutil.ServeHTTP(engine, http.MethodGet, "/namespaces/team-a/imagebuilds", nil)
	assert.Equal(t, http.StatusOK, listed.Code)
}

func TestUpdateClearsOmittedIntentAndKeepsObservation(t *testing.T) {
	build := imageBuild("build", "registry.example.test/team/app")
	build.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app", "buildRef": "build-run"}
	engine, k8sClient := imageBuildEngine(t, build)
	req := `{"spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Absent"},"output":{"image":"registry.example.test/team/app"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPut, "/namespaces/team-a/imagebuilds/build", strings.NewReader(req))
	assert.Equal(t, http.StatusOK, w.Code)
	updated := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(updated), updated))
	assert.Equal(t, "registry.example.test/team/app", nestedOutputImage(t, updated))
	spec, ok := updated.Object["spec"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, spec, "rebuild")
	status, ok := updated.Object["status"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "build-run", status["buildRef"])
}

func TestUpdateRejectsDuplicateOutput(t *testing.T) {
	build := imageBuild("build", "registry.example.test/team/app")
	engine, k8sClient := imageBuildEngine(t, build, imageBuild("existing", "registry.example.test/team/app"))
	req := `{"spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPut, "/namespaces/team-a/imagebuilds/build", strings.NewReader(req))
	assert.Equal(t, http.StatusConflict, w.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Equal(t, "registry.example.test/team/app", nestedOutputImage(t, stored))
}

func TestDeleteRemovesImageBuild(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("build", "registry.example.test/team/app"))
	w := testutil.ServeHTTP(engine, http.MethodDelete, "/namespaces/team-a/imagebuilds/build", nil)
	assert.Equal(t, http.StatusNoContent, w.Code)
	deleted := newObject("team-a", "build")
	assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(deleted), deleted))
}

func TestImageBuildDesiredStateAndRollback(t *testing.T) {
	engine, k8sClient, store := trackedImageBuildEngine(t)
	path := "/api/v1/clusters/c1/namespaces/team-a/imagebuilds"
	body := `{"name":"build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git","cloneSecret":"source-auth"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app","pushSecret":"registry-auth"}}}`
	w := engine.Post(path, strings.NewReader(body))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST ImageBuild = %d, want %d: %s", w.Code, http.StatusCreated, w.Body.String())
	}
	record, err := store.Get(t.Context(), desiredstate.Ref{Cluster: "c1", Kind: desiredstate.KindImageBuild, Namespace: "team-a", Name: "build"})
	if err != nil {
		t.Fatalf("store.Get(ImageBuild) error = %v", err)
	}
	for _, name := range []string{"source-auth", "registry-auth"} {
		if !strings.Contains(record.Desired.JSON, name) {
			t.Errorf("desired state %q omits Secret reference %q", record.Desired.JSON, name)
		}
	}
	if strings.Contains(record.Desired.JSON, "status") || strings.Contains(record.Desired.JSON, rebuildRequestAnnotation) {
		t.Errorf("desired state contains operator state: %s", record.Desired.JSON)
	}

	live := newObject("team-a", "build")
	if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(live), live); err != nil {
		t.Fatalf("Get(ImageBuild) error = %v", err)
	}
	live.Object["spec"] = map[string]any{"output": map[string]any{"image": "registry.example.test/team/changed"}}
	if err := k8sClient.Update(t.Context(), live); err != nil {
		t.Fatalf("Update(ImageBuild) error = %v", err)
	}
	got := trackingtest.Drift(t, engine.Get(path+"/build"))
	if got == nil || got.State != drift.StateChanged {
		t.Fatalf("GET ImageBuild drift = %v, want changed", got)
	}
	w = engine.PostJSON(path+"/build/drift/revert", trackingtest.Action(got))
	if w.Code != http.StatusOK {
		t.Fatalf("POST ImageBuild revert = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(live), live); err != nil {
		t.Fatalf("Get(restored ImageBuild) error = %v", err)
	}
	if image := nestedOutputImage(t, live); image != "registry.example.test/team/app" {
		t.Errorf("restored output image = %q, want configured image", image)
	}
}

func TestImageBuildRevertRejectsNativePushConfiguration(t *testing.T) {
	for _, field := range []string{"onPush", "rebuild"} {
		for _, missing := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/missing=%t", field, missing), func(t *testing.T) {
				engine, k8sClient, _ := trackedImageBuildEngine(t)
				path := "/api/v1/clusters/c1/namespaces/team-a/imagebuilds"
				body := `{"name":"build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
				require.Equal(t, http.StatusCreated, engine.Post(path, strings.NewReader(body)).Code)
				live := newObject("team-a", "build")
				require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(live), live))
				value := map[string]any{"mode": "OnPush"}
				if field == "onPush" {
					value = map[string]any{"webhookSecretRef": map[string]any{"name": "hook", "key": "token"}}
				}
				require.NoError(t, unstructured.SetNestedMap(live.Object, value, "spec", field))
				require.NoError(t, k8sClient.Update(t.Context(), live))
				observed := trackingtest.Drift(t, engine.Get(path+"/build"))
				require.Equal(t, http.StatusOK, engine.PostJSON(path+"/build/drift/accept", trackingtest.Action(observed)).Code)
				if missing {
					require.NoError(t, k8sClient.Delete(t.Context(), live))
				} else {
					unstructured.RemoveNestedField(live.Object, "spec", field)
					require.NoError(t, k8sClient.Update(t.Context(), live))
				}
				observed = trackingtest.Drift(t, engine.Get(path+"/build"))
				w := engine.PostJSON(path+"/build/drift/revert", trackingtest.Action(observed))
				require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
				actual := newObject("team-a", "build")
				err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(actual), actual)
				if missing {
					require.True(t, apierrorsk8s.IsNotFound(err))
					return
				}
				require.NoError(t, err)
				_, found, err := unstructured.NestedFieldNoCopy(actual.Object, "spec", field)
				require.NoError(t, err)
				require.False(t, found)
			})
		}
	}
}

func TestImageBuildListReportsDriftAndMissing(t *testing.T) {
	engine, k8sClient, _ := trackedImageBuildEngine(t)
	path := "/api/v1/clusters/c1/namespaces/team-a/imagebuilds"
	for _, name := range []string{"changed", "missing"} {
		body := `{"name":"` + name + `","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/` + name + `"}}}`
		if w := engine.Post(path, strings.NewReader(body)); w.Code != http.StatusCreated {
			t.Fatalf("POST ImageBuild %q = %d, want %d: %s", name, w.Code, http.StatusCreated, w.Body.String())
		}
	}
	changed := newObject("team-a", "changed")
	if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(changed), changed); err != nil {
		t.Fatalf("Get(changed ImageBuild) error = %v", err)
	}
	if err := unstructured.SetNestedField(changed.Object, "registry.example.test/team/updated", "spec", "output", "image"); err != nil {
		t.Fatalf("SetNestedField(output.image) error = %v", err)
	}
	if err := k8sClient.Update(t.Context(), changed); err != nil {
		t.Fatalf("Update(changed ImageBuild) error = %v", err)
	}
	missing := newObject("team-a", "missing")
	if err := k8sClient.Delete(t.Context(), missing); err != nil {
		t.Fatalf("Delete(missing ImageBuild) error = %v", err)
	}
	w := engine.Get(path)
	if w.Code != http.StatusOK {
		t.Fatalf("GET ImageBuild list = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	var response api.ListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode ImageBuild list: %v", err)
	}
	if len(response.Items) != 1 || response.Items[0].Name != "changed" || response.Items[0].Drift == nil || response.Items[0].Drift.State != drift.StateChanged {
		t.Errorf("ImageBuild list items = %+v, want changed item with changed drift", response.Items)
	}
	if len(response.Missing) != 1 || response.Missing[0].Name != "missing" {
		t.Errorf("ImageBuild list missing = %+v, want missing ImageBuild", response.Missing)
	}
}

func TestImageBuildWriteSurvivesDesiredStateFailure(t *testing.T) {
	engine, k8sClient, store := trackedImageBuildEngine(t)
	store.SaveErr = errors.New("store unavailable")
	path := "/api/v1/clusters/c1/namespaces/team-a/imagebuilds"
	body := `{"name":"build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
	w := engine.Post(path, strings.NewReader(body))
	if w.Code != http.StatusCreated {
		t.Fatalf("POST ImageBuild = %d, want %d: %s", w.Code, http.StatusCreated, w.Body.String())
	}
	var response api.Response
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode ImageBuild response: %v", err)
	}
	if len(response.Warnings) == 0 {
		t.Errorf("ImageBuild response warnings = %v, want desired-state warning", response.Warnings)
	}
	created := newObject("team-a", "build")
	if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created); err != nil {
		t.Errorf("Get(created ImageBuild) error = %v, want successful cluster write", err)
	}
}

func TestImageBuildMigrationCreatesFreshDestination(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	if err := unstructured.SetNestedMap(source.Object, map[string]any{"type": "Git", "git": map[string]any{"url": "https://example.test/repo", "cloneSecret": map[string]any{"name": "clone"}}}, "spec", "source"); err != nil {
		t.Fatalf("SetNestedMap(source) error = %v", err)
	}
	if err := unstructured.SetNestedMap(source.Object, map[string]any{"name": "push"}, "spec", "output", "pushSecret"); err != nil {
		t.Fatalf("SetNestedMap(output.pushSecret) error = %v", err)
	}
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1", "buildRunCounter": int64(4)}
	source.SetAnnotations(map[string]string{"note": "intent"})
	sourceClient := imageBuildClient(t, source)
	targetNamespace := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target"}}
	targetClient := imageBuildClient(t, targetNamespace)
	targetCluster := &cluster.ClusterClient{}
	targetCluster.SetHealthy(true)
	manager := &testutil.MockClusterManager{
		GetFn: func(name string) (*cluster.ClusterClient, error) {
			if name != "c2" {
				t.Errorf("target cluster = %q, want explicitly selected c2", name)
			}
			return targetCluster, nil
		},
		ClientForFn: func(_ *cluster.ClusterClient, credential auth.ClusterCredential) (client.Client, error) {
			if credential.ImpersonateUser != "alice" {
				t.Errorf("ClientFor user = %q, want caller identity", credential.ImpersonateUser)
			}
			return targetClient, nil
		},
		IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, namespace string) bool { return namespace == "target" },
	}
	tracker, store := trackingtest.New(t)
	handler := New().WithTracker(tracker).WithClusterManager(manager)
	engine := trackingtest.Engine(t, sourceClient, handler)
	w := engine.PostJSON("/api/v1/clusters/c1/namespaces/team-a/imagebuilds/build/migrate", api.MigrateRequest{
		TargetCluster: "c2", TargetNamespace: "target",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST ImageBuild migration = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	var migration api.MigrateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &migration); err != nil {
		t.Fatalf("decode ImageBuild migration response: %v", err)
	}
	if migration.SourceCluster != "c1" || migration.TargetCluster != "c2" || migration.SourceDeleted {
		t.Errorf("ImageBuild migration response = %+v, want explicit c1 to c2 copy", migration)
	}
	destination := newObject("target", "build")
	if err := targetClient.Get(t.Context(), client.ObjectKeyFromObject(destination), destination); err != nil {
		t.Fatalf("Get(migrated ImageBuild) error = %v", err)
	}
	if _, found := destination.Object["status"]; found {
		t.Errorf("migrated ImageBuild status = %v, want fresh status", destination.Object["status"])
	}
	if _, found := destination.GetAnnotations()[rebuildRequestAnnotation]; found {
		t.Errorf("migrated ImageBuild copied pending trigger annotation")
	}
	if len(destination.GetAnnotations()) != 0 {
		t.Errorf("migrated ImageBuild annotations = %v, want no copied annotations", destination.GetAnnotations())
	}
	if _, found, _ := unstructured.NestedMap(destination.Object, "spec", "source", "git", "cloneSecret"); !found {
		t.Errorf("migrated ImageBuild lost source Secret reference")
	}
	if _, found, _ := unstructured.NestedMap(destination.Object, "spec", "output", "pushSecret"); !found {
		t.Errorf("migrated ImageBuild lost output Secret reference")
	}
	secret := &corev1.Secret{}
	if err := targetClient.Get(t.Context(), client.ObjectKey{Namespace: "target", Name: "clone"}, secret); err == nil {
		t.Errorf("migration copied user-managed source Secret")
	}
	if _, err := store.Get(t.Context(), desiredstate.Ref{Cluster: "c2", Kind: desiredstate.KindImageBuild, Namespace: "target", Name: "build"}); err != nil {
		t.Errorf("destination desired-state record error = %v", err)
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKeyFromObject(source), source); err != nil {
		t.Errorf("Get(source ImageBuild) error = %v, want source retained", err)
	}
}

func TestMigrate(t *testing.T) {
	source := webhookImageBuild("build", "registry.example.test/team/app")
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
	sourceClient := imageBuildClient(t, source)
	targetClient := imageBuildClient(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target"}})
	targetCluster := &cluster.ClusterClient{}
	targetCluster.SetHealthy(true)
	manager := &testutil.MockClusterManager{
		GetFn:                func(string) (*cluster.ClusterClient, error) { return targetCluster, nil },
		ClientForFn:          func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) { return targetClient, nil },
		IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
	}
	engine := trackingtest.Engine(t, sourceClient, New().WithClusterManager(manager))
	w := engine.PostJSON("/api/v1/clusters/c1/namespaces/team-a/imagebuilds/build/migrate", api.MigrateRequest{
		TargetCluster: "c2", TargetNamespace: "target", DeleteSource: true,
	})
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "remove gitWebhook") {
		t.Fatalf("migrate with webhook = %d %s, want conflict explaining reconfiguration", w.Code, w.Body.String())
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKeyFromObject(source), newObject("team-a", "build")); err != nil {
		t.Fatalf("source after rejected migration: %v", err)
	}
	if err := targetClient.Get(t.Context(), client.ObjectKey{Namespace: "target", Name: "build"}, newObject("target", "build")); !apierrorsk8s.IsNotFound(err) {
		t.Fatalf("destination after rejected migration: got %v, want not found", err)
	}
}

func TestCheckMigrationOutputRejectsSourceRepositoryOnSameCluster(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	client := imageBuildClient(t, source)

	err := checkMigrationOutput(t.Context(), client, source, false)
	require.ErrorContains(t, err, "already owns this output repository")
}

func TestCheckMigrationOutputRejectsMalformedExistingImageBuild(t *testing.T) {
	source := imageBuild("source", "registry.example.test/team/source")
	existing := imageBuild("existing", "registry.example.test/team/other")
	if err := unstructured.SetNestedField(existing.Object, "invalid", "spec", "output"); err != nil {
		t.Fatalf("SetNestedField(output) error = %v", err)
	}
	target := imageBuildClient(t, existing)

	err := checkMigrationOutput(t.Context(), target, source, false)
	require.ErrorContains(t, err, "internal server error")
}

func TestImageBuildMigrationCanMoveWithinCluster(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
	sourceClient := imageBuildClient(t, source, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target"}})
	targetCluster := &cluster.ClusterClient{}
	targetCluster.SetHealthy(true)
	manager := &testutil.MockClusterManager{
		GetFn: func(string) (*cluster.ClusterClient, error) { return targetCluster, nil },
		ClientForFn: func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) {
			return sourceClient, nil
		},
		IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
	}
	engine := trackingtest.Engine(t, sourceClient, New().WithClusterManager(manager))
	w := engine.PostJSON("/api/v1/clusters/c1/namespaces/team-a/imagebuilds/build/migrate", api.MigrateRequest{
		TargetCluster: "c1", TargetNamespace: "target", DeleteSource: true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST same-cluster ImageBuild migration = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKey{Namespace: "team-a", Name: "build"}, newObject("team-a", "build")); !apierrorsk8s.IsNotFound(err) {
		t.Errorf("Get(source ImageBuild) error = %v, want not found after move", err)
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKey{Namespace: "target", Name: "build"}, newObject("target", "build")); err != nil {
		t.Errorf("Get(destination ImageBuild) error = %v, want migrated object", err)
	}
}

func TestImageBuildMigrationCanDeleteSourceAfterCopy(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
	deleteClient := &preconditionClient{Client: imageBuildClient(t, source)}
	sourceClient := client.Client(deleteClient)
	targetClient := imageBuildClient(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target"}})
	targetCluster := &cluster.ClusterClient{}
	targetCluster.SetHealthy(true)
	manager := &testutil.MockClusterManager{
		GetFn:                func(string) (*cluster.ClusterClient, error) { return targetCluster, nil },
		ClientForFn:          func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) { return targetClient, nil },
		IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
	}
	engine := trackingtest.Engine(t, sourceClient, New().WithClusterManager(manager))
	w := engine.PostJSON("/api/v1/clusters/c1/namespaces/team-a/imagebuilds/build/migrate", api.MigrateRequest{
		TargetCluster: "c2", TargetNamespace: "target", DeleteSource: true,
	})
	if w.Code != http.StatusOK {
		t.Fatalf("POST ImageBuild migration = %d, want %d: %s", w.Code, http.StatusOK, w.Body.String())
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKey{Namespace: "team-a", Name: "build"}, newObject("team-a", "build")); !apierrorsk8s.IsNotFound(err) {
		t.Errorf("Get(source ImageBuild) error = %v, want not found after deleteSource", err)
	}
	if deleteClient.preconditions == nil || deleteClient.preconditions.UID == nil || deleteClient.preconditions.ResourceVersion == nil {
		t.Fatalf("Delete(source ImageBuild) preconditions = %+v, want UID and resource version", deleteClient.preconditions)
	}
	if err := targetClient.Get(t.Context(), client.ObjectKey{Namespace: "target", Name: "build"}, newObject("target", "build")); err != nil {
		t.Errorf("Get(destination ImageBuild) error = %v, want retained destination", err)
	}
}

func TestImageBuildMigrationRollsBackWhenSourceDeleteFails(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
	deleteClient := &preconditionClient{Client: imageBuildClient(t, source), deleteErr: errors.New("source delete failed")}
	sourceClient := client.Client(deleteClient)
	targetClient := imageBuildClient(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target"}})
	targetCluster := &cluster.ClusterClient{}
	targetCluster.SetHealthy(true)
	manager := &testutil.MockClusterManager{
		GetFn:                func(string) (*cluster.ClusterClient, error) { return targetCluster, nil },
		ClientForFn:          func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) { return targetClient, nil },
		IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
	}
	engine := trackingtest.Engine(t, sourceClient, New().WithClusterManager(manager))
	w := engine.PostJSON("/api/v1/clusters/c1/namespaces/team-a/imagebuilds/build/migrate", api.MigrateRequest{
		TargetCluster: "c2", TargetNamespace: "target", DeleteSource: true,
	})
	if w.Code < http.StatusBadRequest {
		t.Fatalf("POST ImageBuild migration = %d, want error: %s", w.Code, w.Body.String())
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKey{Namespace: "team-a", Name: "build"}, newObject("team-a", "build")); err != nil {
		t.Errorf("Get(source ImageBuild) error = %v, want source retained", err)
	}
	if err := targetClient.Get(t.Context(), client.ObjectKey{Namespace: "target", Name: "build"}, newObject("target", "build")); !apierrorsk8s.IsNotFound(err) {
		t.Errorf("Get(destination ImageBuild) error = %v, want destination rolled back", err)
	}
}

type preconditionClient struct {
	client.Client
	preconditions *metav1.Preconditions
	deleteErr     error
}

func (c *preconditionClient) Delete(ctx context.Context, object client.Object, options ...client.DeleteOption) error {
	deleteOptions := (&client.DeleteOptions{}).ApplyOptions(options)
	c.preconditions = deleteOptions.Preconditions
	if c.deleteErr != nil {
		return c.deleteErr
	}
	return c.Client.Delete(ctx, object, options...)
}

func TestImageBuildMigrationReadinessRejectsOnPushAndPendingRequests(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(*unstructured.Unstructured)
	}{
		{name: "OnPush", edit: func(object *unstructured.Unstructured) {
			if err := unstructured.SetNestedMap(object.Object, map[string]any{"webhookSecretRef": map[string]any{"name": "hook", "key": "token"}}, "spec", "onPush"); err != nil {
				t.Fatalf("SetNestedMap(onPush) error = %v", err)
			}
		}},
		{name: "pending request", edit: func(object *unstructured.Unstructured) {
			object.SetAnnotations(map[string]string{rebuildRequestAnnotation: "release-2"})
		}},
		{name: "accepted request queue", edit: func(object *unstructured.Unstructured) {
			if err := unstructured.SetNestedSlice(object.Object, []any{map[string]any{"tag": "release-2"}}, "status", "pendingRebuildRequests"); err != nil {
				t.Fatalf("SetNestedSlice(pendingRebuildRequests) error = %v", err)
			}
		}},
		{name: "active build", edit: func(object *unstructured.Unstructured) {
			object.Object["status"] = map[string]any{
				"latestImage": "registry.example.test/team/app:release-1",
				"conditions":  []any{map[string]any{"type": "Ready", "status": "Unknown"}},
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := imageBuild("build", "registry.example.test/team/app")
			source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
			tc.edit(source)
			if migrationReady(source) {
				t.Errorf("migrationReady(%s) = true, want false", tc.name)
			}
		})
	}
}

func TestImageBuildMigrationRequiresTargetNamespaceAccess(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
	targetCluster := &cluster.ClusterClient{}
	targetCluster.SetHealthy(true)
	manager := &testutil.MockClusterManager{
		GetFn:                func(string) (*cluster.ClusterClient, error) { return targetCluster, nil },
		IsNamespaceAllowedFn: func(_ *cluster.ClusterClient, _ string) bool { return false },
		ClientForFn: func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) {
			t.Error("ClientFor called without destination namespace authorization")
			return nil, nil
		},
	}
	engine := trackingtest.Engine(t, imageBuildClient(t, source), New().WithClusterManager(manager))
	w := engine.PostJSON("/api/v1/clusters/c1/namespaces/team-a/imagebuilds/build/migrate", api.MigrateRequest{
		TargetCluster: "c2", TargetNamespace: "denied",
	})
	if w.Code != http.StatusForbidden {
		t.Errorf("POST ImageBuild migration = %d, want %d: %s", w.Code, http.StatusForbidden, w.Body.String())
	}
}

func imageBuildClient(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme(core): %v", err)
	}
	gv := schema.GroupVersion{Group: apiGroup, Version: apiVersion}
	scheme.AddKnownTypeWithName(imageBuildGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("ImageBuildList"), &unstructured.UnstructuredList{})
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func trackedImageBuildEngine(t *testing.T, objects ...client.Object) (*testutil.EngineHelper, client.Client, *desiredstatetest.MemoryStore) {
	t.Helper()
	tracker, store := trackingtest.New(t)
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	gv := schema.GroupVersion{Group: apiGroup, Version: apiVersion}
	scheme.AddKnownTypeWithName(imageBuildGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("ImageBuildList"), &unstructured.UnstructuredList{})
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	return trackingtest.Engine(t, k8sClient, New().WithTracker(tracker)), k8sClient, store
}

func TestRebuildWritesRequestAnnotation(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("build", "registry.example.test/team/app"))
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", strings.NewReader(`{"tag":"release-1"}`))
	assert.Equal(t, http.StatusAccepted, w.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Equal(t, "release-1", stored.GetAnnotations()[rebuildRequestAnnotation])
}

func TestRebuildRejectsInvalidTagAndPendingRequest(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("build", "registry.example.test/team/app"))
	invalid := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", strings.NewReader(`{"tag":"bad/tag"}`))
	assert.Equal(t, http.StatusBadRequest, invalid.Code)
	first := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", strings.NewReader(`{"tag":"release-1"}`))
	assert.Equal(t, http.StatusAccepted, first.Code)
	same := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", strings.NewReader(`{"tag":"release-1"}`))
	assert.Equal(t, http.StatusAccepted, same.Code)
	other := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds/build/rebuild", strings.NewReader(`{"tag":"release-2"}`))
	assert.Equal(t, http.StatusConflict, other.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Equal(t, "release-1", stored.GetAnnotations()[rebuildRequestAnnotation])
}

func TestGitWebhookRecordsTagForNamedImageBuild(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, webhookImageBuild("build", "registry.example.test/team/app"), webhookTokenSecret())
	h := New()
	h.RegisterWebhookRoute(engine.Group(""))
	path := "/namespaces/team-a/imagebuilds/build/git-webhook"
	unauthorized := testutil.ServeHTTP(engine, http.MethodPost, path, strings.NewReader(`{"tag":"release-1"}`))
	assert.Equal(t, http.StatusUnauthorized, unauthorized.Code)

	for _, body := range []string{`{`, `{"tag":1}`, `{"other":"value"}`, `{"tag":"bad/tag"}`} {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		request.Header.Set("X-Gitlab-Token", "webhook-secret")
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		assert.Equal(t, http.StatusBadRequest, response.Code, body)
	}

	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"tag":"release-1","ref":"refs/heads/main"}`))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusAccepted, response.Code)
	request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"tag":"release-1"}`))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusAccepted, response.Code)
	request = httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"tag":"release-2"}`))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusConflict, response.Code)
	stored := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
	assert.Equal(t, "release-1", stored.GetAnnotations()[rebuildRequestAnnotation])

	request = httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/missing/git-webhook", strings.NewReader(`{"tag":"release-2"}`))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusUnauthorized, response.Code)
}

func TestGitWebhookAuthentication(t *testing.T) {
	unconfigured := imageBuild("unconfigured", "registry.example.test/team/unconfigured")
	configured := webhookImageBuild("configured", "registry.example.test/team/configured")
	missing := webhookImageBuild("missing", "registry.example.test/team/missing")
	missing.SetAnnotations(map[string]string{consts.ImageBuildGitWebhookSecretNameAnnotation: "absent", consts.ImageBuildGitWebhookSecretKeyAnnotation: "token"})
	engine, _ := imageBuildEngine(t, unconfigured, configured, missing, webhookTokenSecret())
	New().RegisterWebhookRoute(engine.Group(""))
	for _, tc := range []struct {
		name, token string
		want        int
	}{
		{"unconfigured", "webhook-secret", http.StatusUnauthorized},
		{"configured", "wrong-secret", http.StatusUnauthorized},
		{"configured", "webhook-secret", http.StatusAccepted},
		{"missing", "webhook-secret", http.StatusUnauthorized},
	} {
		t.Run(tc.name+"/"+tc.token, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/"+tc.name+"/git-webhook", strings.NewReader(`{"tag":"release-1"}`))
			request.Header.Set("X-Gitlab-Token", tc.token)
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			assert.Equal(t, tc.want, response.Code)
		})
	}
}

func TestGitWebhookRejectsChangedImageBuild(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, webhookImageBuild("build", "registry.example.test/team/app"), webhookTokenSecret())
	New().RegisterWebhookRoute(engine.Group(""))
	body := strings.NewReader(`{"tag":"release-1"}`)
	request := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", readFunc(func(p []byte) (int, error) {
		object := newObject("team-a", "build")
		require.NoError(t, k8sClient.Get(context.Background(), client.ObjectKeyFromObject(object), object))
		object.SetAnnotations(map[string]string{consts.ImageBuildGitWebhookSecretNameAnnotation: "new-hook"})
		require.NoError(t, k8sClient.Update(context.Background(), object))
		return body.Read(p)
	}))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusConflict, response.Code)
	object := newObject("team-a", "build")
	require.NoError(t, k8sClient.Get(context.Background(), client.ObjectKeyFromObject(object), object))
	assert.NotContains(t, object.GetAnnotations(), rebuildRequestAnnotation)
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(p []byte) (int, error) { return f(p) }

func TestGitWebhookRejectsFullOperatorQueue(t *testing.T) {
	object := webhookImageBuild("build", "registry.example.test/team/app")
	object.Object["status"] = map[string]any{"pendingRebuildRequests": make([]any, 100)}
	engine, _ := imageBuildEngine(t, object, webhookTokenSecret())
	h := New()
	h.RegisterWebhookRoute(engine.Group(""))
	request := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", strings.NewReader(`{"tag":"release-1"}`))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusConflict, response.Code)
}

func TestGitWebhookRejectsBodyOverLimit(t *testing.T) {
	engine, _ := imageBuildEngine(t, webhookImageBuild("build", "registry.example.test/team/app"), webhookTokenSecret())
	h := New()
	h.RegisterWebhookRoute(engine.Group(""))
	body := `{"tag":"release-1"}` + strings.Repeat(" ", 1<<20)
	request := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", strings.NewReader(body))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code)
}

func TestImageBuildListAllCoversEveryNamespace(t *testing.T) {
	foreign := imageBuild("foreign", "registry.example.test/team/foreign")
	foreign.SetNamespace("team-c")
	engine, k8sClient, _ := trackedImageBuildEngine(t, foreign)
	for _, target := range []struct{ namespace, name string }{
		{"team-a", "first"}, {"team-b", "second"}, {"team-b", "gone"},
	} {
		body := `{"name":"` + target.name + `","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/` + target.name + `"}}}`
		path := "/api/v1/clusters/c1/namespaces/" + target.namespace + "/imagebuilds"
		if w := engine.Post(path, strings.NewReader(body)); w.Code != http.StatusCreated {
			t.Fatalf("POST ImageBuild %s/%s = %d, want %d: %s", target.namespace, target.name, w.Code, http.StatusCreated, w.Body.String())
		}
	}
	changed := newObject("team-a", "first")
	require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(changed), changed))
	require.NoError(t, unstructured.SetNestedField(changed.Object, "registry.example.test/team/updated", "spec", "output", "image"))
	require.NoError(t, k8sClient.Update(t.Context(), changed))
	require.NoError(t, k8sClient.Delete(t.Context(), newObject("team-b", "gone")))

	w := engine.Get("/api/v1/clusters/c1/imagebuilds")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var response api.ListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &response))
	assert.Equal(t, 3, response.Total)
	got := map[string]*drift.Drift{}
	for _, item := range response.Items {
		got[item.Namespace+"/"+item.Name] = item.Drift
	}
	require.Len(t, got, 3)
	require.Contains(t, got, "team-a/first")
	require.Contains(t, got, "team-b/second")
	require.Contains(t, got, "team-c/foreign")
	if assert.NotNil(t, got["team-c/foreign"]) {
		assert.Equal(t, drift.StateUnmanaged, got["team-c/foreign"].State)
	}
	if assert.NotNil(t, got["team-a/first"]) {
		assert.Equal(t, drift.StateChanged, got["team-a/first"].State)
	}
	if assert.NotNil(t, got["team-b/second"]) {
		assert.Equal(t, drift.StateInSync, got["team-b/second"].State)
	}
	require.Len(t, response.Missing, 1)
	assert.Equal(t, "team-b", response.Missing[0].Namespace)
	assert.Equal(t, "gone", response.Missing[0].Name)
}

func TestImageBuildListAllReturnsEmptyList(t *testing.T) {
	engine, _ := imageBuildEngine(t)
	w := testutil.ServeHTTP(engine, http.MethodGet, "/imagebuilds", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"items":[],"total":0}`, w.Body.String())
}

func TestImageBuildListAllReportsListError(t *testing.T) {
	scheme := runtime.NewScheme()
	gv := schema.GroupVersion{Group: apiGroup, Version: apiVersion}
	scheme.AddKnownTypeWithName(imageBuildGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("ImageBuildList"), &unstructured.UnstructuredList{})
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithInterceptorFuncs(interceptor.Funcs{
		List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
			return apierrorsk8s.NewForbidden(schema.GroupResource{Group: apiGroup, Resource: resource}, "", errors.New("cluster-wide list denied"))
		},
	}).Build()
	w := testutil.ServeHTTP(testutil.EngineWithClient(t, k8sClient, New()), http.MethodGet, "/imagebuilds", nil)
	assert.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
}

func imageBuildEngine(t *testing.T, objects ...client.Object) (*gin.Engine, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	gv := schema.GroupVersion{Group: apiGroup, Version: apiVersion}
	scheme.AddKnownTypeWithName(imageBuildGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("ImageBuildList"), &unstructured.UnstructuredList{})
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	return testutil.EngineWithClient(t, k8sClient, New()), k8sClient
}

func webhookImageBuild(name, image string) *unstructured.Unstructured {
	object := imageBuild(name, image)
	object.SetAnnotations(map[string]string{
		consts.ImageBuildGitWebhookSecretNameAnnotation: "webhook",
		consts.ImageBuildGitWebhookSecretKeyAnnotation:  "token",
	})
	return object
}

func webhookTokenSecret() *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "webhook"}, Data: map[string][]byte{"token": []byte("webhook-secret")}}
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
