package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestImageBuildToolSet(t *testing.T) {
	const base = "/api/v1/clusters/cluster/namespaces/ns/imagebuilds"
	var method, path string
	var body map[string]any
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("Authorization = %q, want caller token", got)
		}
		body = nil
		if r.Method == http.MethodPost || r.Method == http.MethodPut {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode request: %v", err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case (r.URL.Path == base || r.URL.Path == "/api/v1/clusters/cluster/imagebuilds") && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"items":[{"name":"build","namespace":"ns","spec":{},"status":{"phase":"Failed","lastSuccessfulImage":"image:old"}}],"total":1}`))
		case r.URL.Path == base+"/build/rebuild":
			_, _ = w.Write([]byte(`{"accepted":true}`))
		default:
			_, _ = w.Write([]byte(`{"name":"build","namespace":"ns","spec":{},"status":{"phase":"Failed","lastSuccessfulImage":"image:old","partial":{"unknown":true}},"warnings":[{"message":"warning"}]}`))
		}
	}))
	t.Cleanup(backend.Close)
	session := connectTools(t, backend.URL, ImageBuildToolSet{})
	intent := imagebuilds.Request{Name: "build", Spec: imagebuilds.Spec{Source: imagebuilds.Source{Type: "Git", Git: imagebuilds.GitSource{URL: "https://example.com/repo", CloneSecret: "git-secret"}}, BuildFile: imagebuilds.BuildFile{Mode: "Dockerfile"}, Output: imagebuilds.Output{Image: "registry/repo", PushSecret: "push-secret"}}}
	encoded, err := json.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	var wantBody map[string]any
	if err := json.Unmarshal(encoded, &wantBody); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		tool, method, path string
		args               map[string]any
		body               map[string]any
	}{
		{"imagebuild_list", "GET", base, map[string]any{"cluster": "cluster", "namespace": "ns"}, nil},
		{"imagebuild_list", "GET", "/api/v1/clusters/cluster/imagebuilds", map[string]any{"cluster": "cluster"}, nil},
		{"imagebuild_get", "GET", base + "/build", map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build"}, nil},
		{"imagebuild_create", "POST", base, map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build", "spec": intent.Spec}, wantBody},
		{"imagebuild_update", "PUT", base + "/build", map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build", "spec": intent.Spec}, wantBody},
		{"imagebuild_rebuild", "POST", base + "/build/rebuild", map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build", "tag": "v1"}, map[string]any{"tag": "v1"}},
		{"imagebuild_migrate", "POST", base + "/build/migrate", map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build", "targetCluster": "c2", "targetNamespace": "ns2", "deleteSource": true}, map[string]any{"targetCluster": "c2", "targetNamespace": "ns2", "deleteSource": true}},
		{"imagebuild_delete", "DELETE", base + "/build", map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build"}, nil},
	} {
		t.Run(tc.tool, func(t *testing.T) {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil || result.IsError {
				t.Fatalf("CallTool(%s) = %v, %v", tc.tool, result, err)
			}
			if method != tc.method || path != tc.path || !reflect.DeepEqual(body, tc.body) {
				t.Errorf("CallTool(%s) request = %s %s %v, want %s %s %v", tc.tool, method, path, body, tc.method, tc.path, tc.body)
			}
			if tc.tool == "imagebuild_get" {
				raw, err := json.Marshal(result.StructuredContent)
				if err != nil {
					t.Fatal(err)
				}
				var response imagebuilds.Response
				if err := json.Unmarshal(raw, &response); err != nil {
					t.Fatal(err)
				}
				if response.Status["phase"] != "Failed" || response.Status["lastSuccessfulImage"] != "image:old" || response.Status["partial"] == nil || len(response.Warnings) != 1 {
					t.Errorf("CallTool(%s) response = %s, want complete observations and warnings", tc.tool, raw)
				}
			}
		})
	}
}

func TestImageBuildToolSetErrors(t *testing.T) {
	calls := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; http.Error(w, "denied", http.StatusForbidden) }))
	t.Cleanup(backend.Close)
	session := connectTools(t, backend.URL, ImageBuildToolSet{})
	for _, name := range []string{"imagebuild_list", "imagebuild_get", "imagebuild_create", "imagebuild_update", "imagebuild_rebuild", "imagebuild_delete"} {
		args := map[string]any{"cluster": "cluster", "namespace": "ns"}
		if name != "imagebuild_list" {
			args["name"] = "build"
		}
		if name == "imagebuild_rebuild" {
			args["tag"] = "v1"
		}
		if name == "imagebuild_create" || name == "imagebuild_update" {
			args["spec"] = imagebuilds.Spec{}
		}
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err == nil && !result.IsError {
			t.Errorf("CallTool(%s) = success, want backend error", name)
		}
	}
	if calls != 6 {
		t.Errorf("backend calls = %d, want 6", calls)
	}
}

func TestImageBuildToolsRegistration(t *testing.T) {
	want := []string{
		"imagebuild_create", "imagebuild_delete", "imagebuild_get",
		"imagebuild_list", "imagebuild_migrate", "imagebuild_rebuild", "imagebuild_update",
	}

	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}})
	var got []string
	for tool, err := range session.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(tool.Name, "imagebuild_") {
			got = append(got, tool.Name)
		}
	}
	sort.Strings(got)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("registered ImageBuild tools = %v, want %v", got, want)
	}

	disabled := connectServer(t, Config{
		Backend: Backend{BaseURL: "http://unused"},
		Enabled: map[string]bool{"imagebuilds": false},
	})
	for tool, err := range disabled.Tools(context.Background(), nil) {
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(tool.Name, "imagebuild_") {
			t.Errorf("tool %q registered while imagebuilds is disabled", tool.Name)
		}
	}
}

func TestImageBuildUpdateDrift(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/api/v1/clusters/cluster/namespaces/ns/imagebuilds/build" || r.URL.RawQuery != "generation=0&liveVersion=abc&onDrift=revert" {
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.RequestURI())
		}
		_, _ = w.Write([]byte(`{"name":"build","namespace":"ns","spec":{}}`))
	}))
	t.Cleanup(backend.Close)
	result, err := connectTools(t, backend.URL, ImageBuildToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "imagebuild_update", Arguments: map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build", "spec": imagebuilds.Spec{}, "onDrift": "revert", "generation": 0, "liveVersion": "abc"},
	})
	if err != nil || result.IsError {
		t.Fatalf("imagebuild_update = %v, %v", result, err)
	}
}

func TestImageBuildDeleteWarnings(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"warnings":[{"code":"TRACKING_FAILED","message":"cleanup failed"}]}`))
	}))
	t.Cleanup(backend.Close)
	result, err := connectTools(t, backend.URL, ImageBuildToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "imagebuild_delete", Arguments: map[string]any{"cluster": "cluster", "namespace": "ns", "name": "build"},
	})
	if err != nil || result.IsError {
		t.Fatalf("imagebuild_delete = %v, %v", result, err)
	}
	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out imageBuildDeleteOutput
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if !out.Deleted || len(out.Warnings) != 1 || out.Warnings[0].Code != "TRACKING_FAILED" || out.Warnings[0].Message != "cleanup failed" {
		t.Fatalf("imagebuild_delete output = %s, want deletion and warning", raw)
	}
}
