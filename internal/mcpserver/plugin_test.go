package mcpserver

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readPlugin(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	require.NoError(t, err)
	files := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		require.NoError(t, err)
		b, err := io.ReadAll(rc)
		require.NoError(t, err)
		_ = rc.Close()
		files[f.Name] = b
	}
	return files
}

func TestBuildPlugin(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, BuildPlugin(&buf, "https://mcp.example.com/", "v1.4.0"))
	files := readPlugin(t, buf.Bytes())

	var manifest map[string]any
	require.NoError(t, json.Unmarshal(files[".claude-plugin/plugin.json"], &manifest))
	assert.Equal(t, "rcs", manifest["name"])
	assert.Equal(t, "1.4.0", manifest["version"])

	var mcpCfg struct {
		MCPServers map[string]map[string]string `json:"mcpServers"`
	}
	require.NoError(t, json.Unmarshal(files[".mcp.json"], &mcpCfg))
	assert.Equal(t, map[string]string{"type": "http", "url": "https://mcp.example.com/mcp"}, mcpCfg.MCPServers["rcs"])

	assert.Contains(t, files, "agents/rcs.md")
	skills, err := loadSkills(skillFS)
	require.NoError(t, err)
	for _, s := range skills {
		assert.Equal(t, s.Content, files["skills/"+s.Name+"/SKILL.md"], "plugin skill %s must equal the served one", s.Name)
	}

	// Same input, same bytes: a re-download of an unchanged plugin is
	// identical.
	var again bytes.Buffer
	require.NoError(t, BuildPlugin(&again, "https://mcp.example.com", "v1.4.0"))
	assert.Equal(t, buf.Bytes(), again.Bytes())

	assert.Error(t, BuildPlugin(io.Discard, "", "v1"))
}

// skillMention matches a backticked skill name such as `capp-deploy`.
var skillMention = regexp.MustCompile("`(capp-[a-z-]+)`")

func TestAgentReferencesExist(t *testing.T) {
	agent, err := pluginFS.ReadFile("plugin/agents/rcs.md")
	require.NoError(t, err)

	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}})
	tools := map[string]bool{}
	for tool, err := range session.Tools(context.Background(), nil) {
		require.NoError(t, err)
		tools[tool.Name] = true
	}
	for _, m := range toolMention.FindAllStringSubmatch(string(agent), -1) {
		assert.True(t, tools[m[1]], "agent names unknown tool %q", m[1])
	}

	skills, err := loadSkills(skillFS)
	require.NoError(t, err)
	known := map[string]bool{}
	for _, s := range skills {
		known[s.Name] = true
	}
	mentions := skillMention.FindAllStringSubmatch(string(agent), -1)
	assert.NotEmpty(t, mentions)
	for _, m := range mentions {
		assert.True(t, known[m[1]], "agent names unknown skill %q", m[1])
	}
}

func TestPluginHandler(t *testing.T) {
	h, err := PluginHandler("https://mcp.example.com", "v1.4.0")
	require.NoError(t, err)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/plugin.zip", nil))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "application/zip", w.Header().Get("Content-Type"))
	assert.Contains(t, readPlugin(t, w.Body.Bytes()), ".mcp.json")
}
