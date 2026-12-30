// Package cfunc implements the cappctl commands for cfunc: pools, functions,
// and the flavors and sizes a pool can use.
package cfunc

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/config"
	"github.com/dana-team/capp-backend/internal/cli/output"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/dana-team/capp-backend/internal/cli/utils"
	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/dana-team/capp-backend/pkg/clientversion"
)

const (
	outputJSON = "json"
	outputYAML = "yaml"
	outputWide = "wide"

	nameHeader = "NAME"
)

// noCommands holds the verbs no cfunc resource has.
type noCommands struct{}

func (noCommands) RegisterMigrateCommand(*cobra.Command)               {}
func (noCommands) RegisterRollbackCommand(*cobra.Command)              {}
func (noCommands) RegisterRolloutCommand(*cobra.Command)               {}
func (noCommands) RegisterDriftCommand(*cobra.Command, *cobra.Command) {}

// handler implements the verbs that pools and functions share.
type handler[Req, Resp any] struct {
	noCommands
	state    *root.State
	name     string // command argument, e.g. "pools"
	kind     string // as shown to the user, e.g. "pool"
	aliases  []string
	fileHelp string
	columns  []output.Column[Resp]

	open     func(c *client.Client, cluster, namespace string) *client.Cfunc[Req, Resp]
	reqName  func(*Req) *string
	itemName func(Resp) string
}

func (h *handler[Req, Resp]) Name() string      { return h.name }
func (h *handler[Req, Resp]) Aliases() []string { return h.aliases }

func (h *handler[Req, Resp]) use() string { return h.name + " <name>" }

func requireTarget(state *root.State) error {
	if state.Cluster == "" {
		return fmt.Errorf("--cluster is required (or set it in your context)")
	}
	if state.Namespace == "" {
		return fmt.Errorf("--namespace is required (or set it in your context)")
	}
	return nil
}

func (h *handler[Req, Resp]) target() (*client.Cfunc[Req, Resp], error) {
	if err := requireTarget(h.state); err != nil {
		return nil, err
	}
	return h.open(h.state.Client, h.state.Cluster, h.state.Namespace), nil
}

// RegisterGetCommand attaches get.
func (h *handler[Req, Resp]) RegisterGetCommand(parent *cobra.Command) {
	var allNamespaces bool
	cmd := &cobra.Command{
		Use:     h.name + " [name]",
		Aliases: h.aliases,
		Short:   fmt.Sprintf("List cfunc %s or get one by name", h.name),
		Long:    fmt.Sprintf("List cfunc %s or get one by name. Without a name and without --namespace, or with --all-namespaces, it lists the %s of every namespace you can read.", h.name, h.name),
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				if allNamespaces {
					return fmt.Errorf("--all-namespaces cannot be combined with a name")
				}
				c, err := h.target()
				if err != nil {
					return err
				}
				item, err := c.Get(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return h.render(cmd.OutOrStdout(), []Resp{item}, item)
			}
			if h.state.Cluster == "" {
				return fmt.Errorf("--cluster is required (or set it in your context)")
			}
			namespace := h.state.Namespace
			if allNamespaces {
				namespace = ""
			}
			list, err := h.open(h.state.Client, h.state.Cluster, namespace).List(cmd.Context())
			if err != nil {
				return err
			}
			return h.render(cmd.OutOrStdout(), list.Items, list)
		},
	}
	cmd.Flags().BoolVarP(&allNamespaces, "all-namespaces", "A", false, "list across all namespaces")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeNames
}

// RegisterCreateCommand attaches create.
func (h *handler[Req, Resp]) RegisterCreateCommand(parent *cobra.Command) {
	h.registerWrite(parent, "Create", func(ctx context.Context, c *client.Cfunc[Req, Resp], _ string, req Req) (Resp, error) {
		return c.Create(ctx, req)
	})
}

// RegisterUpdateCommand attaches update.
func (h *handler[Req, Resp]) RegisterUpdateCommand(parent *cobra.Command) {
	cmd := h.registerWrite(parent, "Replace", func(ctx context.Context, c *client.Cfunc[Req, Resp], name string, req Req) (Resp, error) {
		return c.Update(ctx, name, req)
	})
	cmd.Long += " The file replaces the whole configuration, so a field left out is reset or cleared."
	cmd.ValidArgsFunction = h.completeNames
}

