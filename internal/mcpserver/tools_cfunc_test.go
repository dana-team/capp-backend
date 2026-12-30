package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCfuncTools(t *testing.T) {
	const (
		base      = "/api/v1/clusters/c1/namespaces/ns1/cfunc"
		pool      = `{"name":"py","namespace":"ns1","flavor":"python","size":"small","poolSize":3,"image":"i","version":3,"terminationGracePeriodSeconds":0,"status":{"conditions":[]}}`
		function  = `{"name":"hello","namespace":"ns1","pool":"py","source":{"url":"https://git/repo"},"timeoutSeconds":60,"triggers":[],"build":{"status":"succeeded"},"status":{"conditions":[]}}`
		names     = `{"items":["a"],"total":1}`
		invokeURI = "POST " + base + "/functions/hello/test"
	)
	answers := map[string]string{
		"GET /api/v1/cfunc/flavors":                     names,
		"GET /api/v1/cfunc/sizes":                       names,
		"GET /api/v1/clusters/c1/cfunc/pools":           `{"items":[` + pool + `],"total":1}`,
		"GET " + base + "/pools":                        `{"items":[],"total":0}`,
		"GET " + base + "/pools/py":                     pool,
		"POST " + base + "/pools":                       pool,
		"PUT " + base + "/pools/py":                     pool,
		"DELETE " + base + "/pools/py":                  "",
		"GET " + base + "/functions":                    `{"items":[` + function + `],"total":1}`,
		"GET " + base + "/functions/hello":              function,
		"POST " + base + "/functions":                   function,
		"PUT " + base + "/functions/hello":              function,
		"DELETE " + base + "/functions/hello":           "",
		invokeURI:                                       `{"url":"u","method":"POST","statusCode":500,"body":"boom","durationMs":1}`,
		"GET " + base + "/functions/hello/logs":         `{"pods":[{"pod":"p","lines":["one"]}]}`,
		"GET " + base + "/functions/hello/logs?lines=5": `{"pods":[]}`,
	}
	var last string
	var body map[string]any
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		last, body = r.Method+" "+r.URL.RequestURI(), nil
		if r.ContentLength > 0 {
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		}
		answer, ok := answers[last]
		switch {
		case !ok:
			t.Errorf("unexpected request %s", last)
			w.WriteHeader(http.StatusNotFound)
		case answer == "":
			w.WriteHeader(http.StatusNoContent)
		default:
			_, _ = w.Write([]byte(answer))
		}
	}))
	t.Cleanup(backend.Close)
	session := connectTools(t, backend.URL, PoolToolSet{}, FunctionToolSet{})

	target := func(extra map[string]any) map[string]any {
		args := map[string]any{"cluster": "c1", "namespace": "ns1"}
		for k, v := range extra {
			args[k] = v
		}
		return args
	}
	poolBody := map[string]any{"name": "py", "flavor": "python", "poolSize": float64(0)}
	functionBody := map[string]any{"name": "hello", "pool": "py", "source": map[string]any{"url": "https://git/repo"},
		"triggers":      []any{map[string]any{"name": "web", "type": "http", "methods": []any{"POST"}}},
		"secretVolumes": []any{map[string]any{"name": "", "secretName": "db", "mountPath": ""}}}
	invokeBody := map[string]any{"method": "POST", "body": `{"a":1}`, "headers": map[string]any{"Content-Type": "application/json"}}

	for _, tc := range []struct {
		tool     string
		args     map[string]any
		request  string
		body     map[string]any
		contains string
	}{
		{"cfunc_flavors", nil, "GET /api/v1/cfunc/flavors", nil, `"a"`},
		{"cfunc_sizes", nil, "GET /api/v1/cfunc/sizes", nil, `"a"`},
		{"pool_list", map[string]any{"cluster": "c1"}, "GET /api/v1/clusters/c1/cfunc/pools", nil, `"python"`},
		{"pool_list", target(nil), "GET " + base + "/pools", nil, `"total":0`},
		{"pool_get", target(map[string]any{"name": "py"}), "GET " + base + "/pools/py", nil, `"python"`},
		{"pool_create", target(poolBody), "POST " + base + "/pools", poolBody, `"python"`},
		{"pool_update", target(poolBody), "PUT " + base + "/pools/py", poolBody, `"python"`},
		{"pool_delete", target(map[string]any{"name": "py"}), "DELETE " + base + "/pools/py", nil, `"deleted":true`},
		{"function_list", target(nil), "GET " + base + "/functions", nil, `"hello"`},
		{"function_get", target(map[string]any{"name": "hello"}), "GET " + base + "/functions/hello", nil, `"succeeded"`},
		{"function_create", target(functionBody), "POST " + base + "/functions", functionBody, `"hello"`},
		{"function_update", target(functionBody), "PUT " + base + "/functions/hello", functionBody, `"hello"`},
		{"function_delete", target(map[string]any{"name": "hello"}), "DELETE " + base + "/functions/hello", nil, `"deleted":true`},
		{"function_invoke", target(map[string]any{"name": "hello", "method": "POST", "body": `{"a":1}`, "headers": map[string]any{"Content-Type": "application/json"}}), invokeURI, invokeBody, `"statusCode":500`},
		{"function_logs", target(map[string]any{"name": "hello"}), "GET " + base + "/functions/hello/logs", nil, `"one"`},
		{"function_logs", target(map[string]any{"name": "hello", "lines": 5}), "GET " + base + "/functions/hello/logs?lines=5", nil, `"pods":[]`},
	} {
		t.Run(tc.request, func(t *testing.T) {
			result, err := session.CallTool(context.Background(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			require.NoError(t, err)
			raw, err := json.Marshal(result)
			require.NoError(t, err)
			require.False(t, result.IsError, string(raw))
			assert.Equal(t, tc.request, last)
			assert.Equal(t, tc.body, body)
			structured, err := json.Marshal(result.StructuredContent)
			require.NoError(t, err)
			assert.Contains(t, string(structured), tc.contains)
		})
	}
}

func TestCfuncToolsReportBackendErrors(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"CONFLICT","message":"pool py is used by function hello","status":409}}`))
	}))
	t.Cleanup(backend.Close)
	result, err := connectTools(t, backend.URL, PoolToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "pool_delete", Arguments: map[string]any{"cluster": "c1", "namespace": "ns1", "name": "py"},
	})
	require.NoError(t, err)
	require.True(t, result.IsError)
	raw, err := json.Marshal(result.Content)
	require.NoError(t, err)
	assert.Contains(t, string(raw), "is used by function hello")
}
