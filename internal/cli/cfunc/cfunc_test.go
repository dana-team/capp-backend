package cfunc

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
)

const (
	poolsPath     = "/api/v1/clusters/c1/namespaces/ns1/cfunc/pools"
	functionsPath = "/api/v1/clusters/c1/namespaces/ns1/cfunc/functions"
)

type request struct {
	line string
	body map[string]any
}

// harness runs cappctl against a server that answers each "METHOD URI" from
// answers and fails the test on any other request.
type harness struct {
	t        *testing.T
	answers  map[string]any
	requests []request
	stdin    string
	stderr   string
}

func (h *harness) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	got := request{line: r.Method + " " + r.URL.RequestURI()}
	if r.ContentLength > 0 {
		assert.NoError(h.t, json.NewDecoder(r.Body).Decode(&got.body))
	}
	h.requests = append(h.requests, got)
	answer, ok := h.answers[got.line]
	if !ok {
		h.t.Errorf("unexpected request %s", got.line)
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if answer == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	assert.NoError(h.t, json.NewEncoder(w).Encode(answer))
}

func (h *harness) lines() []string {
	lines := make([]string, 0, len(h.requests))
	for _, r := range h.requests {
		lines = append(lines, r.line)
	}
	return lines
}

func (h *harness) run(args ...string) (string, error) {
	h.t.Helper()
	server := httptest.NewServer(h)
	defer server.Close()
	h.t.Setenv("CAPP_SERVER", server.URL)
	h.t.Setenv("CAPP_TOKEN", "token")
	h.t.Setenv("CAPP_CLUSTER", "c1")

	state := &root.State{}
	registry := resource.NewRegistry()
	registry.Register(NewPools(state))
	registry.Register(NewFunctions(state))
	registry.Register(NewFlavors(state))
	registry.Register(NewPoolSizes(state))
	cmd := root.New(state, registry)
	var out, errOut bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetIn(strings.NewReader(h.stdin))
	cmd.SilenceErrors = true
	cmd.SetArgs(append([]string{"--config", filepath.Join(h.t.TempDir(), "config.yaml")}, args...))
	err := cmd.Execute()
	h.stderr = errOut.String()
	return out.String(), err
}

func write(t *testing.T, content string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "input")
	require.NoError(t, os.WriteFile(file, []byte(content), 0o600))
	return file
}

func pool(name, namespace string) api.PoolResponse {
	return api.PoolResponse{Name: name, Namespace: namespace, Flavor: "python", Size: "small", PoolSize: 3, Image: "python-env",
		Status: api.PoolStatusResponse{Conditions: []api.Condition{{Type: "Ready", Status: "True"}}}}
}

func function() api.FunctionResponse {
	return api.FunctionResponse{Name: "hello", Namespace: "ns1", Pool: "py", TimeoutSeconds: 60,
		Source:   api.FunctionSource{URL: "https://git/repo", Commit: "0123456789abcdef"},
		Triggers: []api.FunctionTrigger{{Name: "web", Type: api.TriggerTypeHTTP}, {Name: "nightly", Type: api.TriggerTypeCron}},
		Build:    api.FunctionBuild{Status: "succeeded"}}
}

func TestGetPools(t *testing.T) {
	list := api.PoolListResponse{Items: []api.PoolResponse{pool("py", "ns1"), pool("js", "ns2")}, Total: 2}
	for name, tc := range map[string]struct {
		args []string
		line string
	}{
		"namespace":      {[]string{"get", "pools", "--namespace", "ns1"}, "GET " + poolsPath},
		"no namespace":   {[]string{"get", "pools"}, "GET /api/v1/clusters/c1/cfunc/pools"},
		"all namespaces": {[]string{"get", "pools", "--namespace", "ns1", "-A"}, "GET /api/v1/clusters/c1/cfunc/pools"},
	} {
		t.Run(name, func(t *testing.T) {
			h := &harness{t: t, answers: map[string]any{tc.line: list}}
			out, err := h.run(tc.args...)
			require.NoError(t, err)
			assert.Equal(t, []string{tc.line}, h.lines())
			for _, want := range []string{"py", "js", "ns2", "python", "small", "Ready=True"} {
				assert.Contains(t, out, want)
			}
		})
	}
}

