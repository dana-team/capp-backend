package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/pkg/api/robots"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	robotsPath = "/api/v1/clusters/c1/namespaces/ns1/robots"
	leakToken  = "capp_rbt_abcdefghijklmnopqrstuvwxyz_leak"
)

func sampleRobot(name string) robots.Robot {
	return robots.Robot{
		Name: name, Namespace: "ns1", Cluster: "c1", Role: robots.RoleEditor,
		CreatedBy: "alice", CreatedAt: "2026-12-01T10:00:00Z", ExpiresAt: "2027-03-01T10:00:00Z",
		Description: "github actions deploy",
	}
}

// robotBackend answers the robot routes. Every answer also carries a token,
// as a misbehaving backend might, to prove the tools never pass one on.
func robotBackend(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case robotsPath:
			orphaned := sampleRobot("old")
			orphaned.Orphaned = true
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []robots.RobotWithToken{{Robot: sampleRobot("deployer"), Token: leakToken}, {Robot: orphaned, Token: leakToken}},
				"total": 2,
			})
		case robotsPath + "/deployer":
			_ = json.NewEncoder(w).Encode(robots.RobotWithToken{Robot: sampleRobot("deployer"), Token: leakToken})
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"NOT_FOUND","message":"robot \"nope\" not found","status":404}}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// noToken fails when a tool result mentions a token anywhere.
func noToken(t *testing.T, result *mcp.CallToolResult) {
	t.Helper()
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), leakToken)
	assert.NotContains(t, string(raw), `"token"`)
}

func TestRobotList(t *testing.T) {
	result, err := connectTools(t, robotBackend(t).URL, RobotToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "robot_list", Arguments: map[string]any{"cluster": "c1", "namespace": "ns1"},
	})
	require.NoError(t, err)
	require.False(t, result.IsError, "%v", result.Content)
	noToken(t, result)

	raw, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	var got robots.RobotListResponse
	require.NoError(t, json.Unmarshal(raw, &got))
	require.Len(t, got.Items, 2)
	assert.Equal(t, sampleRobot("deployer"), got.Items[0])
	assert.True(t, got.Items[1].Orphaned)
	assert.Equal(t, 2, got.Total)
}

func TestRobotListEmpty(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":null,"total":0}`))
	}))
	defer backend.Close()

	result, err := connectTools(t, backend.URL, RobotToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "robot_list", Arguments: map[string]any{"cluster": "c1", "namespace": "ns1"},
	})
	require.NoError(t, err)
	require.False(t, result.IsError, "%v", result.Content)
	raw, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	assert.JSONEq(t, `{"items":[],"total":0}`, string(raw))
}

func TestRobotGet(t *testing.T) {
	session := connectTools(t, robotBackend(t).URL, RobotToolSet{})
	result, err := session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "robot_get", Arguments: map[string]any{"cluster": "c1", "namespace": "ns1", "name": "deployer"},
	})
	require.NoError(t, err)
	require.False(t, result.IsError, "%v", result.Content)
	noToken(t, result)

	raw, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	var got robots.Robot
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, sampleRobot("deployer"), got)

	result, err = session.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "robot_get", Arguments: map[string]any{"cluster": "c1", "namespace": "ns1", "name": "nope"},
	})
	require.NoError(t, err)
	assert.True(t, result.IsError)
}

// TestRobotToolsAreReadOnly pins the decision that capp-mcp never creates or
// rotates a robot: both return a token, which would land in the model's
// context and transcript.
func TestRobotToolsAreReadOnly(t *testing.T) {
	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}})
	var names []string
	for tool, err := range session.Tools(context.Background(), nil) {
		require.NoError(t, err)
		if !strings.HasPrefix(tool.Name, "robot") {
			continue
		}
		names = append(names, tool.Name)
		require.NotNil(t, tool.Annotations, tool.Name)
		assert.True(t, tool.Annotations.ReadOnlyHint, "%s must be read-only", tool.Name)
		schema, err := json.Marshal(tool.OutputSchema)
		require.NoError(t, err)
		assert.NotContains(t, string(schema), `"token"`, "%s must not return a token", tool.Name)
	}
	assert.ElementsMatch(t, []string{"robot_list", "robot_get"}, names)
}

func TestRobotToolsCanBeDisabled(t *testing.T) {
	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}, Enabled: map[string]bool{"robots": false}})
	for tool, err := range session.Tools(context.Background(), nil) {
		require.NoError(t, err)
		assert.False(t, strings.HasPrefix(tool.Name, "robot"), "%s registered while robots is disabled", tool.Name)
	}
}
