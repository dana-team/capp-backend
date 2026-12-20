package robots

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	apitypes "github.com/dana-team/capp-backend/pkg/api/robots"
)

const (
	listPath  = "/api/v1/clusters/c1/namespaces/ns1/robots"
	testToken = "capp_rbt_abc123_s3cr3t"
)

type harness struct {
	cmd    *cobra.Command
	stdout *bytes.Buffer
	stderr *bytes.Buffer
}

// newHarness wires one verb parent to a test server, as root does. register
// picks the verb (h.RegisterGetCommand and so on).
func newHarness(t *testing.T, serverURL, cluster, namespace, outputFmt string, register func(*handler, *cobra.Command)) harness {
	t.Helper()
	state := &root.State{
		Client:    client.New(serverURL, "test-token", false),
		Cluster:   cluster,
		Namespace: namespace,
		OutputFmt: outputFmt,
	}
	h, ok := New(state).(*handler)
	require.True(t, ok)
	parent := &cobra.Command{Use: "verb", SilenceUsage: true, SilenceErrors: true}
	register(h, parent)

	out, errOut := &bytes.Buffer{}, &bytes.Buffer{}
	parent.SetOut(out)
	parent.SetErr(errOut)
	parent.SetIn(strings.NewReader(""))
	return harness{cmd: parent, stdout: out, stderr: errOut}
}

func get(h *handler, p *cobra.Command)    { h.RegisterGetCommand(p) }
func create(h *handler, p *cobra.Command) { h.RegisterCreateCommand(p) }
func del(h *handler, p *cobra.Command)    { h.RegisterDeleteCommand(p) }
func rotate(h *handler, p *cobra.Command) { h.RegisterRotateCommand(p) }

func sampleRobot(name string) apitypes.Robot {
	return apitypes.Robot{
		Name: name, Namespace: "ns1", Cluster: "c1", Role: apitypes.RoleEditor,
		CreatedBy: "alice", CreatedAt: "2026-12-01T10:00:00Z", ExpiresAt: "2027-03-01T10:00:00Z",
		Description: "github actions deploy",
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v) //nolint:errcheck
}

// failServer fails the test on any request.
func failServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unexpected request")
	}))
	t.Cleanup(srv.Close)
	return srv
}

// ── get ───────────────────────────────────────────────────────────────────────

func TestGetRobots_List(t *testing.T) {
	expired := sampleRobot("old")
	expired.Expired = true
	orphaned := sampleRobot("gone")
	orphaned.Expired, orphaned.Orphaned = true, true

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, listPath, r.URL.Path)
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		writeJSON(w, http.StatusOK, apitypes.RobotListResponse{Items: []apitypes.Robot{sampleRobot("deployer"), expired, orphaned}, Total: 3})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "", get)
	h.cmd.SetArgs([]string{"robots"})
	require.NoError(t, h.cmd.Execute())

	lines := strings.Split(strings.TrimSpace(h.stdout.String()), "\n")
	require.Len(t, lines, 4)
	assert.Equal(t, []string{"NAME", "ROLE", "STATUS", "EXPIRES", "AGE"}, strings.Fields(lines[0]))
	assert.Equal(t, []string{"deployer", "editor", "active", "2027-03-01"}, strings.Fields(lines[1])[:4])
	assert.Equal(t, "expired", strings.Fields(lines[2])[2])
	assert.Equal(t, "orphaned", strings.Fields(lines[3])[2], "orphaned wins over expired")
	assert.NotContains(t, h.stdout.String(), "alice", "created by is a wide column")
}

func TestGetRobots_Wide(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, apitypes.RobotListResponse{Items: []apitypes.Robot{sampleRobot("deployer")}, Total: 1})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "wide", get)
	h.cmd.SetArgs([]string{"robots"})
	require.NoError(t, h.cmd.Execute())
	assert.Contains(t, h.stdout.String(), "CREATED BY")
	assert.Contains(t, h.stdout.String(), "alice")
	assert.Contains(t, h.stdout.String(), "github actions deploy")
}

func TestGetRobots_Single(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, listPath+"/deployer", r.URL.Path)
		writeJSON(w, http.StatusOK, sampleRobot("deployer"))
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "json", get)
	h.cmd.SetArgs([]string{"robots", "deployer"})
	require.NoError(t, h.cmd.Execute())

	var got apitypes.Robot
	require.NoError(t, json.Unmarshal(h.stdout.Bytes(), &got))
	assert.Equal(t, sampleRobot("deployer"), got)
}

func TestGetRobots_YAML(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, apitypes.RobotListResponse{Items: []apitypes.Robot{sampleRobot("deployer")}, Total: 1})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "yaml", get)
	h.cmd.SetArgs([]string{"robots"})
	require.NoError(t, h.cmd.Execute())
	assert.Contains(t, h.stdout.String(), "name: deployer")
	assert.Contains(t, h.stdout.String(), "total: 1")
}

