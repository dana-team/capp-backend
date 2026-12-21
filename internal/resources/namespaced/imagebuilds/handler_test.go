package imagebuilds

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/desiredstate/desiredstatetest"
	"github.com/dana-team/capp-backend/internal/resources/tracking/trackingtest"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrorsk8s "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		Output:    output{Image: "registry.example.test/team/app"},
	}
	for _, tc := range []struct {
		name string
		edit func(*imageBuildSpec)
	}{
		{name: "unsupported source", edit: func(s *imageBuildSpec) { s.Source.Type = "Archive" }},
		{name: "missing source URL", edit: func(s *imageBuildSpec) { s.Source.Git.URL = "" }},
		{name: "URL with password", edit: func(s *imageBuildSpec) { s.Source.Git.URL = "https://oauth2:token@example.test/repo.git" }},
		{name: "URL with token as username", edit: func(s *imageBuildSpec) { s.Source.Git.URL = "https://token@example.test/repo.git" }},
		{name: "SSH URL with password", edit: func(s *imageBuildSpec) { s.Source.Git.URL = "ssh://git:token@example.test/repo.git" }},
		{name: "malformed URL", edit: func(s *imageBuildSpec) { s.Source.Git.URL = "https://user%zz@example.test/repo.git" }},
		{name: "unsupported build file mode", edit: func(s *imageBuildSpec) { s.BuildFile.Mode = "Auto" }},
		{name: "invalid output reference", edit: func(s *imageBuildSpec) { s.Output.Image = "not an image" }},
		{name: "on push without rebuild", edit: func(s *imageBuildSpec) { s.OnPush = &onPush{} }},
		{name: "on push requires secret name and key", edit: func(s *imageBuildSpec) {
			s.Rebuild = &rebuild{Mode: "OnPush"}
			s.OnPush = &onPush{WebhookSecretName: "hook"}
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
	for _, gitURL := range []string{"ssh://git@example.test/repo.git", "git@example.test:repo.git"} {
		valid.Source.Git.URL = gitURL
		_, err := validate(valid)
		require.NoError(t, err, "valid Git URL %q", gitURL)
	}
}

func TestToSpec(t *testing.T) {
	for _, contextDir := range []string{"", "services/app"} {
		spec := imageBuildSpec{Source: source{ContextDir: contextDir}}
		got, found, err := unstructured.NestedString(toSpec(spec), "source", "contextDir")
		if err != nil || found != (contextDir != "") || got != contextDir {
			t.Errorf("toSpec with contextDir %q = (%q, %t, %v), want (%q, %t, nil)", contextDir, got, found, err, contextDir, contextDir != "")
		}
	}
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
	source, ok := got.Spec["source"].(map[string]any)
	require.True(t, ok)
	git, ok := source["git"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "clone", git["cloneSecret"])
	output, ok := got.Spec["output"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "push", output["pushSecret"])
	specOnPush, ok := got.Spec["onPush"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "hook", specOnPush["webhookSecretName"])
	assert.Equal(t, "token", specOnPush["webhookSecretKey"])
	assert.NotContains(t, specOnPush, "webhookSecretRef")
}

func TestCreateRejectsDuplicateOutput(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t, imageBuild("existing", "docker.io/library/ubuntu"))
	req := `{"name":"new-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"docker.io/library/ubuntu"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	assert.Equal(t, http.StatusConflict, w.Code)
	created := newObject("team-a", "new-build")
	assert.Error(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(created), created))
}

func TestCreateRejectsOutputOwnedByAnotherNamespace(t *testing.T) {
	existing := imageBuild("private-build", "registry.example.test/team/app")
	existing.SetNamespace("team-b")
	admin := imageBuildClient(t, existing)
	caller := client.NewNamespacedClient(admin, "team-a")
	engine := testutil.EngineWithAdminClient(t, caller, admin, cluster.ClusterMeta{}, New())
	req := `{"name":"new-build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
	w := testutil.ServeHTTP(engine, http.MethodPost, "/namespaces/team-a/imagebuilds", strings.NewReader(req))
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), "private-build")
	require.NotContains(t, w.Body.String(), "team-b")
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

func TestCreateAndUpdateWithNamespacedPermissions(t *testing.T) {
	admin := imageBuildClient(t, imageBuild("existing", "registry.example.test/team/taken"))
	caller := &noClusterListClient{Client: admin}
	engine := testutil.EngineWithAdminClient(t, caller, admin, cluster.ClusterMeta{}, New())
	body := `{"name":"build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
	for _, request := range []struct {
		method, path string
		want         int
	}{
		{http.MethodPost, "/namespaces/team-a/imagebuilds", http.StatusCreated},
		{http.MethodPut, "/namespaces/team-a/imagebuilds/build", http.StatusOK},
	} {
		w := testutil.ServeHTTP(engine, request.method, request.path, strings.NewReader(body))
		if w.Code != request.want {
			t.Fatalf("%s %s = %d, want %d: %s", request.method, request.path, w.Code, request.want, w.Body.String())
		}
	}
	conflicting := strings.ReplaceAll(body, "registry.example.test/team/app", "registry.example.test/team/taken")
	w := testutil.ServeHTTP(engine, http.MethodPut, "/namespaces/team-a/imagebuilds/build", strings.NewReader(conflicting))
	if w.Code != http.StatusConflict || strings.Contains(w.Body.String(), "existing") {
		t.Fatalf("conflicting update = %d, %s; want conflict without owner details", w.Code, w.Body.String())
	}
}

type noClusterListClient struct{ client.Client }

func (c *noClusterListClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	options := (&client.ListOptions{}).ApplyOptions(opts)
	if options.Namespace == "" {
		return apierrorsk8s.NewForbidden(schema.GroupResource{Group: apiGroup, Resource: resource}, "", errors.New("cluster list denied"))
	}
	return c.Client.List(ctx, list, opts...)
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

func TestValidateRevert(t *testing.T) {
	for _, missing := range []bool{true, false} {
		name := "changed"
		if missing {
			name = "missing"
		}
		t.Run(name, func(t *testing.T) {
			engine, k8sClient, _ := trackedImageBuildEngine(t, imageBuild("unrelated", "registry.example.test/team/unrelated"))
			path := "/api/v1/clusters/c1/namespaces/team-a/imagebuilds"
			body := `{"name":"build","spec":{"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}}}`
			w := engine.Post(path, strings.NewReader(body))
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			build := newObject("team-a", "build")
			require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(build), build))
			if missing {
				require.NoError(t, k8sClient.Delete(t.Context(), build))
			} else {
				require.NoError(t, unstructured.SetNestedField(build.Object, "registry.example.test/team/changed", "spec", "output", "image"))
				require.NoError(t, k8sClient.Update(t.Context(), build))
			}
			other := imageBuild("other", "registry.example.test/team/app:latest")
			other.SetNamespace("team-b")
			require.NoError(t, k8sClient.Create(t.Context(), other))
			d := trackingtest.Drift(t, engine.Get(path+"/build"))
			require.NotNil(t, d)
			w = engine.PostJSON(path+"/build/drift/revert", trackingtest.Action(d))
			require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
			stored := newObject("team-a", "build")
			err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored)
			if missing {
				require.True(t, apierrorsk8s.IsNotFound(err))
			} else {
				require.NoError(t, err)
				assert.Equal(t, "registry.example.test/team/changed", nestedOutputImage(t, stored))
			}
		})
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
	targetAdmin := imageBuildClient(t, targetNamespace)
	targetClient := &noClusterListClient{Client: targetAdmin}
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
			if credential.ImpersonateUser == "" {
				return targetAdmin, nil
			}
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

