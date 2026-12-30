package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
)

func TestImageBuilds(t *testing.T) {
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.Path)
		if r.Header.Get("Authorization") != "Bearer token" {
			t.Error("missing bearer token")
		}
		switch r.Method {
		case http.MethodPost, http.MethodPut:
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
				return
			}
			if strings.HasSuffix(r.URL.Path, "/rebuild") {
				if body["tag"] != "v1" {
					t.Errorf("rebuild body = %v", body)
				}
				_, _ = w.Write([]byte(`{"accepted":true,"tag":"v1"}`))
				return
			}
			if _, ok := body["status"]; ok {
				t.Error("status sent in intent")
			}
		case http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/imagebuilds") && r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"items":[{"name":"app","spec":{},"status":{"future":1}}],"total":1}`))
			return
		}
		_, _ = w.Write([]byte(`{"name":"app","spec":{},"status":{"future":1}}`))
	}))
	defer server.Close()
	c := NewImageBuilds(New(server.URL, "token", false), "cluster", "team")
	ctx := context.Background()
	list, err := c.List(ctx)
	if err != nil || len(list.Items) != 1 || list.Items[0].Status["future"] != float64(1) {
		t.Fatalf("List = %v, %v", list, err)
	}
	if _, err = c.Get(ctx, "app"); err != nil {
		t.Fatal(err)
	}
	req := api.Request{Name: "app"}
	if _, err = c.Create(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Update(ctx, "app", "", req); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Rebuild(ctx, "app", "v1"); err != nil {
		t.Fatal(err)
	}
	if err = c.Delete(ctx, "app"); err != nil {
		t.Fatal(err)
	}
	all, err := ListAllImageBuilds(ctx, New(server.URL, "token", false), "cluster")
	if err != nil || len(all.Items) != 1 {
		t.Fatalf("ListAllImageBuilds = %v, %v", all, err)
	}
	base := "/api/v1/clusters/cluster/namespaces/team/imagebuilds"
	want := []string{"GET " + base, "GET " + base + "/app", "POST " + base, "PUT " + base + "/app", "POST " + base + "/app/rebuild", "DELETE " + base + "/app", "GET /api/v1/clusters/cluster/imagebuilds"}
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls = %v, want %v", calls, want)
	}
}
