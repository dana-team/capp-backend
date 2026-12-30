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

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
)

const itemPath = "/api/v1/clusters/c1/namespaces/ns1/imagebuilds/app"

type backend struct {
	t        *testing.T
	requests []string
	migrate  api.MigrateRequest
}

func (b *backend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.requests = append(b.requests, r.Method+" "+r.URL.RequestURI())
	changed := &drift.Drift{State: drift.StateChanged, Generation: 7, LiveVersion: "v1", Fields: []drift.Field{{Path: "/spec/output/image", Desired: "old", Live: "new"}}}
	var out any = api.Response{Name: "app", Namespace: "ns1", Drift: changed}
	switch {
	case strings.HasSuffix(r.URL.Path, "/migrate"):
		assert.NoError(b.t, json.NewDecoder(r.Body).Decode(&b.migrate))
		out = api.MigrateResponse{Name: "app", SourceCluster: "c1", SourceNamespace: "ns1", TargetCluster: "c2", TargetNamespace: "ns2", SourceDeleted: b.migrate.DeleteSource}
	case strings.Contains(r.URL.Path, "/drift/"):
		var request drift.ActionRequest
		assert.NoError(b.t, json.NewDecoder(r.Body).Decode(&request))
		assert.Equal(b.t, drift.ActionRequest{Generation: 7, LiveVersion: "v1"}, request)
		out = drift.ActionResponse{}
	case r.Method == http.MethodPut && r.URL.Query().Get("onDrift") == "":
		w.WriteHeader(http.StatusConflict)
		out = map[string]any{"error": map[string]any{"code": "DRIFT_DETECTED", "message": "m", "status": 409, "details": map[string]any{"drift": changed}}}
	}
	assert.NoError(b.t, json.NewEncoder(w).Encode(out))
}

func run(t *testing.T, b *backend, stdin string, args ...string) (string, error) {
	t.Helper()
	server := httptest.NewServer(b)
	t.Cleanup(server.Close)
	h := New(&root.State{Client: client.New(server.URL, "token", false), Cluster: "c1", Namespace: "ns1"})
	cmd := &cobra.Command{Use: "cappctl", SilenceUsage: true, SilenceErrors: true}
	update, migrate := &cobra.Command{Use: "update"}, &cobra.Command{Use: "migrate"}
	revert, accept := &cobra.Command{Use: "revert"}, &cobra.Command{Use: "accept"}
	h.RegisterUpdateCommand(update)
	h.RegisterMigrateCommand(migrate)
	h.RegisterDriftCommand(revert, accept)
	cmd.AddCommand(update, migrate, revert, accept)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func intentFile(t *testing.T) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "intent.yaml")
	require.NoError(t, os.WriteFile(file, []byte("spec:\n  output:\n    image: registry/app\n"), 0o600))
	return file
}

func TestMigrate(t *testing.T) {
	b := &backend{t: t}
	out, err := run(t, b, "", "migrate", "imagebuilds", "app", "--target-cluster", "c2", "--target-namespace", "ns2")
	require.NoError(t, err)
	assert.Equal(t, []string{"POST " + itemPath + "/migrate"}, b.requests)
	assert.Equal(t, api.MigrateRequest{TargetCluster: "c2", TargetNamespace: "ns2"}, b.migrate)
	assert.Contains(t, out, `Migrated "app" from c1/ns1 to c2/ns2`)
	assert.NotContains(t, out, "source deleted")
}

func TestMigrateDeleteSourceAsksFirst(t *testing.T) {
	args := []string{"migrate", "imagebuilds", "app", "--target-cluster", "c2", "--target-namespace", "ns2", "--delete-source"}
	b := &backend{t: t}
	out, err := run(t, b, "n\n", args...)
	require.NoError(t, err)
	assert.Contains(t, out, "Aborted.")
	assert.Empty(t, b.requests)

	out, err = run(t, b, "", append(args, "-y")...)
	require.NoError(t, err)
	assert.True(t, b.migrate.DeleteSource)
	assert.Contains(t, out, "(source deleted)")
}

func TestMigrateRequiresTarget(t *testing.T) {
	b := &backend{t: t}
	_, err := run(t, b, "", "migrate", "imagebuilds", "app", "--target-cluster", "c2")
	require.ErrorContains(t, err, "target-namespace")
	assert.Empty(t, b.requests)
}

func TestDriftCommands(t *testing.T) {
	for _, action := range []string{"revert", "accept"} {
		b := &backend{t: t}
		out, err := run(t, b, "", action, "imagebuilds", "app", "-y")
		require.NoError(t, err)
		assert.Equal(t, []string{"GET " + itemPath, "POST " + itemPath + "/drift/" + action}, b.requests)
		assert.Contains(t, out, "/spec/output/image: desired old, live new")

		b = &backend{t: t}
		out, err = run(t, b, "n\n", action, "imagebuilds", "app")
		require.NoError(t, err)
		assert.Contains(t, out, "Aborted.")
		assert.Equal(t, []string{"GET " + itemPath}, b.requests)
	}
}

func TestUpdateOnDrift(t *testing.T) {
	file := intentFile(t)
	b := &backend{t: t}
	_, err := run(t, b, "", "update", "imagebuilds", "app", "-f", file)
	require.ErrorContains(t, err, "the ImageBuild differs from its desired state")
	require.ErrorContains(t, err, "/spec/output/image: desired old, live new")

	for _, choice := range []string{"accept", "revert"} {
		b = &backend{t: t}
		_, err = run(t, b, "", "update", "imagebuilds", "app", "-f", file, "--on-drift", choice)
		require.NoError(t, err)
		assert.Equal(t, []string{"PUT " + itemPath + "?onDrift=" + choice}, b.requests)
	}

	b = &backend{t: t}
	_, err = run(t, b, "", "update", "imagebuilds", "app", "-f", file, "--on-drift", "force")
	require.ErrorContains(t, err, "--on-drift must be")
	assert.Empty(t, b.requests)
}
