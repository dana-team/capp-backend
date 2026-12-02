package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"fmt"
	"io/fs"
	"path"

	"github.com/modelcontextprotocol/go-sdk/extensions/skills"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"gopkg.in/yaml.v3"
)

// skillFS holds the RCS skills capp-mcp serves, one folder per skill, each
// with a SKILL.md whose frontmatter name equals the folder name.
//
//go:embed skills
var skillFS embed.FS

// skillFile is one SKILL.md read from the embedded skills folder.
type skillFile struct {
	Name        string
	Description string
	URI         string
	Content     []byte
}

// loadSkills reads skills/*/SKILL.md from fsys, sorted by name. It fails on
// a file without YAML frontmatter, a frontmatter name that differs from its
// folder, or an empty description, so a broken skill never reaches a client.
func loadSkills(fsys fs.FS) ([]skillFile, error) {
	paths, err := fs.Glob(fsys, "skills/*/SKILL.md")
	if err != nil {
		return nil, err
	}
	files := make([]skillFile, 0, len(paths))
	for _, p := range paths {
		folder := path.Base(path.Dir(p))
		content, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, err
		}
		meta, err := parseFrontmatter(content)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		if meta.Name != folder {
			return nil, fmt.Errorf("%s: frontmatter name %q must equal its folder %q", p, meta.Name, folder)
		}
		if meta.Description == "" {
			return nil, fmt.Errorf("%s: frontmatter description is empty", p)
		}
		files = append(files, skillFile{
			Name:        folder,
			Description: meta.Description,
			URI:         "skill://" + folder + "/SKILL.md",
			Content:     content,
		})
	}
	return files, nil
}

type skillMeta struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// parseFrontmatter decodes the YAML block between a leading "---" line and
// the next "---" line.
func parseFrontmatter(content []byte) (skillMeta, error) {
	const delim = "---\n"
	if !bytes.HasPrefix(content, []byte(delim)) {
		return skillMeta{}, fmt.Errorf("missing YAML frontmatter")
	}
	body := content[len(delim):]
	end := bytes.Index(body, []byte("\n"+delim))
	if end < 0 {
		return skillMeta{}, fmt.Errorf("unterminated YAML frontmatter")
	}
	var meta skillMeta
	if err := yaml.Unmarshal(body[:end+1], &meta); err != nil {
		return skillMeta{}, fmt.Errorf("invalid YAML frontmatter: %w", err)
	}
	return meta, nil
}

// SkillSet serves the embedded skills through the Skills extension. The
// server must also declare skills.ExtensionID in its capabilities, which
// NewServer does whenever this set is enabled.
type SkillSet struct {
	fs fs.FS
}

func (SkillSet) Name() string { return "skills" }

// Register adds each SKILL.md as a resource and the catalog as the Skills
// extension's list and get handlers. The skills are compiled in and covered by
// tests, so a failure here is a build defect and panics.
func (ss SkillSet) Register(s *mcp.Server, _ *Backend) {
	files, err := loadSkills(ss.fs)
	if err != nil {
		panic("capp-mcp: embedded skills: " + err.Error())
	}
	entries := make([]*skills.Skill, 0, len(files))
	for _, f := range files {
		text := string(f.Content)
		uri := f.URI
		s.AddResource(&mcp.Resource{
			URI:         uri,
			Name:        f.Name,
			Description: f.Description,
			MIMEType:    "text/markdown",
		}, func(context.Context, *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{
				URI: uri, MIMEType: "text/markdown", Text: text,
			}}}, nil
		})
		entries = append(entries, &skills.Skill{
			URI:         uri,
			Frontmatter: skills.Frontmatter{"name": f.Name, "description": f.Description},
			Resources: skills.StaticResources(&skills.Resource{
				URI:    uri,
				Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(f.Content)),
				Size:   int64(len(f.Content)),
			}),
		})
	}
	if err := skills.Add(s, entries, nil); err != nil {
		panic("capp-mcp: embedded skills: " + err.Error())
	}
}