func TestMigrateSourceAlreadyDeleted(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
	sourceClient := &preconditionClient{Client: imageBuildClient(t, source), deleteBeforeNotFound: true}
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
	var response api.MigrateResponse
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode migration response: %v", err)
	}
	if !response.SourceDeleted {
		t.Error("migration SourceDeleted = false, want true")
	}
	if err := sourceClient.Get(t.Context(), client.ObjectKeyFromObject(source), newObject("team-a", "build")); !apierrorsk8s.IsNotFound(err) {
		t.Errorf("Get(source ImageBuild) error = %v, want not found", err)
	}
	if err := targetClient.Get(t.Context(), client.ObjectKey{Namespace: "target", Name: "build"}, newObject("target", "build")); err != nil {
		t.Errorf("Get(destination ImageBuild) error = %v, want retained destination", err)
	}
}

func TestImageBuildMigrationRollsBackWhenSourceDeleteFails(t *testing.T) {
	source := imageBuild("build", "registry.example.test/team/app")
	source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
	deleteClient := &preconditionClient{Client: imageBuildClient(t, source), deleteErr: apierrorsk8s.NewForbidden(schema.GroupResource{Resource: "imagebuilds"}, "build", errors.New("delete denied"))}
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

func TestRollbackMigrationRetainsReplacement(t *testing.T) {
	target := newObject("target", "build")
	target.SetUID("original")
	replacement := newObject("target", "build")
	replacement.SetUID("replacement")
	targetClient := &uidPreconditionClient{Client: imageBuildClient(t, replacement)}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	sourceErr := apierrorsk8s.NewForbidden(schema.GroupResource{Resource: "imagebuilds"}, "build", errors.New("delete denied"))

	if err := New().rollbackMigration(c, targetClient, target, "c2", sourceErr); err == nil {
		t.Fatal("rollbackMigration(replaced destination) error = nil, want cleanup failure")
	}
	got := newObject("target", "build")
	if err := targetClient.Get(t.Context(), client.ObjectKeyFromObject(replacement), got); err != nil {
		t.Fatalf("Get(replacement) error = %v, want replacement retained", err)
	}
	if got.GetUID() != replacement.GetUID() {
		t.Errorf("Get(replacement) UID = %q, want %q", got.GetUID(), replacement.GetUID())
	}
}

type uidPreconditionClient struct{ client.Client }

func (c *uidPreconditionClient) Delete(ctx context.Context, object client.Object, options ...client.DeleteOption) error {
	preconditions := (&client.DeleteOptions{}).ApplyOptions(options).Preconditions
	if preconditions != nil && preconditions.UID != nil {
		current := newObject(object.GetNamespace(), object.GetName())
		if err := c.Get(ctx, client.ObjectKeyFromObject(object), current); err != nil {
			return err
		}
		if current.GetUID() != *preconditions.UID {
			return apierrorsk8s.NewConflict(schema.GroupResource{Resource: "imagebuilds"}, object.GetName(), errors.New("UID precondition failed"))
		}
	}
	return c.Client.Delete(ctx, object, options...)
}

func TestMigrateCanceledRequestAndUnknownDelete(t *testing.T) {
	for _, tc := range []struct {
		name       string
		deleteErr  error
		wantTarget bool
	}{
		{name: "delete completes after cancellation", wantTarget: true},
		{name: "rejected delete rolls back after cancellation", deleteErr: apierrorsk8s.NewForbidden(schema.GroupResource{Resource: "imagebuilds"}, "build", errors.New("delete denied"))},
		{name: "source changed retains destination", deleteErr: apierrorsk8s.NewConflict(schema.GroupResource{Resource: "imagebuilds"}, "build", errors.New("source changed")), wantTarget: true},
		{name: "unknown delete outcome retains destination", deleteErr: context.DeadlineExceeded, wantTarget: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := imageBuild("build", "registry.example.test/team/app")
			source.Object["status"] = map[string]any{"latestImage": "registry.example.test/team/app:release-1"}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			sourceClient := &preconditionClient{Client: imageBuildClient(t, source), deleteErr: tc.deleteErr, onDelete: cancel}
			targetClient := &contextCheckingClient{Client: imageBuildClient(t, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "target"}})}
			targetCluster := &cluster.ClusterClient{}
			targetCluster.SetHealthy(true)
			manager := &testutil.MockClusterManager{
				GetFn:                func(string) (*cluster.ClusterClient, error) { return targetCluster, nil },
				ClientForFn:          func(*cluster.ClusterClient, auth.ClusterCredential) (client.Client, error) { return targetClient, nil },
				IsNamespaceAllowedFn: func(*cluster.ClusterClient, string) bool { return true },
			}
			engine := trackingtest.Engine(t, sourceClient, New().WithClusterManager(manager))
			req := httptest.NewRequest(http.MethodPost, "/api/v1/clusters/c1/namespaces/team-a/imagebuilds/build/migrate", testutil.JSONBody(t, api.MigrateRequest{TargetCluster: "c2", TargetNamespace: "target", DeleteSource: true})).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			engine.Engine.ServeHTTP(httptest.NewRecorder(), req)
			if sourceClient.deleteContextErr != nil {
				t.Errorf("source delete context error = %v, want nil after request cancellation", sourceClient.deleteContextErr)
			}
			err := targetClient.Get(t.Context(), client.ObjectKey{Namespace: "target", Name: "build"}, newObject("target", "build"))
			if tc.wantTarget && err != nil || !tc.wantTarget && !apierrorsk8s.IsNotFound(err) {
				t.Errorf("Get(destination) error = %v, want destination retained = %t", err, tc.wantTarget)
			}
		})
	}
}

