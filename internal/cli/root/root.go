package root

import (
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/config"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/pkg/clientversion"
)

// State holds resolved runtime values shared across all sub-commands.
// It is populated by PersistentPreRunE before any resource command runs.
// Auth and context commands annotate themselves with skipAuthAnnotation
// and load config directly.
type State struct {
	Cfg       *config.Config
	CfgPath   string
	ActiveCtx *config.Context
	Client    *client.Client
	Token     string
	OutputFmt string
	Cluster   string
	Namespace string

	// Version is the cappctl build version. Clients from NewClient send it to
	// the backend, which warns when it is at least one minor release behind.
	Version string

	// Stderr receives backend warnings. PersistentPreRunE sets it to the
	// command's error stream when nil; nil at print time means os.Stderr.
	Stderr io.Writer

	// warned holds warnings already printed by this process.
	warned map[string]bool
}

// NewClient returns a backend client that identifies itself as cappctl at
// s.Version and prints each distinct backend warning (such as an upgrade
// notice) once to s.Stderr. Use it for every request cappctl makes so that
// outdated CLIs are told to upgrade.
func (s *State) NewClient(server, token string, insecure bool) *client.Client {
	return client.New(server, token, insecure).WithClientVersion(clientversion.Cappctl, s.Version, s.printWarning)
}

func (s *State) printWarning(msg string) {
	if s.warned[msg] {
		return
	}
	if s.warned == nil {
		s.warned = map[string]bool{}
	}
	s.warned[msg] = true

	w := s.Stderr
	if w == nil {
		w = os.Stderr
	}
	fmt.Fprintf(w, "warning: %s\n", msg) //nolint:errcheck
}

const skipAuthAnnotation = "cappctl/skip-auth"

// New builds the root cobra command, registers verb commands, and wires the registry.
// state must be a non-nil pointer; PersistentPreRunE will fill it before commands run.
func New(state *State, registry *resource.Registry) *cobra.Command {
	var (
		cfgPath   string
		ctxName   string
		server    string
		token     string
		cluster   string
		namespace string
		outputFmt string
		insecure  bool
	)

	root := &cobra.Command{
		Use:          "cappctl",
		Short:        "CLI for the CAPP backend API",
		SilenceUsage: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if state.Stderr == nil {
				state.Stderr = cmd.ErrOrStderr()
			}

			path := cfgPath
			if path == "" {
				path = config.DefaultPath()
			}
			state.CfgPath = path

			cfg, err := config.Load(path)
			if err != nil {
				return fmt.Errorf("loading config: %w", err)
			}
			state.Cfg = cfg

			// Auth/context commands only need config loaded, not a client.
			if cmd.Annotations[skipAuthAnnotation] == "true" {
				return nil
			}

			// Resolution order: flag > env var > active context.
			resolvedServer := firstNonEmpty(server, os.Getenv("CAPP_SERVER"))
			resolvedToken := firstNonEmpty(token, os.Getenv("CAPP_TOKEN"))
			resolvedCluster := firstNonEmpty(cluster, os.Getenv("CAPP_CLUSTER"))
			resolvedNamespace := firstNonEmpty(namespace, os.Getenv("CAPP_NAMESPACE"))

			if resolvedServer == "" || resolvedToken == "" {
				var err error
				resolvedServer, resolvedToken, resolvedCluster, resolvedNamespace, err =
					resolveFromContext(cmd, cfg, state, ctxName, insecure,
						resolvedServer, resolvedToken, resolvedCluster, resolvedNamespace)
				if err != nil {
					return err
				}
			}

			if resolvedServer == "" {
				return fmt.Errorf("no server configured; use --server, set CAPP_SERVER, or run 'cappctl login'")
			}
			if resolvedToken == "" {
				return fmt.Errorf("no token available; run 'cappctl login' or pass --token / CAPP_TOKEN")
			}

			switch outputFmt {
			case "", "table", "wide", "json", "yaml":
				// valid
			default:
				return fmt.Errorf("invalid output format %q: must be one of table|wide|json|yaml", outputFmt)
			}

			state.Client = state.NewClient(resolvedServer, resolvedToken, insecure)
			state.Token = resolvedToken
			state.OutputFmt = outputFmt
			state.Cluster = resolvedCluster
			state.Namespace = resolvedNamespace
			return nil
		},
	}

	pf := root.PersistentFlags()
	pf.StringVar(&cfgPath, "config", "", "config file (default: ~/.config/cappctl/config.yaml)")
	pf.StringVar(&ctxName, "context", "", "named context to use")
	pf.StringVar(&server, "server", "", "backend URL (env: CAPP_SERVER)")
	pf.StringVar(&token, "token", "", "bearer token (env: CAPP_TOKEN)")
	pf.StringVar(&cluster, "cluster", "", "target cluster (env: CAPP_CLUSTER)")
	pf.StringVar(&namespace, "namespace", "", "target namespace (env: CAPP_NAMESPACE)")
	pf.StringVarP(&outputFmt, "output", "o", "table", "output format: table|wide|json|yaml")
	pf.BoolVar(&insecure, "insecure", false, "skip TLS certificate verification")

	getCmd := &cobra.Command{Use: "get", Short: "Display one or many resources", Args: cobra.MinimumNArgs(1)}
	createCmd := &cobra.Command{Use: "create", Short: "Create a resource", Args: cobra.MinimumNArgs(1)}
	updateCmd := &cobra.Command{Use: "update", Short: "Update a resource", Args: cobra.MinimumNArgs(1)}
	deleteCmd := &cobra.Command{Use: "delete", Short: "Delete a resource", Args: cobra.MinimumNArgs(1)}
	migrateCmd := &cobra.Command{Use: "migrate", Short: "Migrate a resource to another cluster or namespace", Args: cobra.MinimumNArgs(1)}
	rollbackCmd := &cobra.Command{Use: "rollback", Short: "Roll a resource back to a previous revision", Args: cobra.MinimumNArgs(1)}
	rolloutCmd := &cobra.Command{Use: "rollout", Short: "Manage a staged rollout of a resource", Args: cobra.MinimumNArgs(1)}
	rotateCmd := &cobra.Command{Use: "rotate", Short: "Replace the token of a resource", Args: cobra.MinimumNArgs(1)}

	rebuildCmd := &cobra.Command{Use: "rebuild", Short: "Request a resource rebuild", Args: cobra.MinimumNArgs(1)}

	invokeCmd := &cobra.Command{Use: "invoke", Short: "Call a resource and print its answer", Args: cobra.MinimumNArgs(1)}
	logsCmd := &cobra.Command{Use: "logs", Short: "Print the recent logs of a resource", Args: cobra.MinimumNArgs(1)}

	driftCmd, revertCmd, acceptCmd := newDriftCommand(state)

	registry.MountAll(getCmd, createCmd, updateCmd, deleteCmd, migrateCmd, rollbackCmd, rolloutCmd)
	registry.MountDrift(revertCmd, acceptCmd)
	registry.MountRotate(rotateCmd)
	registry.MountRebuild(rebuildCmd)
	registry.MountInvoke(invokeCmd)
	registry.MountLogs(logsCmd)
	root.AddCommand(getCmd, createCmd, updateCmd, deleteCmd, migrateCmd, rollbackCmd, rolloutCmd, driftCmd)
	for _, optional := range []*cobra.Command{rebuildCmd, rotateCmd, invokeCmd, logsCmd} {
		if optional.HasSubCommands() {
			root.AddCommand(optional)
		}
	}

	return root
}

