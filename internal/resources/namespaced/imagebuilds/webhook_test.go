package imagebuilds

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/testutil"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestGitWebhookConfigurationLifecycle(t *testing.T) {
	engine, k8sClient := imageBuildEngine(t)
	path := "/namespaces/team-a/imagebuilds"
	spec := `"source":{"type":"Git","git":{"url":"https://example.test/repo.git"}},"buildFile":{"mode":"Present"},"output":{"image":"registry.example.test/team/app"}`
	created := testutil.ServeHTTP(engine, http.MethodPost, path, strings.NewReader(`{"name":"build","spec":{`+spec+`,"gitWebhook":{"secretName":"hook","secretKey":"token"}}}`))
	if created.Code != http.StatusCreated {
		t.Fatalf("create = %d: %s", created.Code, created.Body.String())
	}
	obj := newObject("team-a", "build")
	if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(obj), obj); err != nil {
		t.Fatal(err)
	}
	if obj.GetAnnotations()[consts.ImageBuildGitWebhookSecretNameAnnotation] != "hook" || obj.GetAnnotations()[consts.ImageBuildGitWebhookSecretKeyAnnotation] != "token" {
		t.Fatalf("annotations = %v", obj.GetAnnotations())
	}
	get := testutil.ServeHTTP(engine, http.MethodGet, path+"/build", nil)
	var response api.Response
	if err := json.Unmarshal(get.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	hook, ok := response.Spec["gitWebhook"].(map[string]any)
	if get.Code != http.StatusOK || !ok || hook["secretName"] != "hook" || hook["secretKey"] != "token" {
		t.Fatalf("get = %d, spec = %v", get.Code, response.Spec)
	}
	updated := testutil.ServeHTTP(engine, http.MethodPut, path+"/build", strings.NewReader(`{"spec":{`+spec+`}}`))
	if updated.Code != http.StatusOK {
		t.Fatalf("update = %d: %s", updated.Code, updated.Body.String())
	}
	if err := k8sClient.Get(t.Context(), client.ObjectKeyFromObject(obj), obj); err != nil {
		t.Fatal(err)
	}
	if _, ok := obj.GetAnnotations()[consts.ImageBuildGitWebhookSecretNameAnnotation]; ok {
		t.Fatalf("webhook not removed: %v", obj.GetAnnotations())
	}
	if _, ok := obj.GetAnnotations()[consts.ImageBuildGitWebhookSecretKeyAnnotation]; ok {
		t.Fatalf("webhook key not removed: %v", obj.GetAnnotations())
	}
}

func TestValidateGitWebhook(t *testing.T) {
	valid := imageBuildSpec{Source: source{Type: "Git", Git: gitSource{URL: "https://example.test/repo.git"}}, BuildFile: buildFile{Mode: "Present"}, Output: output{Image: "registry.example.test/team/app"}}
	for _, tc := range []struct {
		name    string
		webhook *api.GitWebhook
		onPush  *onPush
		rebuild *rebuild
	}{
		{name: "missing name", webhook: &api.GitWebhook{SecretKey: "token"}},
		{name: "missing key", webhook: &api.GitWebhook{SecretName: "hook"}},
		{name: "conflicting trigger", webhook: &api.GitWebhook{SecretName: "hook", SecretKey: "token"}, onPush: &onPush{WebhookSecretName: "operator", WebhookSecretKey: "token"}, rebuild: &rebuild{Mode: "OnPush"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spec := valid
			spec.GitWebhook = tc.webhook
			spec.OnPush = tc.onPush
			spec.Rebuild = tc.rebuild
			if _, err := validate(spec); err == nil {
				t.Fatal("validate accepted invalid webhook configuration")
			}
		})
	}
}

func TestGitWebhookSecretSelectionAndRotation(t *testing.T) {
	build := webhookImageBuild("build", "registry.example.test/team/app")
	secret := webhookTokenSecret()
	foreign := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "other", Name: "webhook"}, Data: map[string][]byte{"token": []byte("foreign")}}
	engine, k8sClient := imageBuildEngine(t, build, secret, foreign)
	New().RegisterWebhookRoute(engine.Group(""))
	send := func(token string) int {
		req := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", strings.NewReader(`{"tag":"release-1"}`))
		req.Header.Set("X-Gitlab-Token", token)
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w.Code
	}
	if got := send("foreign"); got != http.StatusUnauthorized {
		t.Fatalf("foreign namespace token = %d", got)
	}
	secret.Data["token"] = []byte("rotated")
	if err := k8sClient.Update(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	if got := send("webhook-secret"); got != http.StatusUnauthorized {
		t.Fatalf("old token = %d", got)
	}
	if got := send("rotated"); got != http.StatusAccepted {
		t.Fatalf("rotated token = %d", got)
	}
	delete(secret.Data, "token")
	if err := k8sClient.Update(t.Context(), secret); err != nil {
		t.Fatal(err)
	}
	if got := send(""); got != http.StatusUnauthorized {
		t.Fatalf("missing key with empty token = %d", got)
	}
}

type webhookFailingClient struct {
	client.Client
	failSecret bool
}

func (c webhookFailingClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	_, isSecret := obj.(*corev1.Secret)
	_, isBuild := obj.(*unstructured.Unstructured)
	if (c.failSecret && isSecret) || (!c.failSecret && isBuild) {
		return errors.New("read failed")
	}
	return c.Client.Get(ctx, key, obj, opts...)
}
func TestGitWebhookReadFailure(t *testing.T) {
	for _, tc := range []struct {
		name       string
		failSecret bool
	}{{"imagebuild", false}, {"secret", true}} {
		t.Run(tc.name, func(t *testing.T) {
			_, base := imageBuildEngine(t, webhookImageBuild("build", "registry.example.test/team/app"), webhookTokenSecret())
			engine := testutil.EngineWithClient(t, webhookFailingClient{Client: base, failSecret: tc.failSecret}, New())
			New().RegisterWebhookRoute(engine.Group(""))
			req := httptest.NewRequest(http.MethodPost, "/namespaces/team-a/imagebuilds/build/git-webhook", strings.NewReader(`{"tag":"release-1"}`))
			req.Header.Set("X-Gitlab-Token", "webhook-secret")
			w := httptest.NewRecorder()
			engine.ServeHTTP(w, req)
			if w.Code != http.StatusInternalServerError {
				t.Fatalf("read failure = %d, want 500", w.Code)
			}
		})
	}
}