type contextCheckingClient struct{ client.Client }

func (c *contextCheckingClient) Delete(ctx context.Context, object client.Object, options ...client.DeleteOption) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.Client.Delete(ctx, object, options...)
}

type preconditionClient struct {
	client.Client
	preconditions        *metav1.Preconditions
	deleteErr            error
	deleteBeforeNotFound bool
	onDelete             func()
	deleteContextErr     error
}

func (c *preconditionClient) Delete(ctx context.Context, object client.Object, options ...client.DeleteOption) error {
	if c.onDelete != nil {
		c.onDelete()
		c.deleteContextErr = ctx.Err()
	}
	deleteOptions := (&client.DeleteOptions{}).ApplyOptions(options)
	c.preconditions = deleteOptions.Preconditions
	if c.deleteBeforeNotFound {
		if err := c.Client.Delete(ctx, object); err != nil {
			return err
		}
		return c.Client.Delete(ctx, object, options...)
	}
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

type conflictRebuildClient struct {
	client.Client
	change     func(*unstructured.Unstructured)
	conflicted bool
}

func (c *conflictRebuildClient) Update(ctx context.Context, obj client.Object, opts ...client.UpdateOption) error {
	if !c.conflicted {
		c.conflicted = true
		current := newObject(obj.GetNamespace(), obj.GetName())
		if err := c.Get(ctx, client.ObjectKeyFromObject(obj), current); err != nil {
			return err
		}
		c.change(current)
		if err := c.Client.Update(ctx, current); err != nil {
			return err
		}
		return apierrorsk8s.NewConflict(schema.GroupResource{Resource: resource}, obj.GetName(), errors.New("concurrent update"))
	}
	return c.Client.Update(ctx, obj, opts...)
}

func TestWriteRebuildRequestForObject(t *testing.T) {
	for _, tc := range []struct {
		name       string
		change     func(*unstructured.Unstructured)
		wantStatus int
		wantTag    string
	}{
		{name: "status update", change: func(obj *unstructured.Unstructured) {
			obj.Object["status"] = map[string]any{"pendingRebuildRequests": []any{}}
		}, wantStatus: http.StatusAccepted, wantTag: "release-1"},
		{name: "another request", change: func(obj *unstructured.Unstructured) {
			obj.SetAnnotations(map[string]string{rebuildRequestAnnotation: "release-2"})
		}, wantStatus: http.StatusConflict, wantTag: "release-2"},
		{name: "queue fills", change: func(obj *unstructured.Unstructured) {
			obj.Object["status"] = map[string]any{"pendingRebuildRequests": make([]any, 100)}
		}, wantStatus: http.StatusConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := imageBuildClient(t, imageBuild("build", "registry.example.test/team/app"))
			k8sClient := &conflictRebuildClient{Client: base, change: tc.change}
			object := newObject("team-a", "build")
			if err := base.Get(t.Context(), client.ObjectKeyFromObject(object), object); err != nil {
				t.Fatal(err)
			}
			response := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(response)
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			New().writeRebuildRequestForObject(c, k8sClient, object, "release-1")
			if response.Code != tc.wantStatus {
				t.Fatalf("rebuild status = %d, want %d", response.Code, tc.wantStatus)
			}
			stored := newObject("team-a", "build")
			if err := base.Get(t.Context(), client.ObjectKeyFromObject(stored), stored); err != nil {
				t.Fatal(err)
			}
			if got := stored.GetAnnotations()[rebuildRequestAnnotation]; got != tc.wantTag {
				t.Errorf("stored rebuild tag = %q, want %q", got, tc.wantTag)
			}
		})
	}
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
	object := webhookImageBuild()
	engine, k8sClient := imageBuildEngine(t, object, webhookSecret("webhook-secret"))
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

func TestGitWebhookRejectsFullOperatorQueue(t *testing.T) {
	object := webhookImageBuild()
	object.Object["status"] = map[string]any{"pendingRebuildRequests": make([]any, 100)}
	engine, _ := imageBuildEngine(t, object, webhookSecret("webhook-secret"))
	h := New()
	h.RegisterWebhookRoute(engine.Group(""))
	request := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", strings.NewReader(`{"tag":"release-1"}`))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusConflict, response.Code)
}

func TestGitWebhookRejectsBodyOverLimit(t *testing.T) {
	engine, _ := imageBuildEngine(t, webhookImageBuild(), webhookSecret("webhook-secret"))
	h := New()
	h.RegisterWebhookRoute(engine.Group(""))
	body := `{"tag":"release-1"}` + strings.Repeat(" ", 1<<20)
	request := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", strings.NewReader(body))
	request.Header.Set("X-Gitlab-Token", "webhook-secret")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	assert.Equal(t, http.StatusBadRequest, response.Code)
}

func TestGitWebhook(t *testing.T) {
	for _, tc := range []struct {
		name   string
		object *unstructured.Unstructured
		secret *corev1.Secret
		token  string
		want   int
	}{
		{name: "matching token", object: webhookImageBuild(), secret: webhookSecret("team-a-token"), token: "team-a-token", want: http.StatusAccepted},
		{name: "other team token", object: webhookImageBuild(), secret: webhookSecret("team-a-token"), token: "team-b-token", want: http.StatusUnauthorized},
		{name: "missing reference", object: imageBuild("build", "registry.example.test/team/app"), secret: webhookSecret("team-a-token"), token: "team-a-token", want: http.StatusUnauthorized},
		{name: "missing secret", object: webhookImageBuild(), token: "team-a-token", want: http.StatusUnauthorized},
		{name: "empty secret value", object: webhookImageBuild(), secret: webhookSecret(""), want: http.StatusUnauthorized},
		{name: "missing secret key", object: webhookImageBuild(), secret: &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "hook"}}, want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			objects := []client.Object{tc.object}
			if tc.secret != nil {
				objects = append(objects, tc.secret)
			}
			engine, k8sClient := imageBuildEngine(t, objects...)
			New().RegisterWebhookRoute(engine.Group(""))
			request := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", strings.NewReader(`{"tag":"release-1"}`))
			request.Header.Set("X-Gitlab-Token", tc.token)
			response := httptest.NewRecorder()
			engine.ServeHTTP(response, request)
			if response.Code != tc.want {
				t.Fatalf("gitWebhook(%s) status = %d, want %d", tc.name, response.Code, tc.want)
			}
			stored := newObject("team-a", "build")
			require.NoError(t, k8sClient.Get(t.Context(), client.ObjectKeyFromObject(stored), stored))
			if tc.want == http.StatusUnauthorized && stored.GetAnnotations()[rebuildRequestAnnotation] != "" {
				t.Errorf("gitWebhook(%s) wrote a rebuild request", tc.name)
			}
		})
	}
}