func TestRobots_RequireClusterAndNamespace(t *testing.T) {
	for name, register := range map[string]func(*handler, *cobra.Command){"get": get, "create": create, "delete": del, "rotate": rotate} {
		t.Run(name, func(t *testing.T) {
			srv := failServer(t)
			args := []string{"robots", "deployer", "--role", "editor"}
			switch name {
			case "get":
				args = []string{"robots"}
			case "delete", "rotate":
				args = []string{"robots", "deployer", "-y"}
			}

			h := newHarness(t, srv.URL, "", "ns1", "", register)
			h.cmd.SetArgs(args)
			require.ErrorContains(t, h.cmd.Execute(), "--cluster is required")

			h = newHarness(t, srv.URL, "c1", "", "", register)
			h.cmd.SetArgs(args)
			require.ErrorContains(t, h.cmd.Execute(), "--namespace is required")
		})
	}
}

// ── create ────────────────────────────────────────────────────────────────────

func TestCreateRobot_PrintsOnlyTheTokenOnStdout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, listPath, r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		assert.JSONEq(t, `{"name":"deployer","role":"editor","description":"github actions deploy"}`, string(body),
			"ttlDays is left out so the backend default applies")
		writeJSON(w, http.StatusCreated, apitypes.RobotWithToken{Robot: sampleRobot("deployer"), Token: testToken})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "", create)
	h.cmd.SetArgs([]string{"robots", "deployer", "--role", "editor", "--description", "github actions deploy"})
	require.NoError(t, h.cmd.Execute())

	assert.Equal(t, testToken+"\n", h.stdout.String())
	assert.Contains(t, h.stderr.String(), `Robot "deployer" (editor) created in namespace "ns1" on cluster "c1"`)
	assert.Contains(t, h.stderr.String(), "2027-03-01")
	assert.Contains(t, h.stderr.String(), "only time the token is shown")
	assert.NotContains(t, h.stderr.String(), testToken)
}

func TestCreateRobot_TTLDays(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		assert.JSONEq(t, `{"name":"reader","role":"viewer","ttlDays":30}`, string(body))
		writeJSON(w, http.StatusCreated, apitypes.RobotWithToken{Robot: sampleRobot("reader"), Token: testToken})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "", create)
	h.cmd.SetArgs([]string{"robots", "reader", "--role", "viewer", "--ttl-days", "30"})
	require.NoError(t, h.cmd.Execute())
}

func TestCreateRobot_JSONIncludesToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusCreated, apitypes.RobotWithToken{Robot: sampleRobot("deployer"), Token: testToken})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "json", create)
	h.cmd.SetArgs([]string{"robots", "deployer", "--role", "editor"})
	require.NoError(t, h.cmd.Execute())

	var got apitypes.RobotWithToken
	require.NoError(t, json.Unmarshal(h.stdout.Bytes(), &got))
	assert.Equal(t, testToken, got.Token)
	assert.Equal(t, "deployer", got.Name)
}

func TestCreateRobot_InvalidRole(t *testing.T) {
	h := newHarness(t, failServer(t).URL, "c1", "ns1", "", create)
	h.cmd.SetArgs([]string{"robots", "deployer", "--role", "admin"})
	require.ErrorContains(t, h.cmd.Execute(), `invalid --role "admin"`)
}

func TestCreateRobot_RoleRequired(t *testing.T) {
	h := newHarness(t, failServer(t).URL, "c1", "ns1", "", create)
	h.cmd.SetArgs([]string{"robots", "deployer"})
	require.ErrorContains(t, h.cmd.Execute(), `"role" not set`)
}

func TestCreateRobot_AlreadyExists(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{
			"code": "CONFLICT", "message": `robot "deployer" already exists`, "status": 409,
			"details": map[string]string{"reason": "ALREADY_EXISTS"},
		}})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "", create)
	h.cmd.SetArgs([]string{"robots", "deployer", "--role", "editor"})
	err := h.cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "already exists")
	assert.Empty(t, h.stdout.String(), "no token on a failed create")
}

// ── delete ────────────────────────────────────────────────────────────────────

