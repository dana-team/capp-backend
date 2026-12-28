package capps

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	apitypes "github.com/dana-team/capp-backend/pkg/api/capps"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// envFromServer answers a GET with a Capp that has one source and stores the
// raw body of the write.
func envFromServer(t *testing.T, body *[]byte) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			raw, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			*body = raw
		}
		resp := apitypes.CappResponse{}
		resp.Name = "my-app"
		resp.Image = "web:1"
		resp.EnvFrom = []apitypes.EnvFromSource{{ConfigMapRef: &apitypes.EnvSourceRef{Name: "current"}}}
		w.Header().Set("Content-Type", "application/json")
		assert.NoError(t, json.NewEncoder(w).Encode(resp))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func sentEnvFrom(t *testing.T, body []byte) string {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(body, &fields))
	return string(fields["envFrom"])
}

func TestCreate_EnvFrom(t *testing.T) {
	var body []byte
	srv := envFromServer(t, &body)
	cmd, _ := newCreateCmd(t, srv.URL, "c1", "ns1")
	cmd.SetArgs([]string{"capps", "--name", "my-app", "--image", "web:1",
		"--env-from", "configmap/app-env", "--env-from", "secret/db:DB_"})
	require.NoError(t, cmd.Execute())
	assert.JSONEq(t, `[{"configMapRef":{"name":"app-env"}},{"prefix":"DB_","secretRef":{"name":"db"}}]`, sentEnvFrom(t, body))
}

func TestUpdate_EnvFrom(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no flag keeps the current sources", []string{"--image", "web:2"}, `[{"configMapRef":{"name":"current"}}]`},
		{"flag replaces them", []string{"--env-from", "configmap/new"}, `[{"configMapRef":{"name":"new"}}]`},
		{"empty value sends an empty list", []string{"--env-from", ""}, `[]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var body []byte
			srv := envFromServer(t, &body)
			cmd, _ := newUpdateCmd(t, srv.URL, "c1", "ns1")
			cmd.SetArgs(append([]string{"capps", "my-app"}, tt.args...))
			require.NoError(t, cmd.Execute())
			assert.JSONEq(t, tt.want, sentEnvFrom(t, body))
		})
	}
}

func TestParseEnvFrom_Invalid(t *testing.T) {
	for _, v := range []string{"app-env", "configmap/", "pod/x", "configmap/a/b", "configmap/a:"} {
		_, err := parseEnvFrom([]string{v})
		require.Error(t, err, v)
		assert.Contains(t, err.Error(), "--env-from", v)
	}
	_, err := parseEnvFrom([]string{"configmap/a", ""})
	assert.Error(t, err, "an empty value among others is a mistake, not a clear")
}
