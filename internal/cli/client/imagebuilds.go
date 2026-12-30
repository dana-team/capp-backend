package client

import (
	"context"
	"fmt"
	"net/url"

	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
)

// ImageBuilds provides access to namespaced ImageBuild resources.
type ImageBuilds struct {
	client *Client
	path   string
}

// NewImageBuilds selects a cluster and namespace for ImageBuild operations.
func NewImageBuilds(c *Client, cluster, namespace string) *ImageBuilds {
	return &ImageBuilds{client: c, path: fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/imagebuilds", url.PathEscape(cluster), url.PathEscape(namespace))}
}
func (c *ImageBuilds) item(name string) string { return c.path + "/" + url.PathEscape(name) }

// List returns the ImageBuilds in the selected namespace.
func (c *ImageBuilds) List(ctx context.Context) (api.ListResponse, error) {
	var out api.ListResponse
	err := c.client.Get(ctx, c.path, &out)
	return out, err
}

// ListAllImageBuilds returns the ImageBuilds of every namespace on the cluster
// that the caller may read.
func ListAllImageBuilds(ctx context.Context, c *Client, cluster string) (api.ListResponse, error) {
	var out api.ListResponse
	err := c.Get(ctx, fmt.Sprintf("/api/v1/clusters/%s/imagebuilds", url.PathEscape(cluster)), &out)
	return out, err
}

// Get returns one ImageBuild.
func (c *ImageBuilds) Get(ctx context.Context, name string) (api.Response, error) {
	var out api.Response
	err := c.client.Get(ctx, c.item(name), &out)
	return out, err
}

// Create submits durable ImageBuild intent.
func (c *ImageBuilds) Create(ctx context.Context, req api.Request) (api.Response, error) {
	var out api.Response
	err := c.client.Post(ctx, c.path, req, &out)
	return out, err
}

// Update replaces all durable ImageBuild intent. query is empty or the onDrift
// query of the request.
func (c *ImageBuilds) Update(ctx context.Context, name, query string, req api.Request) (api.Response, error) {
	var out api.Response
	err := c.client.Put(ctx, c.item(name)+query, req, &out)
	return out, err
}

// Rebuild requests an output tag and returns the acceptance response.
func (c *ImageBuilds) Rebuild(ctx context.Context, name, tag string) (map[string]any, error) {
	var out map[string]any
	err := c.client.Post(ctx, c.item(name)+"/rebuild", map[string]string{"tag": tag}, &out)
	return out, err
}

// Migrate copies or moves the selected ImageBuild to another cluster or namespace.
func (c *ImageBuilds) Migrate(ctx context.Context, name string, req api.MigrateRequest) (api.MigrateResponse, error) {
	var out api.MigrateResponse
	err := c.client.Post(ctx, c.item(name)+"/migrate", req, &out)
	return out, err
}

// Delete removes the selected ImageBuild.
func (c *ImageBuilds) Delete(ctx context.Context, name string) error {
	return c.client.Delete(ctx, c.item(name), nil)
}
