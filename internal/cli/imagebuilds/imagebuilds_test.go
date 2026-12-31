package imagebuilds

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/spf13/cobra"
)

func TestLifecycle(t *testing.T) {
	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing authorization")
		}
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method == http.MethodPost || r.Method == http.MethodPut { //nolint:nestif
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			if strings.HasSuffix(r.URL.Path, "/rebuild") {
				if body["tag"] != "release-1" {
					t.Errorf("tag = %v", body["tag"])
				}
				_, _ = w.Write([]byte(`{"accepted":true,"tag":"release-1"}`))
				return
			}
			if _, ok := body["status"]; ok {
				t.Error("status sent as intent")
			}
			spec, ok := body["spec"].(map[string]any)
			if !ok {
				t.Error("missing spec")
				return
			}
			if _, ok := spec["onPush"]; ok {
				t.Error("omitted onPush was sent")
			}
		}
		if r.Method == http.MethodDelete {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		_, _ = w.Write([]byte(`{"name":"app","namespace":"team","spec":{"source":{"git":{"url":"https://example.org/repo"}},"output":{"image":"registry/app"}},"status":{"conditions":[{"type":"Ready","status":"False"}],"future":{"value":7}},"warnings":[{"message":"warning"}]}`))
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "intent.yaml")
	if err := os.WriteFile(file, []byte("spec:\n  source:\n    type: Git\n    git:\n      url: https://example.org/repo\n  buildFile:\n    mode: Present\n  output:\n    image: registry/app\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h := &handler{state: &root.State{Client: client.New(srv.URL, "token", false), Cluster: "cluster", Namespace: "team"}}
	run := func(register func(*cobra.Command), args ...string) string {
		t.Helper()
		p := &cobra.Command{Use: "verb", SilenceErrors: true, SilenceUsage: true}
		register(p)
		var out bytes.Buffer
		p.SetOut(&out)
		p.SetArgs(args)
		if err := p.Execute(); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	run(h.RegisterCreateCommand, "imagebuilds", "app", "-f", file)
	run(h.RegisterUpdateCommand, "imagebuilds", "app", "-f", file)
	got := run(h.RegisterGetCommand, "imagebuilds", "app")
	if !strings.Contains(got, "Ready=False") || !strings.Contains(got, "registry/app") {
		t.Errorf("summary = %q", got)
	}
	h.state.OutputFmt = "json"
	got = run(h.RegisterGetCommand, "imagebuilds", "app")
	if !strings.Contains(got, `"future"`) || !strings.Contains(got, `"warnings"`) {
		t.Errorf("structured response = %q", got)
	}
	got = run(h.RegisterRebuildCommand, "imagebuilds", "app", "--tag", "release-1")
	if !strings.Contains(got, `"accepted": true`) {
		t.Errorf("rebuild = %q", got)
	}
	run(h.RegisterDeleteCommand, "imagebuilds", "app")
	want := []string{"POST /api/v1/clusters/cluster/namespaces/team/imagebuilds", "PUT /api/v1/clusters/cluster/namespaces/team/imagebuilds/app", "GET /api/v1/clusters/cluster/namespaces/team/imagebuilds/app", "GET /api/v1/clusters/cluster/namespaces/team/imagebuilds/app", "POST /api/v1/clusters/cluster/namespaces/team/imagebuilds/app/rebuild", "DELETE /api/v1/clusters/cluster/namespaces/team/imagebuilds/app"}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests = %v, want %v", requests, want)
	}
}

func TestCreateRejectsUnknownIntentFields(t *testing.T) {
	for _, tc := range []struct{ name, field string }{
		{name: "spec", field: "  unknown: value\n"},
		{name: "nested source", field: "  source:\n    contextDirr: app\n"},
		{name: "native onPush", field: "  onPush: {}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "intent.yaml")
			if err := os.WriteFile(file, []byte("spec:\n"+tc.field), 0600); err != nil {
				t.Fatal(err)
			}
			h := &handler{state: &root.State{Client: client.New("http://127.0.0.1:1", "", false), Cluster: "cluster", Namespace: "team"}}
			cmd := &cobra.Command{Use: "create", SilenceErrors: true, SilenceUsage: true}
			h.RegisterCreateCommand(cmd)
			cmd.SetArgs([]string{"imagebuilds", "app", "-f", file})
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "unknown field") {
				t.Fatalf("expected unknown field error, got %v", err)
			}
		})
	}
}

func TestListCommand(t *testing.T) {
	var method, path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		_, _ = w.Write([]byte(`{"items":[{"name":"first","spec":{"output":{"image":"registry/first"}}},{"name":"second","spec":{"output":{"image":"registry/second"}}}],"total":2}`))
	}))
	defer srv.Close()
	h := &handler{state: &root.State{Client: client.New(srv.URL, "", false), Cluster: "cluster", Namespace: "team"}}
	p := &cobra.Command{Use: "verb", SilenceErrors: true, SilenceUsage: true}
	h.RegisterGetCommand(p)
	var out bytes.Buffer
	p.SetOut(&out)
	p.SetArgs([]string{"imagebuilds"})
	if err := p.Execute(); err != nil {
		t.Fatal(err)
	}
	if method != http.MethodGet || path != "/api/v1/clusters/cluster/namespaces/team/imagebuilds" {
		t.Fatalf("request = %s %s, want GET imagebuild collection", method, path)
	}
	for _, want := range []string{"first", "second", "registry/first", "registry/second"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("list output %q does not contain %q", out.String(), want)
		}
	}
}

