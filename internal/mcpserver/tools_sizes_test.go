package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/pkg/api/common"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSizesTool(t *testing.T) {
	spec := func(reqCPU, reqMem, limCPU, limMem string) common.ResourceSpec {
		return common.ResourceSpec{
			Requests: &common.ResourceQuantities{CPU: reqCPU, Memory: reqMem},
			Limits:   &common.ResourceQuantities{CPU: limCPU, Memory: limMem},
		}
	}
	want := cappSizesOutput{
		Small:  spec("100m", "128Mi", "200m", "256Mi"),
		Medium: spec("250m", "256Mi", "500m", "512Mi"),
		Large:  spec("500m", "512Mi", "1", "1Gi"),
	}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodGet, r.Method)
		assert.Equal(t, "/api/v1/sizes", r.URL.Path)
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"small":  {"requests":{"cpu":"100m","memory":"128Mi"},"limits":{"cpu":"200m","memory":"256Mi"}},
			"medium": {"requests":{"cpu":"250m","memory":"256Mi"},"limits":{"cpu":"500m","memory":"512Mi"}},
			"large":  {"requests":{"cpu":"500m","memory":"512Mi"},"limits":{"cpu":"1","memory":"1Gi"}}
		}`))
	}))
	defer backend.Close()

	result, err := connectTools(t, backend.URL, SizeToolSet{}).CallTool(context.Background(), &mcp.CallToolParams{
		Name: "capp_sizes",
	})
	require.NoError(t, err)
	require.False(t, result.IsError, "%v", result.Content)

	raw, err := json.Marshal(result.StructuredContent)
	require.NoError(t, err)
	var got cappSizesOutput
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, want, got)
}
