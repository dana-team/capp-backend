package mcpserver

import (
	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type Config struct {
	Backend Backend

	// Enabled selectively disables tool sets by name (clusters, namespaces,
	// capps, capprevisions, configmaps, imagebuilds, secrets, drift, sizes, robots, cfuncpools,
	// cfuncfunctions, skills). A name
	// absent from the map is enabled by default.
	Enabled map[string]bool
}

// NewServer builds the shared MCP server with every enabled tool set
// registered, and the RCS skills unless "skills" is disabled. The same
// *mcp.Server instance is reused for every MCP session.
func NewServer(cfg Config) *mcp.Server {
	// Same rule as Registry.Register: only an explicit false disables.
	enabled, set := cfg.Enabled[SkillSet{}.Name()]
	skillsEnabled := !set || enabled

	// Passing Capabilities replaces the SDK default, which advertises only
	// logging. capp-mcp never sends log messages and the feature is
	// deprecated (SEP-2577), so it is not kept. Tools and resources are still
	// added by the SDK when registered.
	caps := &mcp.ServerCapabilities{}
	if skillsEnabled {
		caps.AddExtension(skills.ExtensionID, nil)
	}

	s := mcp.NewServer(&mcp.Implementation{
		Name:    "capp-mcp",
		Version: "0.1.0",
	}, &mcp.ServerOptions{
		Capabilities: caps,
		Instructions: "Tools for inspecting and managing Capp resources, namespaces, ConfigMaps, ImageBuilds, and cfunc pools and functions (code from git that runs on demand) across the clusters known to capp-backend. Every tool call runs with the caller's own bearer token against capp-backend's REST API, so results are scoped by the same RBAC the API already enforces. Secret tools are read-only and only ever return metadata (name, type, labels, data key names) — secret values are never exposed here. Robot tools are read-only too and never return a robot token. Tools marked destructive delete, replace, move traffic or discard state: describe the change to the user and get an explicit yes before calling one.",
	})

	registry := NewRegistry(cfg.Enabled)
	registry.Register(ClusterToolSet{})
	registry.Register(NamespaceToolSet{})
	registry.Register(CappToolSet{})
	registry.Register(CappRevisionToolSet{})
	registry.Register(ConfigMapToolSet{})
	registry.Register(ImageBuildToolSet{})
	registry.Register(SecretToolSet{})
	registry.Register(DriftToolSet{})
	registry.Register(SizeToolSet{})
	registry.Register(RobotToolSet{})
	registry.Register(PoolToolSet{})
	registry.Register(FunctionToolSet{})
	registry.Register(SkillSet{fs: skillFS})
	registry.Mount(s, &cfg.Backend)

	return s
}
