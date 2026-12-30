package cfunc

import (
	"context"
	"io"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/output"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/dana-team/capp-backend/internal/cli/utils"
	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
)

var poolColumns = []output.Column[api.PoolResponse]{
	{Header: nameHeader, Value: func(p api.PoolResponse) string { return p.Name }},
	{Header: "NAMESPACE", Value: func(p api.PoolResponse) string { return p.Namespace }},
	{Header: "FLAVOR", Value: func(p api.PoolResponse) string { return p.Flavor }},
	{Header: "SIZE", Value: func(p api.PoolResponse) string { return p.Size }},
	{Header: "WARM PODS", Value: func(p api.PoolResponse) string { return strconv.Itoa(p.PoolSize) }},
	{Header: "CONDITIONS", Value: func(p api.PoolResponse) string { return conditions(p.Status.Conditions) }},
	{Header: "AGE", Value: func(p api.PoolResponse) string { return utils.Age(p.CreatedAt) }},
	{Header: "IMAGE", Value: func(p api.PoolResponse) string { return p.Image }, Wide: true},
	{Header: "BUILD IMAGE", Value: func(p api.PoolResponse) string {
		if p.Builder == nil {
			return ""
		}
		return p.Builder.Image
	}, Wide: true},
}

// NewPools returns the command handler for cfunc pools.
func NewPools(state *root.State) resource.ResourceCommand {
	return &handler[api.PoolRequest, api.PoolResponse]{
		state: state, name: "pools", kind: "pool", aliases: []string{"pool"}, columns: poolColumns,
		fileHelp: "flavor is required; `cappctl get flavors` and `cappctl get poolsizes` list the values of flavor and size.",
		open:     client.NewPools,
		reqName:  func(r *api.PoolRequest) *string { return &r.Name },
		itemName: func(p api.PoolResponse) string { return p.Name },
	}
}

// names implements get for a list of configured names.
type names struct {
	noCommands
	state   *root.State
	name    string
	aliases []string
	short   string
	fetch   func(context.Context, *client.Client) ([]string, any, error)
}

// NewFlavors returns the command handler for the language runtimes of pools.
func NewFlavors(state *root.State) resource.ResourceCommand {
	return &names{state: state, name: "flavors", aliases: []string{"flavor"}, short: "List the language runtimes a cfunc pool can use",
		fetch: func(ctx context.Context, c *client.Client) ([]string, any, error) {
			list, err := client.CfuncFlavors(ctx, c)
			return list.Items, list, err
		}}
}

// NewPoolSizes returns the command handler for the pod sizes of pools.
func NewPoolSizes(state *root.State) resource.ResourceCommand {
	return &names{state: state, name: "poolsizes", aliases: []string{"poolsize"}, short: "List the pod sizes a cfunc pool can use",
		fetch: func(ctx context.Context, c *client.Client) ([]string, any, error) {
			list, err := client.CfuncSizes(ctx, c)
			return list.Items, list, err
		}}
}

func (n *names) Name() string      { return n.name }
func (n *names) Aliases() []string { return n.aliases }

func (n *names) RegisterGetCommand(parent *cobra.Command) {
	parent.AddCommand(&cobra.Command{
		Use: n.name, Aliases: n.aliases, Short: n.short, Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			items, raw, err := n.fetch(cmd.Context(), n.state.Client)
			if err != nil {
				return err
			}
			return n.render(cmd.OutOrStdout(), items, raw)
		},
	})
}

func (n *names) render(w io.Writer, items []string, raw any) error {
	if done, err := renderRaw(w, n.state.OutputFmt, raw); done {
		return err
	}
	output.PrintTable(w, []output.Column[string]{{Header: nameHeader, Value: func(s string) string { return s }}}, items, false)
	return nil
}

func (*names) RegisterCreateCommand(*cobra.Command) {}
func (*names) RegisterUpdateCommand(*cobra.Command) {}
func (*names) RegisterDeleteCommand(*cobra.Command) {}