func TestGetOneFunction(t *testing.T) {
	h := &harness{t: t, answers: map[string]any{"GET " + functionsPath + "/hello": function()}}
	out, err := h.run("get", "functions", "hello", "--namespace", "ns1")
	require.NoError(t, err)
	assert.Contains(t, out, "web(http), nightly(cron)")
	assert.Contains(t, out, "succeeded")
	assert.Contains(t, out, "01234567 ")

	out, err = h.run("get", "fn", "hello", "--namespace", "ns1", "-o", "json")
	require.NoError(t, err)
	var got api.FunctionResponse
	require.NoError(t, json.Unmarshal([]byte(out), &got))
	assert.Equal(t, function(), got)

	_, err = h.run("get", "functions", "hello", "--namespace", "ns1", "-A")
	require.ErrorContains(t, err, "--all-namespaces")
}

func TestWritePoolFromFile(t *testing.T) {
	file := write(t, "flavor: python\npoolSize: 0\nenv:\n  - name: A\n    value: b\n")
	want := map[string]any{"name": "py", "flavor": "python", "poolSize": float64(0), "env": []any{map[string]any{"name": "A", "value": "b"}}}
	for verb, line := range map[string]string{"create": "POST " + poolsPath, "update": "PUT " + poolsPath + "/py"} {
		h := &harness{t: t, answers: map[string]any{line: pool("py", "ns1")}}
		out, err := h.run(verb, "pools", "py", "--namespace", "ns1", "-f", file)
		require.NoError(t, err)
		assert.Equal(t, []request{{line, want}}, h.requests)
		assert.Contains(t, out, "py")
	}
}

func TestCreateFunctionFromStdin(t *testing.T) {
	line := "POST " + functionsPath
	h := &harness{t: t, answers: map[string]any{line: function()},
		stdin: `{"name":"hello","pool":"py","source":{"url":"https://git/repo"},"triggers":[{"name":"web","type":"http","methods":["GET","POST"]}],"secretVolumes":[{"secretName":"db"}]}`}
	_, err := h.run("create", "functions", "hello", "--namespace", "ns1", "-f", "-")
	require.NoError(t, err)
	require.Len(t, h.requests, 1)
	assert.Equal(t, "py", h.requests[0].body["pool"])
	assert.Equal(t, []any{map[string]any{"name": "", "secretName": "db", "mountPath": ""}}, h.requests[0].body["secretVolumes"])
}

func TestWriteRefusesBadFileBeforeAnyRequest(t *testing.T) {
	for want, content := range map[string]string{
		"does not match argument": "name: other\nflavor: python\n",
		"flavour":                 "flavour: python\n",
	} {
		h := &harness{t: t}
		_, err := h.run("create", "pools", "py", "--namespace", "ns1", "-f", write(t, content))
		require.ErrorContains(t, err, want)
		assert.Empty(t, h.requests)
	}
}

func TestDeleteAsksFirst(t *testing.T) {
	line := "DELETE " + poolsPath + "/py"
	h := &harness{t: t, stdin: "n\n", answers: map[string]any{line: nil}}
	out, err := h.run("delete", "pools", "py", "--namespace", "ns1")
	require.NoError(t, err)
	assert.Contains(t, out, "Aborted.")
	assert.Empty(t, h.requests)

	out, err = h.run("delete", "pools", "py", "--namespace", "ns1", "-y")
	require.NoError(t, err)
	assert.Equal(t, []string{line}, h.lines())
	assert.Contains(t, out, `Pool "py" deleted.`)
}

func TestNamespaceIsRequired(t *testing.T) {
	for _, args := range [][]string{
		{"get", "pools", "py"}, {"delete", "functions", "hello", "-y"}, {"invoke", "functions", "hello"}, {"logs", "functions", "hello"},
	} {
		h := &harness{t: t}
		_, err := h.run(args...)
		require.ErrorContains(t, err, "--namespace is required", args)
	}
}

