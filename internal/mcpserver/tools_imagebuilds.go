package mcpserver

import (
	"context"
	"fmt"
	"net/url"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/pkg/api/common"
	"github.com/dana-team/capp-backend/pkg/api/imagebuilds"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// ImageBuildToolSet exposes namespaced ImageBuild lifecycle operations.
type ImageBuildToolSet struct{}

func (ImageBuildToolSet) Name() string { return "imagebuilds" }

type imageBuildTarget struct {
	Cluster   string `json:"cluster" jsonschema:"the target cluster name"`
	Namespace string `json:"namespace" jsonschema:"the target namespace"`
}

type imageBuildListInput struct {
	Cluster   string `json:"cluster" jsonschema:"the target cluster name"`
	Namespace string `json:"namespace,omitempty" jsonschema:"optional: restrict the list to this namespace; omit to list ImageBuilds across every namespace on the cluster"`
}

type imageBuildNamedInput struct {
	imageBuildTarget
	Name string `json:"name" jsonschema:"the ImageBuild name"`
}

type imageBuildWriteInput struct {
	imageBuildTarget
	imagebuilds.Request
}

type imageBuildUpdateInput struct {
	imageBuildWriteInput
	OnDriftInput
}

type imageBuildRebuildInput struct {
	imageBuildNamedInput
	Tag string `json:"tag" jsonschema:"the output image tag for the rebuild"`
}

type imageBuildMigrateInput struct {
	imageBuildNamedInput
	imagebuilds.MigrateRequest
}

type imageBuildDeleteOutput struct {
	Deleted bool `json:"deleted"`
	common.DeleteResponse
}

func imageBuildClient(ctx context.Context, be *Backend, target imageBuildTarget) (*client.ImageBuilds, error) {
	c, err := be.Client(ctx)
	if err != nil {
		return nil, err
	}
	return client.NewImageBuilds(c, target.Cluster, target.Namespace), nil
}

func (ImageBuildToolSet) Register(s *mcp.Server, be *Backend) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "imagebuild_list", Annotations: readOnly("List ImageBuilds"),
		Description: "List ImageBuilds on a cluster, optionally restricted to one namespace, including returned observations and warnings.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in imageBuildListInput) (*mcp.CallToolResult, imagebuilds.ListResponse, error) {
		if in.Namespace == "" {
			c, err := be.Client(ctx)
			if err != nil {
				return nil, imagebuilds.ListResponse{}, err
			}
			out, err := client.ListAllImageBuilds(ctx, c, in.Cluster)
			return nil, out, err
		}
		c, err := imageBuildClient(ctx, be, imageBuildTarget(in))
		if err != nil {
			return nil, imagebuilds.ListResponse{}, err
		}
		out, err := c.List(ctx)
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "imagebuild_get", Annotations: readOnly("Get ImageBuild"),
		Description: "Get ImageBuild intent and available operator observations. A failed build and the last successful image are separate observations; an image does not imply Capp rollout.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in imageBuildNamedInput) (*mcp.CallToolResult, imagebuilds.Response, error) {
		c, err := imageBuildClient(ctx, be, in.imageBuildTarget)
		if err != nil {
			return nil, imagebuilds.Response{}, err
		}
		out, err := c.Get(ctx, in.Name)
		return nil, out, err
	})
	const intentDescription = " Secret fields contain names only, never Secret values. onPush and annotation rebuild requests are mutually exclusive; OnPush pins the build source revision and output tag to the pushed commit SHA. Success acknowledges accepted intent, not a build outcome or Capp rollout."
	mcp.AddTool(s, &mcp.Tool{
		Name: "imagebuild_create", Annotations: additive("Create ImageBuild", false),
		Description: "Create an ImageBuild with durable intent." + intentDescription,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in imageBuildWriteInput) (*mcp.CallToolResult, imagebuilds.Response, error) {
		c, err := imageBuildClient(ctx, be, in.imageBuildTarget)
		if err != nil {
			return nil, imagebuilds.Response{}, err
		}
		out, err := c.Create(ctx, in.Request)
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "imagebuild_update", Annotations: destructive("Replace ImageBuild", true),
		Description: "Fully replace ImageBuild intent; omitted optional fields are cleared." + intentDescription,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in imageBuildUpdateInput) (*mcp.CallToolResult, imagebuilds.Response, error) {
		c, err := be.Client(ctx)
		if err != nil {
			return nil, imagebuilds.Response{}, err
		}
		path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/imagebuilds/%s", url.PathEscape(in.Cluster), url.PathEscape(in.Namespace), url.PathEscape(in.Name))
		var out imagebuilds.Response
		err = c.Put(ctx, path+in.query(), in.Request, &out)
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "imagebuild_rebuild", Annotations: additive("Request ImageBuild rebuild", false),
		Description: "Request a rebuild with an output tag. Success acknowledges acceptance only, not build start or completion. onPush and annotation rebuild requests are mutually exclusive; OnPush pins the build source revision and output tag to the pushed commit SHA.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in imageBuildRebuildInput) (*mcp.CallToolResult, map[string]any, error) {
		c, err := imageBuildClient(ctx, be, in.imageBuildTarget)
		if err != nil {
			return nil, nil, err
		}
		out, err := c.Rebuild(ctx, in.Name, in.Tag)
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "imagebuild_migrate", Annotations: destructive("Migrate ImageBuild", false),
		Description: "Copy an ImageBuild to another cluster or namespace. When deleteSource is true the original is removed after the copy, which is irreversible. The Secrets it names are not copied, so they must exist at the destination. The backend refuses (409) an ImageBuild that has no finished build or a pending one, one that uses onPush or gitWebhook, and a destination cluster where another ImageBuild has the same output image repository; within one cluster only a move (deleteSource true) therefore works.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in imageBuildMigrateInput) (*mcp.CallToolResult, imagebuilds.MigrateResponse, error) {
		c, err := imageBuildClient(ctx, be, in.imageBuildTarget)
		if err != nil {
			return nil, imagebuilds.MigrateResponse{}, err
		}
		out, err := c.Migrate(ctx, in.Name, in.MigrateRequest)
		return nil, out, err
	})
	mcp.AddTool(s, &mcp.Tool{
		Name: "imagebuild_delete", Annotations: destructive("Delete ImageBuild", true),
		Description: "Delete an ImageBuild independently of Capp lifecycle.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in imageBuildNamedInput) (*mcp.CallToolResult, imageBuildDeleteOutput, error) {
		c, err := be.Client(ctx)
		if err != nil {
			return nil, imageBuildDeleteOutput{}, err
		}
		path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/imagebuilds/%s", url.PathEscape(in.Cluster), url.PathEscape(in.Namespace), url.PathEscape(in.Name))
		out := imageBuildDeleteOutput{Deleted: true}
		if err := c.Delete(ctx, path, &out.DeleteResponse); err != nil {
			return nil, imageBuildDeleteOutput{}, err
		}
		return nil, out, nil
	})
}