func TestDeleteRobot(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, http.MethodDelete, r.Method)
		assert.Equal(t, listPath+"/deployer", r.URL.Path)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	t.Run("confirmed", func(t *testing.T) {
		h := newHarness(t, srv.URL, "c1", "ns1", "", del)
		h.cmd.SetIn(strings.NewReader("y\n"))
		h.cmd.SetArgs([]string{"robots", "deployer"})
		require.NoError(t, h.cmd.Execute())
		assert.Contains(t, h.stdout.String(), `Delete robot "deployer" in namespace "ns1" on cluster "c1"?`)
		assert.Contains(t, h.stdout.String(), `Robot "deployer" deleted.`)
		assert.Equal(t, int32(1), calls.Load())
	})

	t.Run("aborted", func(t *testing.T) {
		h := newHarness(t, srv.URL, "c1", "ns1", "", del)
		h.cmd.SetIn(strings.NewReader("n\n"))
		h.cmd.SetArgs([]string{"robots", "deployer"})
		require.NoError(t, h.cmd.Execute())
		assert.Contains(t, h.stdout.String(), "Aborted.")
		assert.Equal(t, int32(1), calls.Load(), "no request after an abort")
	})

	t.Run("yes flag", func(t *testing.T) {
		h := newHarness(t, srv.URL, "c1", "ns1", "", del)
		h.cmd.SetArgs([]string{"robots", "deployer", "-y"})
		require.NoError(t, h.cmd.Execute())
		assert.NotContains(t, h.stdout.String(), "[y/N]")
		assert.Equal(t, int32(2), calls.Load())
	})
}

// ── rotate ────────────────────────────────────────────────────────────────────

func TestRotateRobot_NoBodyKeepsStoredLifetime(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, listPath+"/deployer/rotate", r.URL.Path)
		body, _ := io.ReadAll(r.Body)
		assert.Empty(t, body, "without --ttl-days the backend reuses the stored lifetime")
		writeJSON(w, http.StatusOK, apitypes.RobotWithToken{Robot: sampleRobot("deployer"), Token: testToken})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "", rotate)
	h.cmd.SetIn(strings.NewReader("y\n"))
	h.cmd.SetArgs([]string{"robots", "deployer"})
	require.NoError(t, h.cmd.Execute())

	assert.Equal(t, testToken+"\n", h.stdout.String(), "the prompt goes to stderr so stdout holds only the token")
	assert.Contains(t, h.stderr.String(), `Rotate robot "deployer" in namespace "ns1" on cluster "c1"?`)
	assert.Contains(t, h.stderr.String(), `Robot "deployer" (editor) rotated`)
}

func TestRotateRobot_TTLDays(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		assert.JSONEq(t, `{"ttlDays":7}`, string(body))
		writeJSON(w, http.StatusOK, apitypes.RobotWithToken{Robot: sampleRobot("deployer"), Token: testToken})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "", rotate)
	h.cmd.SetArgs([]string{"robots", "deployer", "--ttl-days", "7", "-y"})
	require.NoError(t, h.cmd.Execute())
	assert.Equal(t, testToken+"\n", h.stdout.String())
	assert.NotContains(t, h.stderr.String(), "[y/N]")
}

func TestRotateRobot_Aborted(t *testing.T) {
	h := newHarness(t, failServer(t).URL, "c1", "ns1", "", rotate)
	h.cmd.SetIn(strings.NewReader("\n"))
	h.cmd.SetArgs([]string{"robots", "deployer"})
	require.NoError(t, h.cmd.Execute())
	assert.Empty(t, h.stdout.String())
	assert.Contains(t, h.stderr.String(), "Aborted.")
}

func TestRotateRobot_Orphaned(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": map[string]any{
			"code": "CONFLICT", "message": `robot "deployer" belongs to a namespace that was deleted; delete the robot and create it again`, "status": 409,
			"details": map[string]string{"reason": "ROBOT_ORPHANED"},
		}})
	}))
	defer srv.Close()

	h := newHarness(t, srv.URL, "c1", "ns1", "", rotate)
	h.cmd.SetArgs([]string{"robots", "deployer", "-y"})
	require.ErrorContains(t, h.cmd.Execute(), "delete the robot and create it again")
	assert.Empty(t, h.stdout.String())
}

// ── wiring ────────────────────────────────────────────────────────────────────

func TestRegistryMountsRotateOnlyForRotators(t *testing.T) {
	registry := resource.NewRegistry()
	registry.Register(New(&root.State{}))
	rotateCmd := &cobra.Command{Use: "rotate"}
	registry.MountRotate(rotateCmd)

	require.Len(t, rotateCmd.Commands(), 1)
	assert.Equal(t, "robots", rotateCmd.Commands()[0].Name())
	assert.Equal(t, []string{"robot"}, rotateCmd.Commands()[0].Aliases)
}

func TestRootHasRotateWithRobots(t *testing.T) {
	registry := resource.NewRegistry()
	registry.Register(New(&root.State{}))
	cmd := root.New(&root.State{}, registry)

	rotateCmd, _, err := cmd.Find([]string{"rotate", "robots"})
	require.NoError(t, err)
	assert.Equal(t, "robots", rotateCmd.Name())

	empty := root.New(&root.State{}, resource.NewRegistry())
	for _, c := range empty.Commands() {
		assert.NotEqual(t, "rotate", c.Name(), "no rotate verb without a resource that rotates")
	}
}