func TestInvoke(t *testing.T) {
	testLine := "POST " + functionsPath + "/hello/test"
	answers := map[string]any{
		"GET " + functionsPath + "/hello": function(),
		testLine: api.FunctionTestResponse{URL: "https://router/ns1/hello", Method: "PUT", StatusCode: 500,
			Headers: map[string]string{"X-Two": "2", "X-One": "1"}, Body: "boom", DurationMs: 12, Truncated: true},
	}
	bodyFile := write(t, `{"a": 1}`)
	for name, tc := range map[string]struct {
		args  []string
		stdin string
		want  map[string]any
	}{
		"defaults": {want: map[string]any{}},
		"method, body and headers": {
			args: []string{"-X", "PUT", "-d", "hi", "-H", "Content-Type: text/plain", "-H", "X-Url: http://a:1", "--trigger", "web"},
			want: map[string]any{"method": "PUT", "body": "hi", "trigger": "web", "headers": map[string]any{"Content-Type": "text/plain", "X-Url": "http://a:1"}},
		},
		"body from file":  {args: []string{"--data", "@" + bodyFile}, want: map[string]any{"body": `{"a": 1}`}},
		"body from stdin": {args: []string{"-d", "@-"}, stdin: "line\n", want: map[string]any{"body": "line\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			h := &harness{t: t, answers: answers, stdin: tc.stdin}
			out, err := h.run(append([]string{"invoke", "functions", "hello", "--namespace", "ns1"}, tc.args...)...)
			require.NoError(t, err)
			require.Len(t, h.requests, 2)
			assert.Equal(t, request{testLine, tc.want}, h.requests[1])
			assert.Equal(t, "boom", out, "stdout carries only the body")
			assert.Contains(t, h.stderr, "PUT https://router/ns1/hello: 500 (12 ms)")
			assert.Contains(t, h.stderr, "the body was cut")
			assert.NotContains(t, h.stderr, "X-One")
		})
	}

	h := &harness{t: t, answers: answers}
	_, err := h.run("invoke", "functions", "hello", "--namespace", "ns1", "-o", "wide")
	require.NoError(t, err)
	assert.Contains(t, h.stderr, "X-One: 1\nX-Two: 2\n")

	out, err := h.run("invoke", "functions", "hello", "--namespace", "ns1", "-o", "json")
	require.NoError(t, err)
	assert.Contains(t, out, `"statusCode": 500`)
}

func TestInvokeRefusesBadInputBeforeAnyRequest(t *testing.T) {
	for want, args := range map[string][]string{
		"invalid --header":         {"-H", "no-colon"},
		"must be UTF-8":            {"-d", "@" + write(t, "\xff\xfe")},
		"reading the request body": {"-d", "@/does/not/exist"},
	} {
		h := &harness{t: t}
		_, err := h.run(append([]string{"invoke", "functions", "hello", "--namespace", "ns1"}, args...)...)
		require.ErrorContains(t, err, want)
		assert.Empty(t, h.requests)
	}
}

func TestLogs(t *testing.T) {
	path := "GET " + functionsPath + "/hello/logs"
	h := &harness{t: t, answers: map[string]any{
		path:               api.FunctionLogsResponse{Pods: []api.FunctionPodLog{{Pod: "pod-b", Lines: []string{"one", "two"}}, {Pod: "pod-a", Lines: []string{}}}},
		path + "?lines=20": api.FunctionLogsResponse{Pods: []api.FunctionPodLog{}},
	}}
	out, err := h.run("logs", "functions", "hello", "--namespace", "ns1")
	require.NoError(t, err)
	assert.Equal(t, "==> pod-b <==\none\ntwo\n\n==> pod-a <==\n", out)

	out, err = h.run("logs", "functions", "hello", "--namespace", "ns1", "--lines", "20")
	require.NoError(t, err)
	assert.Empty(t, out)
	assert.Contains(t, h.stderr, "No pod serves this function now.")

	_, err = h.run("logs", "functions", "hello", "--namespace", "ns1", "--lines", "0")
	require.ErrorContains(t, err, "--lines")
}

func TestFlavorsAndSizes(t *testing.T) {
	for name, path := range map[string]string{"flavors": "/api/v1/cfunc/flavors", "poolsizes": "/api/v1/cfunc/sizes"} {
		h := &harness{t: t, answers: map[string]any{"GET " + path: api.FlavorListResponse{Items: []string{"first", "second"}, Total: 2}}}
		out, err := h.run("get", name)
		require.NoError(t, err)
		assert.Equal(t, "NAME\nfirst\nsecond\n", out)
	}
}
