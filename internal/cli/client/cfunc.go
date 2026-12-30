package client

import (
	"context"
	"fmt"
	"net/url"
	"time"

	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
)

const (
	// The backend clones the source of a function before it answers a create or
	// an update, for up to 90 seconds with its cluster writes.
	functionWriteTimeout = 2 * time.Minute

	// Added to the function's own timeout when it is invoked.
	invokeTimeoutMargin = time.Minute
)

// Cfunc provides access to one kind of cfunc resource in a namespace.
type Cfunc[Req, Resp any] struct {
	client       *Client
	cluster      string
	namespace    string
	collection   string
	writeTimeout time.Duration
}

// CfuncList is a list of one kind of cfunc resource.
type CfuncList[Resp any] struct {
	Items []Resp `json:"items"`
	Total int    `json:"total"`
}

// Pools provides access to cfunc pools.
type Pools = Cfunc[api.PoolRequest, api.PoolResponse]

// NewPools selects the pools of a namespace, or of the whole cluster for List
// when namespace is empty.
func NewPools(c *Client, cluster, namespace string) *Pools {
	return &Pools{client: c, cluster: cluster, namespace: namespace, collection: "pools"}
}

func (c *Cfunc[Req, Resp]) path() string {
	base := "/api/v1/clusters/" + url.PathEscape(c.cluster)
	if c.namespace != "" {
		base += "/namespaces/" + url.PathEscape(c.namespace)
	}
	return base + "/cfunc/" + c.collection
}

func (c *Cfunc[Req, Resp]) item(name string) string { return c.path() + "/" + url.PathEscape(name) }

func (c *Cfunc[Req, Resp]) writer() *Client {
	if c.writeTimeout == 0 {
		return c.client
	}
	return c.client.WithTimeout(c.writeTimeout)
}

// List returns the resources the caller may read.
func (c *Cfunc[Req, Resp]) List(ctx context.Context) (CfuncList[Resp], error) {
	var out CfuncList[Resp]
	err := c.client.Get(ctx, c.path(), &out)
	return out, err
}

// Get returns one resource.
func (c *Cfunc[Req, Resp]) Get(ctx context.Context, name string) (Resp, error) {
	var out Resp
	err := c.client.Get(ctx, c.item(name), &out)
	return out, err
}

// Create creates a resource.
func (c *Cfunc[Req, Resp]) Create(ctx context.Context, req Req) (Resp, error) {
	var out Resp
	err := c.writer().Post(ctx, c.path(), req, &out)
	return out, err
}

// Update replaces a resource.
func (c *Cfunc[Req, Resp]) Update(ctx context.Context, name string, req Req) (Resp, error) {
	var out Resp
	err := c.writer().Put(ctx, c.item(name), req, &out)
	return out, err
}

// Delete removes a resource.
func (c *Cfunc[Req, Resp]) Delete(ctx context.Context, name string) error {
	return c.client.Delete(ctx, c.item(name), nil)
}

// Functions provides access to cfunc functions.
type Functions struct {
	*Cfunc[api.FunctionRequest, api.FunctionResponse]
}

// NewFunctions selects the functions of a namespace, or of the whole cluster
// for List when namespace is empty.
func NewFunctions(c *Client, cluster, namespace string) *Functions {
	return &Functions{&Cfunc[api.FunctionRequest, api.FunctionResponse]{
		client: c, cluster: cluster, namespace: namespace, collection: "functions", writeTimeout: functionWriteTimeout,
	}}
}

// Invoke calls a function through one of its http triggers. It reads the
// function first, because the call may take as long as the function's timeout.
func (f *Functions) Invoke(ctx context.Context, name string, req api.FunctionTestRequest) (api.FunctionTestResponse, error) {
	var out api.FunctionTestResponse
	fn, err := f.Get(ctx, name)
	if err != nil {
		return out, err
	}
	timeout := time.Duration(fn.TimeoutSeconds)*time.Second + invokeTimeoutMargin
	err = f.client.WithTimeout(timeout).Post(ctx, f.item(name)+"/test", req, &out)
	return out, err
}

// Logs returns the end of the log of each pod that serves the function. Zero
// lines means the backend's default.
func (f *Functions) Logs(ctx context.Context, name string, lines int) (api.FunctionLogsResponse, error) {
	path := f.item(name) + "/logs"
	if lines != 0 {
		path += fmt.Sprintf("?lines=%d", lines)
	}
	var out api.FunctionLogsResponse
	err := f.client.Get(ctx, path, &out)
	return out, err
}

// CfuncFlavors returns the language runtimes a pool can use.
func CfuncFlavors(ctx context.Context, c *Client) (api.FlavorListResponse, error) {
	var out api.FlavorListResponse
	err := c.Get(ctx, "/api/v1/cfunc/flavors", &out)
	return out, err
}

// CfuncSizes returns the pod sizes a pool can use.
func CfuncSizes(ctx context.Context, c *Client) (api.SizeListResponse, error) {
	var out api.SizeListResponse
	err := c.Get(ctx, "/api/v1/cfunc/sizes", &out)
	return out, err
}
