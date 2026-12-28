// Package imagebuilds implements cappctl ImageBuild lifecycle commands.
package imagebuilds

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/output"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	api "github.com/dana-team/capp-backend/pkg/api/imagebuilds"
)

const (
	outputJSON  = "json"
	outputYAML  = "yaml"
	useWithName = "imagebuilds <name>"
)

type handler struct{ state *root.State }

// New returns the ImageBuild command handler.
func New(state *root.State) resource.ResourceCommand { return &handler{state: state} }
func (h *handler) Name() string                      { return "imagebuilds" }
func (h *handler) Aliases() []string                 { return []string{"imagebuild"} }
func (h *handler) target() (*client.ImageBuilds, error) {
	if h.state.Cluster == "" {
		return nil, fmt.Errorf("--cluster is required (or set it in your context)")
	}
	if h.state.Namespace == "" {
		return nil, fmt.Errorf("--namespace is required (or set it in your context)")
	}
	return client.NewImageBuilds(h.state.Client, h.state.Cluster, h.state.Namespace), nil
}
func (h *handler) RegisterGetCommand(parent *cobra.Command) {
	var allNamespaces bool
	cmd := &cobra.Command{Use: "imagebuilds [name]", Aliases: h.Aliases(), Short: "List or inspect ImageBuilds", Long: "List or inspect ImageBuilds. Without a name and without --namespace, or with --all-namespaces, it lists the ImageBuilds of every namespace you can read.", Args: cobra.MaximumNArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 && (allNamespaces || h.state.Namespace == "") {
			if h.state.Cluster == "" {
				return fmt.Errorf("--cluster is required (or set it in your context)")
			}
			list, err := client.ListAllImageBuilds(cmd.Context(), h.state.Client, h.state.Cluster)
			if err != nil {
				return err
			}
			return h.render(cmd.OutOrStdout(), list.Items, list)
		}
		if allNamespaces {
			return fmt.Errorf("--all-namespaces cannot be combined with an ImageBuild name")
		}
		c, err := h.target()
		if err != nil {
			return err
		}
		if len(args) > 0 {
			item, err := c.Get(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return h.render(cmd.OutOrStdout(), []api.Response{item}, item)
		}
		list, err := c.List(cmd.Context())
		if err != nil {
			return err
		}
		return h.render(cmd.OutOrStdout(), list.Items, list)
	}}
	cmd.Flags().BoolVarP(&allNamespaces, "all-namespaces", "A", false, "list across all namespaces")
	parent.AddCommand(cmd)
}
func (h *handler) RegisterCreateCommand(parent *cobra.Command) { h.registerWrite(parent, false) }
func (h *handler) RegisterUpdateCommand(parent *cobra.Command) { h.registerWrite(parent, true) }
func (h *handler) registerWrite(parent *cobra.Command, update bool) {
	var file string
	verb := "Create"
	if update {
		verb = "Replace"
	}
	cmd := &cobra.Command{Use: useWithName, Aliases: h.Aliases(), Short: verb + " ImageBuild intent from a JSON or YAML file", Long: verb + " ImageBuild intent from a JSON or YAML file containing name and spec. Update replaces the entire spec, clearing omitted fields. Secret references contain names only. OnPush and annotation rebuild requests are mutually exclusive; OnPush pins the source revision and output tag to the pushed commit SHA.", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, err := h.target()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		var req api.Request
		if err = yaml.UnmarshalStrict(data, &req); err != nil {
			return fmt.Errorf("reading ImageBuild intent: %w", err)
		}
		if req.Name != "" && req.Name != args[0] {
			return fmt.Errorf("file name does not match argument %q", args[0])
		}
		req.Name = args[0]
		var item api.Response
		if update {
			item, err = c.Update(cmd.Context(), args[0], req)
		} else {
			item, err = c.Create(cmd.Context(), req)
		}
		if err != nil {
			return err
		}
		return h.render(cmd.OutOrStdout(), []api.Response{item}, item)
	}}
	cmd.Flags().StringVarP(&file, "file", "f", "", "JSON or YAML intent file (required)")
	_ = cmd.MarkFlagRequired("file")
	parent.AddCommand(cmd)
}
func (h *handler) RegisterDeleteCommand(parent *cobra.Command) {
	parent.AddCommand(&cobra.Command{Use: useWithName, Aliases: h.Aliases(), Short: "Delete an ImageBuild", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, err := h.target()
		if err != nil {
			return err
		}
		if err = c.Delete(cmd.Context(), args[0]); err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "ImageBuild %q deleted.\n", args[0])
		return err
	}})
}