func (h *handler[Req, Resp]) registerWrite(parent *cobra.Command, verb string, write func(context.Context, *client.Cfunc[Req, Resp], string, Req) (Resp, error)) *cobra.Command {
	var file string
	cmd := &cobra.Command{
		Use:     h.use(),
		Aliases: h.aliases,
		Short:   fmt.Sprintf("%s a cfunc %s from a JSON or YAML file", verb, h.kind),
		Long:    fmt.Sprintf("%s a cfunc %s from a JSON or YAML file. %s", verb, h.kind, h.fileHelp),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := h.target()
			if err != nil {
				return err
			}
			req, err := h.readRequest(cmd.InOrStdin(), file, args[0])
			if err != nil {
				return err
			}
			item, err := write(cmd.Context(), c, args[0], req)
			if err != nil {
				return err
			}
			return h.render(cmd.OutOrStdout(), []Resp{item}, item)
		},
	}
	cmd.Flags().StringVarP(&file, "file", "f", "", `JSON or YAML file, or "-" for stdin (required)`)
	_ = cmd.MarkFlagRequired("file")
	parent.AddCommand(cmd)
	return cmd
}

func (h *handler[Req, Resp]) readRequest(stdin io.Reader, file, name string) (Req, error) {
	var req Req
	data, err := readInput(stdin, file)
	if err != nil {
		return req, err
	}
	if err := yaml.UnmarshalStrict(data, &req); err != nil {
		return req, fmt.Errorf("reading %s file: %w", h.kind, err)
	}
	fileName := h.reqName(&req)
	if *fileName != "" && *fileName != name {
		return req, fmt.Errorf("name %q in the file does not match argument %q", *fileName, name)
	}
	*fileName = name
	return req, nil
}

func readInput(stdin io.Reader, file string) ([]byte, error) {
	if file == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(file)
}

// RegisterDeleteCommand attaches delete.
func (h *handler[Req, Resp]) RegisterDeleteCommand(parent *cobra.Command) {
	var skipConfirm bool
	cmd := &cobra.Command{
		Use:     h.use(),
		Aliases: h.aliases,
		Short:   fmt.Sprintf("Delete a cfunc %s", h.kind),
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := h.target()
			if err != nil {
				return err
			}
			if !skipConfirm {
				prompt := fmt.Sprintf("Delete %s %q in namespace %q on cluster %q?", h.kind, args[0], h.state.Namespace, h.state.Cluster)
				if !utils.Confirm(cmd.InOrStdin(), cmd.OutOrStdout(), prompt) {
					return nil
				}
			}
			if err := c.Delete(cmd.Context(), args[0]); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s %q deleted.\n", strings.ToUpper(h.kind[:1])+h.kind[1:], args[0]) //nolint:errcheck
			return nil
		},
	}
	cmd.Flags().BoolVarP(&skipConfirm, "yes", "y", false, "skip confirmation prompt")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeNames
}

func (h *handler[Req, Resp]) render(w io.Writer, items []Resp, raw any) error {
	if done, err := renderRaw(w, h.state.OutputFmt, raw); done {
		return err
	}
	output.PrintTable(w, h.columns, items, h.state.OutputFmt == outputWide)
	return nil
}

// renderRaw prints v when format is json or yaml and reports whether it did.
func renderRaw(w io.Writer, format string, v any) (bool, error) {
	switch format {
	case outputJSON:
		return true, output.PrintJSON(w, v)
	case outputYAML:
		return true, output.PrintYAML(w, v)
	}
	return false, nil
}

func conditions(items []api.Condition) string {
	parts := make([]string, 0, len(items))
	for _, c := range items {
		parts = append(parts, c.Type+"="+c.Status)
	}
	return strings.Join(parts, ", ")
}

// completeNames completes names from the active context's cluster and namespace.
func (h *handler[Req, Resp]) completeNames(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	ctx, err := cfg.ActiveContext()
	if err != nil || ctx.Server == "" || ctx.Token == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	cluster, namespace := h.state.Cluster, h.state.Namespace
	if cluster == "" {
		cluster = ctx.Cluster
	}
	if namespace == "" {
		namespace = ctx.Namespace
	}
	if cluster == "" || namespace == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// No upgrade warning: stderr output during completion corrupts the prompt.
	c := client.New(ctx.Server, ctx.Token, false).WithClientVersion(clientversion.Cappctl, h.state.Version, nil)
	list, err := h.open(c, cluster, namespace).List(cmd.Context())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, h.itemName(item))
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