func webhookImageBuild() *unstructured.Unstructured {
	object := imageBuild("build", "registry.example.test/team/app")
	object.Object["spec"] = map[string]any{
		"output": map[string]any{"image": "registry.example.test/team/app"},
		"onPush": map[string]any{"webhookSecretRef": map[string]any{"name": "hook", "key": "token"}},
	}
	return object
}

func webhookSecret(token string) *corev1.Secret {
	return &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "team-a", Name: "hook"}, Data: map[string][]byte{"token": []byte(token)}}
}

func imageBuildEngine(t *testing.T, objects ...client.Object) (*gin.Engine, client.Client) {
	t.Helper()
	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	gv := schema.GroupVersion{Group: apiGroup, Version: apiVersion}
	scheme.AddKnownTypeWithName(imageBuildGVK, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(gv.WithKind("ImageBuildList"), &unstructured.UnstructuredList{})
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{gv, corev1.SchemeGroupVersion})
	mapper.Add(imageBuildGVK, meta.RESTScopeNamespace)
	mapper.Add(corev1.SchemeGroupVersion.WithKind("Secret"), meta.RESTScopeNamespace)
	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(objects...).Build()
	return testutil.EngineWithAdminClient(t, k8sClient, k8sClient, cluster.ClusterMeta{}, New()), k8sClient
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
