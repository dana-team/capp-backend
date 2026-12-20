// Package robots implements the cappctl commands that manage robot tokens:
// long-lived, namespace-scoped bearer tokens for CI in backend-policy mode.
//
// A token is returned only by create and rotate, once. Both commands print
// the token, and nothing else, to stdout so that a script can capture it
// (TOKEN=$(cappctl create robots deployer --role editor)); every other line
// goes to stderr. With --output json or yaml the whole response, token
// included, goes to stdout.
package robots

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/config"
	"github.com/dana-team/capp-backend/internal/cli/output"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/dana-team/capp-backend/internal/cli/utils"
	apitypes "github.com/dana-team/capp-backend/pkg/api/robots"
	"github.com/dana-team/capp-backend/pkg/clientversion"
)

const (
	outputJSON  = "json"
	outputYAML  = "yaml"
	useWithName = "robots <name>"

	statusActive   = "active"
	statusExpired  = "expired"
	statusOrphaned = "orphaned"
)

// ── Table column definitions ──────────────────────────────────────────────────

var tableCols = []output.Column[apitypes.Robot]{
	{Header: "NAME", Value: func(r apitypes.Robot) string { return r.Name }},
	{Header: "ROLE", Value: func(r apitypes.Robot) string { return r.Role }},
	{Header: "STATUS", Value: status},
	{Header: "EXPIRES", Value: func(r apitypes.Robot) string { return day(r.ExpiresAt) }},
	{Header: "AGE", Value: func(r apitypes.Robot) string { return utils.Age(r.CreatedAt) }},
	{Header: "CREATED BY", Value: func(r apitypes.Robot) string { return r.CreatedBy }, Wide: true},
	{Header: "DESCRIPTION", Value: func(r apitypes.Robot) string { return r.Description }, Wide: true},
}

// status is the robot's state in one word. Orphaned wins over expired,
// because an orphaned robot grants nothing even after a rotate.
func status(r apitypes.Robot) string {
	switch {
	case r.Orphaned:
		return statusOrphaned
	case r.Expired:
		return statusExpired
	default:
		return statusActive
	}
}

// day shortens an RFC3339 timestamp to its UTC date; anything else is shown as is.
func day(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ts
	}
	return t.UTC().Format(time.DateOnly)
}

// ── Handler ───────────────────────────────────────────────────────────────────

type handler struct{ state *root.State }

// New returns a ResourceCommand for robots: get, create, delete and rotate.
func New(state *root.State) resource.ResourceCommand { return &handler{state: state} }

var _ resource.Rotator = (*handler)(nil)

func (h *handler) Name() string      { return "robots" }
func (h *handler) Aliases() []string { return []string{"robot"} }

// target returns the cluster and namespace every robot command needs.
func (h *handler) target() (cluster, namespace string, err error) {
	if h.state.Cluster == "" {
		return "", "", fmt.Errorf("--cluster is required (or set it in your context)")
	}
	if h.state.Namespace == "" {
		return "", "", fmt.Errorf("--namespace is required (or set it in your context)")
	}
	return h.state.Cluster, h.state.Namespace, nil
}

func basePath(cluster, namespace string) string {
	return fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/robots", cluster, namespace)
}

func (h *handler) RegisterGetCommand(parent *cobra.Command) {
	cmd := &cobra.Command{
		Use:     "robots [name]",
		Aliases: h.Aliases(),
		Short:   "List the robots of a namespace or get one by name (tokens are never shown)",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster, ns, err := h.target()
			if err != nil {
				return err
			}
			if len(args) == 1 {
				var item apitypes.Robot
				if err := h.state.Client.Get(cmd.Context(), basePath(cluster, ns)+"/"+args[0], &item); err != nil {
					return err
				}
				return h.render(cmd.OutOrStdout(), []apitypes.Robot{item}, item)
			}
			var list apitypes.RobotListResponse
			if err := h.state.Client.Get(cmd.Context(), basePath(cluster, ns), &list); err != nil {
				return err
			}
			return h.render(cmd.OutOrStdout(), list.Items, list)
		},
	}
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeRobotNames
}

