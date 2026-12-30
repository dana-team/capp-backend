// Package driftcmd holds the drift handling shared by the resources that have
// a desired state: the --on-drift flag and the drift revert/accept commands.
package driftcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/dana-team/capp-backend/internal/cli/utils"
	"github.com/dana-team/capp-backend/pkg/api/drift"
)

const flagName = "on-drift"

// Resource describes the resource the commands act on.
type Resource struct {
	State      *root.State
	Kind       string // as shown to the user, e.g. "Capp"
	Collection string // command argument and URL segment, e.g. "capps"
	Aliases    []string
	Complete   func(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective)
}

// AddFlag adds --on-drift to an update command of kind.
func AddFlag(cmd *cobra.Command, v *string, kind string) {
	cmd.Flags().StringVar(v, flagName, "", fmt.Sprintf("what to do when the %s differs from its desired state: accept (keep the live changes) or revert (discard them); without it the command fails", kind))
}

// Validate checks the value of --on-drift.
func Validate(onDrift string) error {
	switch onDrift {
	case "", drift.OnDriftAccept, drift.OnDriftRevert:
		return nil
	}
	return fmt.Errorf("--%s must be %s or %s", flagName, drift.OnDriftAccept, drift.OnDriftRevert)
}

// Query returns the query string that carries onDrift.
func Query(onDrift string) string {
	if onDrift == "" {
		return ""
	}
	return "?onDrift=" + onDrift
}

// Post sends a revert or accept for the drift the user saw.
func Post(ctx context.Context, c *client.Client, path, action string, seen *drift.Drift) error {
	request := drift.ActionRequest{Generation: seen.Generation, LiveVersion: seen.LiveVersion}
	return c.Post(ctx, path+"/drift/"+action, request, nil)
}

// Explain adds the differences to the error of a refused update.
func Explain(err error, kind string) error {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		return err
	}
	current := apiErr.Drift()
	if current == nil || current.State != drift.StateChanged {
		return err
	}
	return fmt.Errorf("the %s differs from its desired state:\n%srepeat with --%s=%s to keep the live changes, or --%s=%s to discard them",
		kind, describe(current), flagName, drift.OnDriftAccept, flagName, drift.OnDriftRevert)
}

// State returns the drift state for a table column.
func State(d *drift.Drift) string {
	if d == nil {
		return ""
	}
	return d.State
}

// Register attaches `drift revert` and `drift accept` for the resource.
func Register(revert, accept *cobra.Command, r Resource) {
	r.register(revert, drift.OnDriftRevert,
		fmt.Sprintf("Make the cluster match the desired state of the %s", r.Kind),
		"Overwrite the live %s %q with its desired state?")
	r.register(accept, drift.OnDriftAccept,
		fmt.Sprintf("Make the desired state of the %s match the cluster", r.Kind),
		"Replace the desired state of %s %q with what is live?")
}

func (r Resource) register(parent *cobra.Command, action, short, question string) {
	var skipConfirm bool
	cmd := &cobra.Command{
		Use:     r.Collection + " <name>",
		Aliases: r.Aliases,
		Short:   short,
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if r.State.Cluster == "" {
				return fmt.Errorf("--cluster is required")
			}
			if r.State.Namespace == "" {
				return fmt.Errorf("--namespace is required")
			}
			path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/%s/%s", r.State.Cluster, r.State.Namespace, r.Collection, args[0])
			current, err := r.read(cmd.Context(), path)
			if err != nil {
				return err
			}
			if current.State == drift.StateInSync {
				fmt.Fprintf(cmd.OutOrStdout(), "%s %q has not drifted.\n", r.Kind, args[0]) //nolint:errcheck
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %q is %s.\n%s", r.Kind, args[0], current.State, describe(current)) //nolint:errcheck
			if !skipConfirm && !utils.Confirm(cmd.InOrStdin(), cmd.OutOrStdout(), fmt.Sprintf(question, r.Kind, args[0])) {
				return nil
			}
			if err := Post(cmd.Context(), r.State.Client, path, action, current); err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), "Done.") //nolint:errcheck
			return nil
		},
	}
	cmd.Flags().BoolVarP(&skipConfirm, "yes", "y", false, "skip confirmation prompt")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = r.Complete
}

// read returns an object's drift, which the error carries when it is missing.
func (r Resource) read(ctx context.Context, path string) (*drift.Drift, error) {
	var object struct {
		Drift *drift.Drift `json:"drift"`
	}
	err := r.State.Client.Get(ctx, path, &object)
	var apiErr *client.APIError
	if errors.As(err, &apiErr) && apiErr.Drift() != nil {
		return apiErr.Drift(), nil
	}
	if err != nil {
		return nil, err
	}
	if object.Drift == nil {
		return nil, fmt.Errorf("the backend reports no drift for this %s; desired state may be disabled", r.Kind)
	}
	if object.Drift.State == drift.StateUnavailable {
		return nil, errors.New("the desired state store is unavailable")
	}
	return object.Drift, nil
}

func describe(d *drift.Drift) string {
	var b strings.Builder
	for _, field := range d.Fields {
		fmt.Fprintf(&b, "  %s: desired %s, live %s\n", field.Path, describeValue(field.Desired), describeValue(field.Live))
	}
	return b.String()
}

func describeValue(v any) string {
	if v == nil {
		return "(unset)"
	}
	return fmt.Sprintf("%v", v)
}