// SkipAuthAnnotation returns the annotation map that marks a command as not
// requiring API authentication (used by login/logout/context commands).
func SkipAuthAnnotation() map[string]string {
	return map[string]string{skipAuthAnnotation: "true"}
}

// firstNonEmpty returns the first non-empty string from vals.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// resolveFromContext fills missing server/token/cluster/namespace from the active or named context.
func resolveFromContext(
	cmd *cobra.Command, cfg *config.Config, state *State, ctxName string, insecure bool,
	server, token, cluster, namespace string,
) (string, string, string, string, error) {
	activeCtx, err := lookupContext(cfg, ctxName)
	if err != nil {
		return "", "", "", "", err
	}
	state.ActiveCtx = activeCtx

	if server == "" {
		server = activeCtx.Server
	}
	if cluster == "" {
		cluster = activeCtx.Cluster
	}
	if namespace == "" {
		namespace = activeCtx.Namespace
	}
	if token == "" {
		token, err = maybeRefresh(cmd, state, activeCtx, insecure)
		if err != nil {
			return "", "", "", "", err
		}
	}
	return server, token, cluster, namespace, nil
}

// lookupContext returns the named context or the active context from config.
func lookupContext(cfg *config.Config, ctxName string) (*config.Context, error) {
	if ctxName != "" {
		ctx, ok := cfg.GetContext(ctxName)
		if !ok {
			return nil, fmt.Errorf("context %q not found", ctxName)
		}
		return ctx, nil
	}
	return cfg.ActiveContext()
}

// maybeRefresh rejects expired LDAP tokens without refreshing them. Other modes
// retain automatic refresh within 30 seconds of expiry, saving successful
// refreshes to state.Cfg at state.CfgPath.
func maybeRefresh(cmd *cobra.Command, state *State, ctx *config.Context, insecure bool) (string, error) {
	if ctx.Token == "" {
		return "", nil
	}
	if ctx.AuthMode == "ldap" {
		if !ctx.TokenExpiresAt.IsZero() && !time.Now().Before(ctx.TokenExpiresAt) {
			return "", fmt.Errorf("LDAP access token expired; run cappctl login again")
		}
		return ctx.Token, nil
	}
	if ctx.RefreshToken != "" && ctx.TokenExpiresAt.IsZero() {
		fmt.Fprintln(os.Stderr, "warning: refresh token set but token expiry unknown; skipping refresh") //nolint:errcheck
		return ctx.Token, nil
	}
	if ctx.RefreshToken == "" || ctx.TokenExpiresAt.IsZero() {
		return ctx.Token, nil
	}
	if time.Until(ctx.TokenExpiresAt) > 30*time.Second {
		return ctx.Token, nil
	}

	type refreshReq struct {
		RefreshToken string `json:"refreshToken"`
	}

	refreshClient := state.NewClient(ctx.Server, "", insecure)
	var pair client.TokenPair
	if err := refreshClient.Post(cmd.Context(), "/api/v1/auth/refresh", refreshReq{RefreshToken: ctx.RefreshToken}, &pair); err != nil {
		return "", fmt.Errorf("refreshing token: %w", err)
	}

	ctx.Token = pair.AccessToken
	ctx.RefreshToken = pair.RefreshToken
	ctx.TokenExpiresAt = pair.ExpiresAt
	state.Cfg.UpsertContext(*ctx)
	if err := config.Save(state.CfgPath, state.Cfg); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not save refreshed token: %v\n", err) //nolint:errcheck
	}
	return pair.AccessToken, nil
}