func (h *handler) RegisterCreateCommand(parent *cobra.Command) {
	var (
		role        string
		ttlDays     int
		description string
	)

	cmd := &cobra.Command{
		Use:     useWithName,
		Aliases: h.Aliases(),
		Short:   "Create a robot and print its token once",
		Long: "Create a robot with a viewer or editor role in the namespace and print its token to stdout.\n" +
			"The token is shown only this once; store it in your CI secret store straight away.\n" +
			"If the response is lost, a retry answers 409: rotate the robot to get a new token.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster, ns, err := h.target()
			if err != nil {
				return err
			}
			if role != apitypes.RoleViewer && role != apitypes.RoleEditor {
				return fmt.Errorf("invalid --role %q: must be %s or %s", role, apitypes.RoleViewer, apitypes.RoleEditor)
			}
			req := apitypes.RobotRequest{Name: args[0], Role: role, Description: description}
			if cmd.Flags().Changed("ttl-days") {
				req.TTLDays = &ttlDays
			}

			var resp apitypes.RobotWithToken
			if err := h.state.Client.Post(cmd.Context(), basePath(cluster, ns), req, &resp); err != nil {
				return err
			}
			return h.printToken(cmd, resp, "created")
		},
	}

	cmd.Flags().StringVar(&role, "role", "", "robot role: viewer or editor (required)")
	cmd.Flags().IntVar(&ttlDays, "ttl-days", 0, "token lifetime in days (default: the backend's defaultTTLDays)")
	cmd.Flags().StringVar(&description, "description", "", "free text shown in robot lists, up to 256 characters")
	_ = cmd.MarkFlagRequired("role")
	_ = cmd.RegisterFlagCompletionFunc("role", cobra.FixedCompletions(
		[]string{apitypes.RoleViewer, apitypes.RoleEditor}, cobra.ShellCompDirectiveNoFileComp))
	parent.AddCommand(cmd)
}

func (h *handler) RegisterDeleteCommand(parent *cobra.Command) {
	var skipConfirm bool

	cmd := &cobra.Command{
		Use:     useWithName,
		Aliases: h.Aliases(),
		Short:   "Delete a robot; its token stops working at once",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster, ns, err := h.target()
			if err != nil {
				return err
			}
			name := args[0]
			if !skipConfirm {
				prompt := fmt.Sprintf("Delete robot %q in namespace %q on cluster %q? Its token stops working at once.", name, ns, cluster)
				if !confirm(cmd.InOrStdin(), cmd.OutOrStdout(), prompt) {
					return nil
				}
			}
			if err := h.state.Client.Delete(cmd.Context(), basePath(cluster, ns)+"/"+name, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Robot %q deleted.\n", name) //nolint:errcheck
			return nil
		},
	}

	cmd.Flags().BoolVarP(&skipConfirm, "yes", "y", false, "skip confirmation prompt")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeRobotNames
}

// RegisterRotateCommand attaches rotate robots, which replaces a robot's token.
func (h *handler) RegisterRotateCommand(parent *cobra.Command) {
	var (
		ttlDays     int
		skipConfirm bool
	)

	cmd := &cobra.Command{
		Use:     useWithName,
		Aliases: h.Aliases(),
		Short:   "Issue a new token for a robot and print it once; the old token stops working at once",
		Long: "Issue a new token for a robot and print it to stdout. The old token stops working as soon as\n" +
			"the backend sees the change; there is no overlap, so update the CI secret and rerun the pipeline.\n" +
			"Without --ttl-days the robot keeps its stored lifetime, capped at the backend's maxTTLDays.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster, ns, err := h.target()
			if err != nil {
				return err
			}
			name := args[0]
			if !skipConfirm {
				// The prompt goes to stderr: stdout carries only the token.
				prompt := fmt.Sprintf("Rotate robot %q in namespace %q on cluster %q? Its current token stops working at once.", name, ns, cluster)
				if !confirm(cmd.InOrStdin(), cmd.ErrOrStderr(), prompt) {
					return nil
				}
			}
			// The body is optional: without one the backend reuses the stored lifetime.
			var body any
			if cmd.Flags().Changed("ttl-days") {
				body = apitypes.RotateRequest{TTLDays: &ttlDays}
			}
			var resp apitypes.RobotWithToken
			if err := h.state.Client.Post(cmd.Context(), basePath(cluster, ns)+"/"+name+"/rotate", body, &resp); err != nil {
				return err
			}
			return h.printToken(cmd, resp, "rotated")
		},
	}

	cmd.Flags().IntVar(&ttlDays, "ttl-days", 0, "new token lifetime in days (default: the robot's current lifetime)")
	cmd.Flags().BoolVarP(&skipConfirm, "yes", "y", false, "skip confirmation prompt")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeRobotNames
}

