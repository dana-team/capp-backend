package mcpserver

import (
	"context"
	"fmt"

	"github.com/dana-team/capp-backend/pkg/api/robots"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// RobotToolSet exposes read-only access to a namespace's robots: long-lived
// bearer tokens for CI in backend-policy mode. There is deliberately no
// create, rotate or delete tool: create and rotate return a token, which
// would land in the model's context and transcript, and robots are managed
// with cappctl or the UI. The responses decode into robots.Robot, which has
// no token field, so a token can never pass through even if the backend
// sent one.
type RobotToolSet struct{}

func (RobotToolSet) Name() string { return "robots" }

type robotListInput struct {
	Cluster   string `json:"cluster" jsonschema:"the target cluster name"`
	Namespace string `json:"namespace" jsonschema:"the namespace whose robots to list"`
}

type robotGetInput struct {
	Cluster   string `json:"cluster" jsonschema:"the target cluster name"`
	Namespace string `json:"namespace" jsonschema:"the namespace containing the robot"`
	Name      string `json:"name" jsonschema:"the robot name"`
}

// robotsNote explains the 404 the robot routes give when robots are disabled
// or the backend is in Kubernetes authorization mode.
const robotsNote = " Robots exist only when capp-backend runs in backend-policy mode with authorization.robots.enabled; otherwise the routes are not registered and the call fails with 404."

func (RobotToolSet) Register(s *mcp.Server, be *Backend) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "robot_list",
		Annotations: readOnly("List robots"),
		Description: "List the robots of a namespace: named CI principals with a viewer or editor role and a long-lived token. Returns each robot's role, creator, creation and expiry times, and whether it is expired or orphaned (its namespace was recreated, so it grants nothing and must be deleted and created again). Tokens are never returned; create, rotate and delete robots with cappctl or the UI." + robotsNote,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in robotListInput) (*mcp.CallToolResult, robots.RobotListResponse, error) {
		c, err := be.Client(ctx)
		if err != nil {
			return nil, robots.RobotListResponse{}, err
		}
		path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/robots", in.Cluster, in.Namespace)
		var out robots.RobotListResponse
		if err := c.Get(ctx, path, &out); err != nil {
			return nil, robots.RobotListResponse{}, err
		}
		if out.Items == nil {
			out.Items = []robots.Robot{}
		}
		return nil, out, nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "robot_get",
		Annotations: readOnly("Get robot"),
		Description: "Get one robot of a namespace by name: its role, creator, creation and expiry times, and whether it is expired or orphaned. The token is never returned." + robotsNote,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in robotGetInput) (*mcp.CallToolResult, robots.Robot, error) {
		c, err := be.Client(ctx)
		if err != nil {
			return nil, robots.Robot{}, err
		}
		path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/robots/%s", in.Cluster, in.Namespace, in.Name)
		var out robots.Robot
		if err := c.Get(ctx, path, &out); err != nil {
			return nil, robots.Robot{}, err
		}
		return nil, out, nil
	})
}
