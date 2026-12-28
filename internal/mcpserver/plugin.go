package mcpserver

import (
	"archive/zip"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

// pluginFS holds the hand-written files of the RCS Claude plugin. The skills
// are not copied here: BuildPlugin adds them from skillFS, so the plugin and
// the server's Skills extension can never differ.
//
//go:embed plugin
var pluginFS embed.FS

// PluginName is the plugin's name and its MCP server's name, so the tools
// show up in Claude as the rcs server's.
const PluginName = "rcs"

// pluginTime is the modification time of every zip entry, so the same
// version and URL always produce the same bytes.
var pluginTime = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// pluginManifest is .claude-plugin/plugin.json.
type pluginManifest struct {
	Name        string       `json:"name"`
	Version     string       `json:"version"`
	Description string       `json:"description"`
	Author      pluginAuthor `json:"author"`
	Homepage    string       `json:"homepage"`
}

type pluginAuthor struct {
	Name string `json:"name"`
}

// BuildPlugin writes the RCS Claude plugin as a zip to w. publicURL is
// capp-mcp's external base URL; the plugin's MCP server points at
// publicURL/mcp, so each RCS environment hands out a plugin that talks to
// itself and the user never types a URL. The plugin carries no credentials:
// Claude logs the user in through capp-mcp's OAuth endpoints.
func BuildPlugin(w io.Writer, publicURL, version string) error {
	publicURL = strings.TrimRight(publicURL, "/")
	if publicURL == "" {
		return fmt.Errorf("plugin needs capp-mcp's public URL")
	}
	if version == "" || version == "dev" {
		version = "0.0.0-dev"
	}
	version = strings.TrimPrefix(version, "v")

	zw := zip.NewWriter(w)
	add := func(name string, data []byte) error {
		f, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: pluginTime})
		if err != nil {
			return err
		}
		_, err = f.Write(data)
		return err
	}
	addJSON := func(name string, v any) error {
		data, err := json.MarshalIndent(v, "", "  ")
		if err != nil {
			return err
		}
		return add(name, append(data, '\n'))
	}

	if err := addJSON(".claude-plugin/plugin.json", pluginManifest{
		Name:        PluginName,
		Version:     version,
		Description: "Work with apps on RCS: deploy, update, roll out, roll back and troubleshoot Capps, with an RCS assistant agent and skills.",
		Author:      pluginAuthor{Name: "dana-team"},
		Homepage:    "https://github.com/dana-team/capp-backend",
	}); err != nil {
		return err
	}
	if err := addJSON(".mcp.json", map[string]any{
		"mcpServers": map[string]any{
			PluginName: map[string]string{"type": "http", "url": publicURL + "/mcp"},
		},
	}); err != nil {
		return err
	}

	err := fs.WalkDir(pluginFS, "plugin", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := pluginFS.ReadFile(p)
		if err != nil {
			return err
		}
		return add(strings.TrimPrefix(p, "plugin/"), data)
	})
	if err != nil {
		return err
	}

	skills, err := loadSkills(skillFS)
	if err != nil {
		return err
	}
	for _, s := range skills {
		if err := add("skills/"+s.Name+"/SKILL.md", s.Content); err != nil {
			return err
		}
	}
	return zw.Close()
}

// PluginHandler serves the plugin zip for download (GET /plugin.zip). The
// zip is built once: its content depends only on the binary and the URL.
func PluginHandler(publicURL, version string) (http.Handler, error) {
	var buf strings.Builder
	if err := BuildPlugin(&buf, publicURL, version); err != nil {
		return nil, err
	}
	data := buf.String()
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="rcs-plugin.zip"`)
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = io.WriteString(w, data)
	}), nil
}
