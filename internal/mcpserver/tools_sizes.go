package mcpserver

import (
	"context"

	"github.com/dana-team/capp-backend/pkg/api/common"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// SizeToolSet exposes the Capp size presets, so an agent can pick a size
// for capp_create or capp_update knowing what it maps to.
type SizeToolSet struct{}

func (SizeToolSet) Name() string { return "sizes" }

// cappSizesOutput mirrors the body of GET /api/v1/sizes.
type cappSizesOutput struct {
	Small  common.ResourceSpec `json:"small"`
	Medium common.ResourceSpec `json:"medium"`
	Large  common.ResourceSpec `json:"large"`
}

func (SizeToolSet) Register(s *mcp.Server, be *Backend) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "capp_sizes",
		Annotations: readOnly("List Capp sizes"),
		Description: "List the Capp size presets (small, medium, large) with the CPU and memory requests and limits each maps to. Use it to pick size for capp_create or capp_update.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, cappSizesOutput, error) {
		c, err := be.Client(ctx)
		if err != nil {
			return nil, cappSizesOutput{}, err
		}
		var out cappSizesOutput
		if err := c.Get(ctx, "/api/v1/sizes", &out); err != nil {
			return nil, cappSizesOutput{}, err
		}
		return nil, out, nil
	})
}