func (h *handler) RegisterUpdateCommand(parent *cobra.Command)        {}
func (h *handler) RegisterMigrateCommand(parent *cobra.Command)       {}
func (h *handler) RegisterRollbackCommand(parent *cobra.Command)      {}
func (h *handler) RegisterRolloutCommand(parent *cobra.Command)       {}
func (h *handler) RegisterDriftCommand(revert, accept *cobra.Command) {}

// ── Helpers ───────────────────────────────────────────────────────────────────

// printToken writes the token of a create or rotate response. In table
// output stdout gets only the token and stderr the rest; in json or yaml
// output the whole response goes to stdout.
func (h *handler) printToken(cmd *cobra.Command, resp apitypes.RobotWithToken, verb string) error {
	stdout, stderr := cmd.OutOrStdout(), cmd.ErrOrStderr()
	switch h.state.OutputFmt {
	case outputJSON:
		if err := output.PrintJSON(stdout, resp); err != nil {
			return err
		}
	case outputYAML:
		if err := output.PrintYAML(stdout, resp); err != nil {
			return err
		}
	default:
		fmt.Fprintf(stderr, "Robot %q (%s) %s in namespace %q on cluster %q; the token expires on %s.\n", //nolint:errcheck
			resp.Name, resp.Role, verb, resp.Namespace, resp.Cluster, day(resp.ExpiresAt))
		fmt.Fprintln(stdout, resp.Token) //nolint:errcheck
	}
	fmt.Fprintln(stderr, "This is the only time the token is shown. Store it in your CI secret store now.") //nolint:errcheck
	return nil
}

func (h *handler) render(w io.Writer, items []apitypes.Robot, raw any) error {
	switch h.state.OutputFmt {
	case outputJSON:
		return output.PrintJSON(w, raw)
	case outputYAML:
		return output.PrintYAML(w, raw)
	case "wide":
		output.PrintTable(w, tableCols, items, true)
	default:
		output.PrintTable(w, tableCols, items, false)
	}
	return nil
}

// confirm writes prompt to w, reads one word from in and reports whether it was y or Y.
func confirm(in io.Reader, w io.Writer, prompt string) bool {
	fmt.Fprintf(w, "%s [y/N] ", prompt) //nolint:errcheck
	var answer string
	fmt.Fscan(in, &answer) //nolint:errcheck
	if answer != "y" && answer != "Y" {
		fmt.Fprintln(w, "Aborted.") //nolint:errcheck
		return false
	}
	return true
}

// completeRobotNames completes robot names from the active context's cluster
// and namespace, the same way capps completes Capp names.
func (h *handler) completeRobotNames(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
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
	cluster := h.state.Cluster
	if cluster == "" {
		cluster = ctx.Cluster
	}
	ns := h.state.Namespace
	if ns == "" {
		ns = ctx.Namespace
	}
	if cluster == "" || ns == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// Identify as cappctl, but print no upgrade warning: stderr output during
	// shell completion corrupts the user's prompt.
	c := client.New(ctx.Server, ctx.Token, false).WithClientVersion(clientversion.Cappctl, h.state.Version, nil)
	var list apitypes.RobotListResponse
	if err := c.Get(cmd.Context(), basePath(cluster, ns), &list); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}
	return names, cobra.ShellCompDirectiveNoFileComp
}
