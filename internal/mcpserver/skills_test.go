package mcpserver

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadSkills(t *testing.T) {
	files, err := loadSkills(skillFS)
	require.NoError(t, err)

	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Name)
		assert.Equal(t, "skill://"+f.Name+"/SKILL.md", f.URI)
		assert.NotEmpty(t, f.Description, f.Name)
		assert.NotEmpty(t, f.Content, f.Name)
	}
	assert.Equal(t, []string{"capp-deploy", "capp-review", "capp-rollout", "capp-troubleshoot"}, names)
}

func TestLoadSkillsRejects(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{"no frontmatter", "# x\nbody\n", "frontmatter"},
		{"unterminated frontmatter", "---\nname: x\ndescription: d\n", "frontmatter"},
		{"name differs from folder", "---\nname: other\ndescription: d\n---\nbody\n", `"x"`},
		{"empty description", "---\nname: x\ndescription: \"\"\n---\nbody\n", "description"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{"skills/x/SKILL.md": {Data: []byte(tt.content)}}
			_, err := loadSkills(fsys)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

// connectServer connects an in-memory client, with the Skills methods
// registered, to a server built by NewServer.
func connectServer(t *testing.T, cfg Config) *mcp.ClientSession {
	t.Helper()
	ctx := WithBearerToken(context.Background(), "test-token")
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	serverSession, err := NewServer(cfg).Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = serverSession.Close() })

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v0"}, nil)
	require.NoError(t, skills.AddMethods(client))
	session, err := client.Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = session.Close() })
	return session
}

func TestServerServesSkills(t *testing.T) {
	ctx := context.Background()
	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}})

	caps := session.InitializeResult().Capabilities
	assert.Contains(t, caps.Extensions, skills.ExtensionID)
	assert.NotNil(t, caps.Tools, "tools capability must survive explicit Capabilities")
	assert.NotNil(t, caps.Resources, "skill files are served as resources")

	var names []string
	for skill, err := range skills.List(ctx, session, nil, nil) {
		require.NoError(t, err)
		names = append(names, skill.Frontmatter.Name())

		got, err := skills.Get(ctx, session, &skills.GetSkillParams{URI: skill.URI})
		require.NoError(t, err, skill.URI)
		require.NotNil(t, got)

		read, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: skill.URI})
		require.NoError(t, err, skill.URI)
		require.Len(t, read.Contents, 1)
		require.NoError(t, skills.VerifySkillMD(skill, []byte(read.Contents[0].Text)), skill.URI)
	}
	assert.ElementsMatch(t, []string{"capp-deploy", "capp-review", "capp-rollout", "capp-troubleshoot"}, names)
}

func TestServerSkillsDisabled(t *testing.T) {
	session := connectServer(t, Config{
		Backend: Backend{BaseURL: "http://unused"},
		Enabled: map[string]bool{"skills": false},
	})

	assert.NotContains(t, session.InitializeResult().Capabilities.Extensions, skills.ExtensionID)
	for res, err := range session.Resources(context.Background(), nil) {
		require.NoError(t, err)
		assert.False(t, strings.HasPrefix(res.URI, "skill://"), res.URI)
	}
}

// toolMention matches a backticked snake_case word, the form skills use to
// name a capp-mcp tool.
var toolMention = regexp.MustCompile("`([a-z]+(?:_[a-z]+)+)`")

func TestSkillsReferenceRegisteredTools(t *testing.T) {
	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}})
	tools := map[string]bool{}
	for tool, err := range session.Tools(context.Background(), nil) {
		require.NoError(t, err)
		tools[tool.Name] = true
	}

	files, err := loadSkills(skillFS)
	require.NoError(t, err)
	for _, f := range files {
		mentions := toolMention.FindAllStringSubmatch(string(f.Content), -1)
		assert.NotEmpty(t, mentions, "%s names no tool", f.Name)
		for _, m := range mentions {
			assert.True(t, tools[m[1]], "%s names unknown tool %q", f.Name, m[1])
		}
	}
}
