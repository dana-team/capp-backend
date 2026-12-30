package resource

import "github.com/spf13/cobra"

// ResourceCommand is implemented by each resource type the CLI exposes.
// Adding a new resource: implement this interface and call registry.Register
// in cmd/cappctl/main.go. No other files need to change.
type ResourceCommand interface {
	// Name returns the resource argument (e.g. "capps").
	Name() string
	// Aliases returns accepted short-forms (e.g. ["capp", "ca"]).
	Aliases() []string
	// RegisterGetCommand attaches the get sub-command to parent.
	RegisterGetCommand(parent *cobra.Command)
	// RegisterCreateCommand attaches the create sub-command to parent.
	RegisterCreateCommand(parent *cobra.Command)
	// RegisterUpdateCommand attaches the update sub-command to parent.
	RegisterUpdateCommand(parent *cobra.Command)
	// RegisterDeleteCommand attaches the delete sub-command to parent.
	RegisterDeleteCommand(parent *cobra.Command)
	// RegisterMigrateCommand attaches the migrate sub-command to parent.
	RegisterMigrateCommand(parent *cobra.Command)
	// RegisterRollbackCommand attaches the rollback sub-command to parent.
	RegisterRollbackCommand(parent *cobra.Command)
	// RegisterRolloutCommand attaches the rollout sub-command to parent.
	RegisterRolloutCommand(parent *cobra.Command)
	// RegisterDriftCommand attaches the drift revert and drift accept sub-commands.
	RegisterDriftCommand(revert, accept *cobra.Command)
}

// Rotator is implemented by a ResourceCommand that has a rotate sub-command
// (a resource with a credential that can be replaced, such as robots). It is
// optional so that resources without one need no no-op method.
type Rotator interface {
	// RegisterRotateCommand attaches the rotate sub-command to parent.
	RegisterRotateCommand(parent *cobra.Command)
}

// Registry holds all registered ResourceCommands.
type Registry struct {
	handlers []ResourceCommand
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry { return &Registry{} }

// Register adds h to the registry.
func (r *Registry) Register(h ResourceCommand) {
	r.handlers = append(r.handlers, h)
}

// MountAll attaches each handler's commands to the seven verb parents.
func (r *Registry) MountAll(get, create, update, delete, migrate, rollback, rollout *cobra.Command) {
	for _, h := range r.handlers {
		h.RegisterGetCommand(get)
		h.RegisterCreateCommand(create)
		h.RegisterUpdateCommand(update)
		h.RegisterDeleteCommand(delete)
		h.RegisterMigrateCommand(migrate)
		h.RegisterRollbackCommand(rollback)
		h.RegisterRolloutCommand(rollout)
	}
}

// MountDrift attaches each handler's drift commands.
func (r *Registry) MountDrift(revert, accept *cobra.Command) {
	for _, h := range r.handlers {
		h.RegisterDriftCommand(revert, accept)
	}
}

// MountRotate attaches the rotate command of each handler that implements Rotator.
func (r *Registry) MountRotate(rotate *cobra.Command) {
	for _, h := range r.handlers {
		if rot, ok := h.(Rotator); ok {
			rot.RegisterRotateCommand(rotate)
		}
	}
}

// Invoker is implemented by resources that can be called.
type Invoker interface{ RegisterInvokeCommand(parent *cobra.Command) }

// MountInvoke attaches invoke commands.
func (r *Registry) MountInvoke(parent *cobra.Command) {
	for _, h := range r.handlers {
		if v, ok := h.(Invoker); ok {
			v.RegisterInvokeCommand(parent)
		}
	}
}

// LogReader is implemented by resources whose logs can be read.
type LogReader interface{ RegisterLogsCommand(parent *cobra.Command) }

// MountLogs attaches logs commands.
func (r *Registry) MountLogs(parent *cobra.Command) {
	for _, h := range r.handlers {
		if v, ok := h.(LogReader); ok {
			v.RegisterLogsCommand(parent)
		}
	}
}

// Rebuilder is implemented by resources that support explicit rebuild requests.
type Rebuilder interface{ RegisterRebuildCommand(parent *cobra.Command) }

// MountRebuild attaches rebuild commands.
func (r *Registry) MountRebuild(parent *cobra.Command) {
	for _, h := range r.handlers {
		if v, ok := h.(Rebuilder); ok {
			v.RegisterRebuildCommand(parent)
		}
	}
}
