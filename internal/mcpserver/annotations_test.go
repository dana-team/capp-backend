package mcpserver

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestEveryToolIsAnnotated fails on a tool without annotations, because a
// client then assumes it may destroy anything and cannot tell a read from a
// delete when it decides what needs the user's approval.
func TestEveryToolIsAnnotated(t *testing.T) {
	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}})
	count := 0
	for tool, err := range session.Tools(context.Background(), nil) {
		require.NoError(t, err)
		count++
		a := tool.Annotations
		if !assert.NotNil(t, a, "%s has no annotations", tool.Name) {
			continue
		}
		assert.NotEmpty(t, a.Title, tool.Name)
		require.NotNil(t, a.OpenWorldHint, tool.Name)
		assert.False(t, *a.OpenWorldHint, tool.Name)
		if a.ReadOnlyHint {
			continue
		}
		assert.NotNil(t, a.DestructiveHint, "%s writes but does not say whether it is destructive", tool.Name)
	}
	assert.Positive(t, count)
}

// TestBreakingToolsAreDestructive pins the tools that delete, replace, move
// traffic or discard state, so a change cannot quietly drop the approval.
func TestBreakingToolsAreDestructive(t *testing.T) {
	session := connectServer(t, Config{Backend: Backend{BaseURL: "http://unused"}})
	destructive := map[string]bool{}
	for tool, err := range session.Tools(context.Background(), nil) {
		require.NoError(t, err)
		a := tool.Annotations
		if a != nil && !a.ReadOnlyHint && a.DestructiveHint != nil && *a.DestructiveHint {
			destructive[tool.Name] = true
		}
		// A tool named like a delete or replace must never be marked safe.
		if strings.HasSuffix(tool.Name, "_delete") || strings.HasSuffix(tool.Name, "_update") {
			assert.True(t, destructive[tool.Name], "%s must be destructive", tool.Name)
		}
	}
	for _, name := range []string{
		"capp_migrate", "capp_rollout", "capp_rollout_strategy_remove", "rollback_capp",
		"drift_revert", "drift_accept", "imagebuild_migrate", "function_invoke",
	} {
		assert.True(t, destructive[name], "%s must be destructive", name)
	}
}