// RegisterRebuildCommand attaches the separate rebuild action.
func (h *handler) RegisterRebuildCommand(parent *cobra.Command) {
	var tag string
	cmd := &cobra.Command{Use: useWithName, Aliases: h.Aliases(), Short: "Request an ImageBuild rebuild", Long: "Request a rebuild with an output tag. Acceptance does not mean the build has started or completed. OnPush and annotation rebuild requests are mutually exclusive; OnPush pins source revision and output tag to the pushed commit SHA.", Args: cobra.ExactArgs(1), RunE: func(cmd *cobra.Command, args []string) error {
		c, err := h.target()
		if err != nil {
			return err
		}
		if tag == "" {
			return fmt.Errorf("--tag is required")
		}
		result, err := c.Rebuild(cmd.Context(), args[0], tag)
		if err != nil {
			return err
		}
		switch h.state.OutputFmt {
		case outputJSON:
			return output.PrintJSON(cmd.OutOrStdout(), result)
		case outputYAML:
			return output.PrintYAML(cmd.OutOrStdout(), result)
		default:
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Rebuild request accepted for %q (tag %s).\n", args[0], tag)
			return err
		}
	}}
	cmd.Flags().StringVar(&tag, "tag", "", "output tag (required)")
	_ = cmd.MarkFlagRequired("tag")
	parent.AddCommand(cmd)
}
func (h *handler) RegisterMigrateCommand(*cobra.Command)               {}
func (h *handler) RegisterRollbackCommand(*cobra.Command)              {}
func (h *handler) RegisterRolloutCommand(*cobra.Command)               {}
func (h *handler) RegisterDriftCommand(*cobra.Command, *cobra.Command) {}
func (h *handler) render(w io.Writer, items []api.Response, raw any) error {
	switch h.state.OutputFmt {
	case outputJSON:
		return output.PrintJSON(w, raw)
	case outputYAML:
		return output.PrintYAML(w, raw)
	}
	cols := []output.Column[api.Response]{
		{Header: "NAME", Value: func(r api.Response) string { return r.Name }},
		{Header: "NAMESPACE", Value: func(r api.Response) string { return r.Namespace }},
		{Header: "SOURCE", Value: func(r api.Response) string { return nested(r.Spec, "source", "git", "url") }},
		{Header: "OUTPUT", Value: func(r api.Response) string { return nested(r.Spec, "output", "image") }},
		{Header: "CONDITIONS", Value: func(r api.Response) string {
			var parts []string
			if conditions, ok := r.Status["conditions"].([]any); ok {
				for _, v := range conditions {
					if m, ok := v.(map[string]any); ok {
						parts = append(parts, fmt.Sprintf("%v=%v", m["type"], m["status"]))
					}
				}
			}
			return strings.Join(parts, ", ")
		}},
		{Header: "LATEST IMAGE", Value: func(r api.Response) string {
			if v, ok := r.Status["latestImage"]; ok {
				return fmt.Sprint(v)
			}
			return ""
		}},
	}
	output.PrintTable(w, cols, items, h.state.OutputFmt == "wide")
	for _, item := range items {
		for _, warning := range item.Warnings {
			if _, err := fmt.Fprintf(w, "warning: %v\n", warning); err != nil {
				return err
			}
		}
	}
	return nil
}
func nested(m map[string]any, keys ...string) string {
	var v any = m
	for _, key := range keys {
		obj, ok := v.(map[string]any)
		if !ok {
			return ""
		}
		v = obj[key]
	}
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
