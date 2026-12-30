package api

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestSpecReferencesResolve fails on a $ref that names a missing component.
func TestSpecReferencesResolve(t *testing.T) {
	var spec map[string]any
	require.NoError(t, yaml.Unmarshal(Spec, &spec))

	refs := map[string]struct{}{}
	collectRefs(spec, refs)
	require.NotEmpty(t, refs)
	for ref := range refs {
		assert.True(t, resolves(spec, ref), "%s does not exist", ref)
	}
}

func collectRefs(node any, refs map[string]struct{}) {
	switch n := node.(type) {
	case map[string]any:
		if ref, ok := n["$ref"].(string); ok {
			refs[ref] = struct{}{}
		}
		for _, child := range n {
			collectRefs(child, refs)
		}
	case []any:
		for _, child := range n {
			collectRefs(child, refs)
		}
	}
}

func resolves(spec map[string]any, ref string) bool {
	path, ok := strings.CutPrefix(ref, "#/")
	if !ok {
		return false
	}
	var node any = spec
	for _, key := range strings.Split(path, "/") {
		m, isMap := node.(map[string]any)
		if !isMap {
			return false
		}
		if node, ok = m[key]; !ok {
			return false
		}
	}
	return true
}
