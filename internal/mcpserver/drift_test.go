package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/pkg/api/drift"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDriftActionTools(t *testing.T) {
	tests := []struct {
		tool, kind, name, path string
	}{
		{"drift_revert", "capp", "web", "/api/v1/clusters/c1/namespaces/ns1/capps/web/drift/revert"},
		{"drift_accept", "configmap", "settings", "/api/v1/clusters/c1/namespaces/ns1/configmaps/settings/drift/accept"},
		{"drift_accept", "secret", "db", "/api/v1/clusters/c1/namespaces/ns1/secrets/db/drift/accept"},
		{"drift_accept", "imagebuild", "build", "/api/v1/clusters/c1/namespaces/ns1/imagebuilds/build/drift/accept"},
		{"drift_revert", "imagebuild", "build", "/api/v1/clusters/c1/namespaces/ns1/imagebuilds/build/drift/revert"},
		{"drift_revert", "namespace", "", "/api/v1/clusters/c1/namespaces/ns1/drift/revert"},
	}
	for _, tt := range tests {
		t.Run(tt.tool+" "+tt.kind, func(t *testing.T) {
			backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, http.MethodPost, r.Method)
				assert.Equal(t, tt.path, r.URL.Path)
				assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
				var body drift.ActionRequest
				assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
				assert.Equal(t, drift.ActionRequest{Generation: 3, LiveVersion: "abc"}, body)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(drift.ActionResponse{Drift: &drift.Drift{State: drift.StateInSync, Generation: 4}})
			}))
			defer backend.Close()

			result, err := connectTools(t, backend.URL, DriftToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
				Name: tt.tool,
				Arguments: map[string]any{
					"cluster": "c1", "namespace": "ns1", "kind": tt.kind, "name": tt.name, "generation": 3, "liveVersion": "abc",
				},
			})
			require.NoError(t, err)
			require.False(t, result.IsError, "%v", result.Content)
			raw, err := json.Marshal(result.StructuredContent)
			require.NoError(t, err)
			var got drift.ActionResponse
			require.NoError(t, json.Unmarshal(raw, &got))
			assert.Equal(t, drift.StateInSync, got.Drift.State)
		})
	}
}

func TestDriftActionToolRejectsBadInput(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("unexpected backend call %s", r.URL.Path)
	}))
	defer backend.Close()
	session := connectTools(t, backend.URL, DriftToolSet{})
	for name, args := range map[string]map[string]any{
		"unknown kind": {"cluster": "c1", "namespace": "ns1", "kind": "pod", "name": "x", "generation": 1},
		"no name":      {"cluster": "c1", "namespace": "ns1", "kind": "capp", "generation": 1},
	} {
		result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: "drift_accept", Arguments: args})
		require.NoError(t, err, name)
		assert.True(t, result.IsError, name)
	}
}

func TestDriftAdoptTool(t *testing.T) {
	want := drift.AdoptResponse{Adopted: []drift.AdoptedItem{{Kind: "Capp", Name: "web"}}, Total: 1}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/api/v1/clusters/c1/namespaces/ns1/drift/adopt", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(want)
	}))
	defer backend.Close()

	result, err := connectTools(t, backend.URL, DriftToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "drift_adopt", Arguments: map[string]any{"cluster": "c1", "namespace": "ns1"},
	})
	require.NoError(t, err)
	require.False(t, result.IsError, "%v", result.Content)
	raw, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	var got drift.AdoptResponse
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, want, got)
}

func TestOnDriftQuery(t *testing.T) {
	generation := int64(0)
	assert.Empty(t, OnDriftInput{LiveVersion: "abc"}.query())
	assert.Equal(t, "?onDrift=accept", OnDriftInput{OnDrift: drift.OnDriftAccept}.query())
	assert.Equal(t, "?generation=0&liveVersion=abc&onDrift=revert",
		OnDriftInput{OnDrift: drift.OnDriftRevert, LiveVersion: "abc", Generation: &generation}.query())
}
