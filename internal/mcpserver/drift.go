package mcpserver

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/dana-team/capp-backend/pkg/api/drift"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// OnDriftInput is embedded by the tools that update an object.
type OnDriftInput struct {
	OnDrift string `json:"onDrift,omitempty" jsonschema:"only needed when the call fails with DRIFT_DETECTED because the live object differs from its recorded desired state (see drift in the get tool's result): accept keeps the live changes and revert discards them. Ask the user which one to use. Values sent in this call always win, so with revert send the desired values and not the live ones"`

	LiveVersion string `json:"liveVersion,omitempty" jsonschema:"optional, with onDrift: the drift.liveVersion the user decided about. When the object changed since, the call fails with DRIFT_DETECTED again instead of accepting or discarding a change nobody saw"`
	Generation  *int64 `json:"generation,omitempty" jsonschema:"optional, with onDrift: the drift.generation the user decided about, for the same reason as liveVersion"`
}

func (in OnDriftInput) query() string {
	if in.OnDrift == "" {
		return ""
	}
	query := url.Values{"onDrift": {in.OnDrift}}
	if in.LiveVersion != "" {
		query.Set("liveVersion", in.LiveVersion)
	}
	if in.Generation != nil {
		query.Set("generation", strconv.FormatInt(*in.Generation, 10))
	}
	return "?" + query.Encode()
}

// DriftToolSet resolves drift: it reverts an object to its recorded desired
// state, accepts the live object as the new desired state, and adopts the
// objects of a namespace that have none. Without these, an agent that sees an
// object as changed or missing could only report it.
type DriftToolSet struct{}

func (DriftToolSet) Name() string { return "drift" }

// Kinds the drift tools act on.
const (
	driftKindCapp       = "capp"
	driftKindConfigMap  = "configmap"
	driftKindSecret     = "secret"
	driftKindImageBuild = "imagebuild"
	driftKindNamespace  = "namespace"
)

type driftActionInput struct {
	Cluster     string `json:"cluster" jsonschema:"the target cluster name"`
	Namespace   string `json:"namespace" jsonschema:"the namespace of the object, or the namespace itself when kind is namespace"`
	Kind        string `json:"kind" jsonschema:"capp, configmap, secret, imagebuild or namespace"`
	Name        string `json:"name,omitempty" jsonschema:"the object name; not used when kind is namespace"`
	Generation  int64  `json:"generation" jsonschema:"drift.generation exactly as the get or list tool returned it (for a missing object, from the list's missing entries)"`
	LiveVersion string `json:"liveVersion,omitempty" jsonschema:"drift.liveVersion exactly as returned; empty for a missing object"`
}

type driftAdoptInput struct {
	Cluster   string `json:"cluster" jsonschema:"the target cluster name"`
	Namespace string `json:"namespace" jsonschema:"the namespace whose objects to adopt"`
}

// path returns the drift route of the object, ending before the action.
func (in driftActionInput) path() (string, error) {
	base := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s", url.PathEscape(in.Cluster), url.PathEscape(in.Namespace))
	var collection string
	switch in.Kind {
	case driftKindNamespace:
		return base + "/drift", nil
	case driftKindCapp:
		collection = "capps"
	case driftKindConfigMap:
		collection = "configmaps"
	case driftKindSecret:
		collection = "secrets"
	case driftKindImageBuild:
		collection = "imagebuilds"
	default:
		return "", fmt.Errorf("kind must be %s, %s, %s, %s or %s", driftKindCapp, driftKindConfigMap, driftKindSecret, driftKindImageBuild, driftKindNamespace)
	}
	if in.Name == "" {
		return "", fmt.Errorf("name is required for kind %s", in.Kind)
	}
	return fmt.Sprintf("%s/%s/%s/drift", base, collection, url.PathEscape(in.Name)), nil
}

func (DriftToolSet) Register(s *mcp.Server, be *Backend) {
	action := func(name string) func(context.Context, *mcp.CallToolRequest, driftActionInput) (*mcp.CallToolResult, drift.ActionResponse, error) {
		return func(ctx context.Context, _ *mcp.CallToolRequest, in driftActionInput) (*mcp.CallToolResult, drift.ActionResponse, error) {
			path, err := in.path()
			if err != nil {
				return nil, drift.ActionResponse{}, err
			}
			c, err := be.Client(ctx)
			if err != nil {
				return nil, drift.ActionResponse{}, err
			}
			var out drift.ActionResponse
			request := drift.ActionRequest{Generation: in.Generation, LiveVersion: in.LiveVersion}
			if err := c.Post(ctx, path+"/"+name, request, &out); err != nil {
				return nil, drift.ActionResponse{}, err
			}
			return nil, out, nil
		}
	}

	mcp.AddTool(s, &mcp.Tool{
		Name:        "drift_revert",
		Annotations: destructive("Revert drift", false),
		Description: "Make an object match its recorded desired state again: undo the changes listed in drift.fields, or create a missing object again. This changes the cluster and discards the live changes, so ask the user first. Send drift.generation and drift.liveVersion exactly as the get or list tool returned them; when the object or its desired state changed since, the call fails with DRIFT_DETECTED and the current drift, which must be shown to the user again. Reverting a Capp rolls out a new revision; reverting a namespace resets its quota and membership.",
	}, action(drift.OnDriftRevert))

	mcp.AddTool(s, &mcp.Tool{
		Name:        "drift_accept",
		Annotations: destructive("Accept drift", false),
		Description: "Record the live object as its new desired state, keeping the changes listed in drift.fields. Only the backup changes, never the cluster. For a missing object this stops reporting it as missing. Ask the user first: the previous desired state is not kept. Send drift.generation and drift.liveVersion exactly as returned; on DRIFT_DETECTED show the current drift to the user again.",
	}, action(drift.OnDriftAccept))

	mcp.AddTool(s, &mcp.Tool{
		Name:        "drift_adopt",
		Annotations: additive("Adopt namespace into desired state", true),
		Description: "Record the current state of every Capp, ConfigMap and Secret in a namespace that has no desired state yet (drift state unmanaged). It never replaces an existing desired state and can be repeated. Objects are taken as they are, including changes made by hand. If it fails partway, the error lists what was adopted; repeat the call to adopt the rest.",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in driftAdoptInput) (*mcp.CallToolResult, drift.AdoptResponse, error) {
		c, err := be.Client(ctx)
		if err != nil {
			return nil, drift.AdoptResponse{}, err
		}
		path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/drift/adopt", url.PathEscape(in.Cluster), url.PathEscape(in.Namespace))
		var out drift.AdoptResponse
		if err := c.Post(ctx, path, nil, &out); err != nil {
			return nil, drift.AdoptResponse{}, err
		}
		return nil, out, nil
	})
}