func TestListAllNamespacesCommand(t *testing.T) {
	for _, tc := range []struct {
		name      string
		namespace string
		args      []string
	}{
		{name: "all-namespaces flag", namespace: "team", args: []string{"imagebuilds", "-A"}},
		{name: "no namespace", args: []string{"imagebuilds"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var method, path string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				method, path = r.Method, r.URL.Path
				_, _ = w.Write([]byte(`{"items":[{"name":"first","namespace":"team-a","spec":{}},{"name":"second","namespace":"team-b","spec":{}}],"total":2}`))
			}))
			defer srv.Close()
			h := &handler{state: &root.State{Client: client.New(srv.URL, "", false), Cluster: "cluster", Namespace: tc.namespace}}
			p := &cobra.Command{Use: "verb", SilenceErrors: true, SilenceUsage: true}
			h.RegisterGetCommand(p)
			var out bytes.Buffer
			p.SetOut(&out)
			p.SetArgs(tc.args)
			if err := p.Execute(); err != nil {
				t.Fatal(err)
			}
			if method != http.MethodGet || path != "/api/v1/clusters/cluster/imagebuilds" {
				t.Fatalf("request = %s %s, want GET of the cluster-wide ImageBuild list", method, path)
			}
			for _, want := range []string{"NAMESPACE", "team-a", "team-b", "first", "second"} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("list output %q does not contain %q", out.String(), want)
				}
			}
		})
	}
}

func TestAllNamespacesRejectsName(t *testing.T) {
	h := &handler{state: &root.State{Client: client.New("http://unused.invalid", "", false), Cluster: "cluster", Namespace: "team"}}
	p := &cobra.Command{Use: "verb", SilenceErrors: true, SilenceUsage: true}
	h.RegisterGetCommand(p)
	p.SetArgs([]string{"imagebuilds", "build", "-A"})
	if err := p.Execute(); err == nil || !strings.Contains(err.Error(), "--all-namespaces") {
		t.Fatalf("Execute() error = %v, want --all-namespaces rejection", err)
	}
}

func TestRootMountsRebuildCommand(t *testing.T) {
	state := &root.State{}
	registry := resource.NewRegistry()
	registry.Register(New(state))
	cmd := root.New(state, registry)
	if _, _, err := cmd.Find([]string{"rebuild", "imagebuilds", "app"}); err != nil {
		t.Fatalf("rebuild imagebuilds command not mounted: %v", err)
	}
}

func TestIntentRejectsStatus(t *testing.T) {
	file := filepath.Join(t.TempDir(), "intent.yaml")
	if err := os.WriteFile(file, []byte("status: {secret: value}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h := &handler{state: &root.State{Client: client.New("http://127.0.0.1:1", "", false), Cluster: "c", Namespace: "n"}}
	p := &cobra.Command{Use: "verb", SilenceErrors: true, SilenceUsage: true}
	h.RegisterCreateCommand(p)
	p.SetArgs([]string{"imagebuilds", "app", "-f", file})
	if err := p.Execute(); err == nil || !strings.Contains(err.Error(), "status") {
		t.Errorf("unexpected error: %v", err)
	}
}

func TestIntentRejectsMismatchedName(t *testing.T) {
	file := filepath.Join(t.TempDir(), "intent.yaml")
	if err := os.WriteFile(file, []byte("name: other\nspec: {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	h := &handler{state: &root.State{Client: client.New("http://127.0.0.1:1", "", false), Cluster: "c", Namespace: "n"}}
	p := &cobra.Command{Use: "verb", SilenceErrors: true, SilenceUsage: true}
	h.RegisterCreateCommand(p)
	p.SetArgs([]string{"imagebuilds", "app", "-f", file})
	if err := p.Execute(); err == nil || !strings.Contains(err.Error(), "file name does not match argument") {
		t.Fatalf("error = %v, want mismatched file name", err)
	}
}

func TestBackendError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "conflict", http.StatusConflict) }))
	defer srv.Close()
	h := &handler{state: &root.State{Client: client.New(srv.URL, "", false), Cluster: "c", Namespace: "n"}}
	p := &cobra.Command{Use: "verb", SilenceErrors: true, SilenceUsage: true}
	h.RegisterRebuildCommand(p)
	p.SetArgs([]string{"imagebuilds", "app", "--tag", "tag"})
	if err := p.Execute(); err == nil || !strings.Contains(err.Error(), "409") {
		t.Errorf("error = %v, want conflict", err)
	}
}
