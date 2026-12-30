package cfunc

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/output"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/dana-team/capp-backend/internal/cli/utils"
	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
)

const shortCommitLength = 8

var functionColumns = []output.Column[api.FunctionResponse]{
	{Header: nameHeader, Value: func(f api.FunctionResponse) string { return f.Name }},
	{Header: "NAMESPACE", Value: func(f api.FunctionResponse) string { return f.Namespace }},
	{Header: "POOL", Value: func(f api.FunctionResponse) string { return f.Pool }},
	{Header: "BUILD", Value: func(f api.FunctionResponse) string { return f.Build.Status }},
	{Header: "TRIGGERS", Value: triggers},
	{Header: "COMMIT", Value: func(f api.FunctionResponse) string {
		return f.Source.Commit[:min(shortCommitLength, len(f.Source.Commit))]
	}},
	{Header: "AGE", Value: func(f api.FunctionResponse) string { return utils.Age(f.CreatedAt) }},
	{Header: "SOURCE", Value: func(f api.FunctionResponse) string { return f.Source.URL }, Wide: true},
	{Header: "CONDITIONS", Value: func(f api.FunctionResponse) string { return conditions(f.Status.Conditions) }, Wide: true},
}

func triggers(f api.FunctionResponse) string {
	parts := make([]string, 0, len(f.Triggers))
	for _, t := range f.Triggers {
		parts = append(parts, fmt.Sprintf("%s(%s)", t.Name, t.Type))
	}
	return strings.Join(parts, ", ")
}

type functionHandler struct {
	*handler[api.FunctionRequest, api.FunctionResponse]
}

var (
	_ resource.Invoker   = (*functionHandler)(nil)
	_ resource.LogReader = (*functionHandler)(nil)
)

// NewFunctions returns the command handler for cfunc functions.
func NewFunctions(state *root.State) resource.ResourceCommand {
	return &functionHandler{&handler[api.FunctionRequest, api.FunctionResponse]{
		state: state, name: "functions", kind: "function", aliases: []string{"function", "fn"}, columns: functionColumns,
		fileHelp: "pool and source.url are required. The backend clones the code before it answers, which can take a minute; a build runs after that, so check it with `cappctl get functions <name>`.",
		open: func(c *client.Client, cluster, namespace string) *client.Cfunc[api.FunctionRequest, api.FunctionResponse] {
			return client.NewFunctions(c, cluster, namespace).Cfunc
		},
		reqName:  func(r *api.FunctionRequest) *string { return &r.Name },
		itemName: func(f api.FunctionResponse) string { return f.Name },
	}}
}

func (h *functionHandler) functions() (*client.Functions, error) {
	if err := requireTarget(h.state); err != nil {
		return nil, err
	}
	return client.NewFunctions(h.state.Client, h.state.Cluster, h.state.Namespace), nil
}

// RegisterInvokeCommand attaches invoke.
func (h *functionHandler) RegisterInvokeCommand(parent *cobra.Command) {
	var (
		req     api.FunctionTestRequest
		data    string
		headers []string
	)
	cmd := &cobra.Command{
		Use:     h.use(),
		Aliases: h.aliases,
		Short:   "Send one HTTP request to a function and print the answer",
		Long: "Send one HTTP request to a function through one of its http triggers.\n" +
			"The answer's body goes to stdout and its status to stderr; -o wide adds the headers, and -o json or yaml prints everything to stdout.\n" +
			"An error status from the function is an answer, not a failure of the command.",
		Example: `  cappctl invoke functions hello
  cappctl invoke functions hello -X POST -H "Content-Type: application/json" -d '{"name":"dana"}'
  cappctl invoke functions hello -X PUT -d @body.json --trigger api`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := h.functions()
			if err != nil {
				return err
			}
			if req.Headers, err = parseHeaders(headers); err != nil {
				return err
			}
			if req.Body, err = readBody(cmd.InOrStdin(), data); err != nil {
				return err
			}
			resp, err := c.Invoke(cmd.Context(), args[0], req)
			if err != nil {
				return err
			}
			return h.renderAnswer(cmd.OutOrStdout(), cmd.ErrOrStderr(), resp)
		},
	}
	cmd.Flags().StringVarP(&req.Method, "method", "X", "", "HTTP method, one the trigger serves (default: the trigger's first method)")
	cmd.Flags().StringVarP(&data, "data", "d", "", "request body, @FILE to read it from a file, or @- for stdin")
	cmd.Flags().StringArrayVarP(&headers, "header", "H", nil, `request header "Name: value" (repeatable)`)
	cmd.Flags().StringVar(&req.Trigger, "trigger", "", "http trigger to call (required when the function has more than one)")
	_ = cmd.RegisterFlagCompletionFunc("method", cobra.FixedCompletions(
		[]string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}, cobra.ShellCompDirectiveNoFileComp))
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeNames
}

func parseHeaders(headers []string) (map[string]string, error) {
	parsed := make(map[string]string, len(headers))
	for _, header := range headers {
		name, value, found := strings.Cut(header, ":")
		name = strings.TrimSpace(name)
		if !found || name == "" {
			return nil, fmt.Errorf("invalid --header %q: use \"Name: value\"", header)
		}
		parsed[name] = strings.TrimSpace(value)
	}
	return parsed, nil
}

func readBody(stdin io.Reader, data string) (string, error) {
	file, fromFile := strings.CutPrefix(data, "@")
	if !fromFile {
		return data, nil
	}
	body, err := readInput(stdin, file)
	if err != nil {
		return "", fmt.Errorf("reading the request body: %w", err)
	}
	if !utf8.Valid(body) {
		return "", fmt.Errorf("the request body must be UTF-8 text")
	}
	return string(body), nil
}

func (h *functionHandler) renderAnswer(stdout, stderr io.Writer, resp api.FunctionTestResponse) error {
	if done, err := renderRaw(stdout, h.state.OutputFmt, resp); done {
		return err
	}
	fmt.Fprintf(stderr, "%s %s: %d (%d ms)\n", resp.Method, resp.URL, resp.StatusCode, resp.DurationMs) //nolint:errcheck
	if h.state.OutputFmt == outputWide {
		names := make([]string, 0, len(resp.Headers))
		for name := range resp.Headers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			fmt.Fprintf(stderr, "%s: %s\n", name, resp.Headers[name]) //nolint:errcheck
		}
	}
	if _, err := io.WriteString(stdout, resp.Body); err != nil {
		return err
	}
	if resp.Truncated {
		fmt.Fprintln(stderr, "warning: the body was cut, because it is longer than the backend returns") //nolint:errcheck
	}
	return nil
}

// RegisterLogsCommand attaches logs.
func (h *functionHandler) RegisterLogsCommand(parent *cobra.Command) {
	var lines int
	cmd := &cobra.Command{
		Use:     h.use(),
		Aliases: h.aliases,
		Short:   "Print the recent log of each pod that serves a function",
		Long:    "Print the recent log of each pod that serves a function now, newest pod first. An idle pod is removed together with its log, so only recent calls show.",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := h.functions()
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("lines") && lines < 1 {
				return fmt.Errorf("--lines must be at least 1")
			}
			resp, err := c.Logs(cmd.Context(), args[0], lines)
			if err != nil {
				return err
			}
			return h.renderLogs(cmd.OutOrStdout(), cmd.ErrOrStderr(), resp)
		},
	}
	cmd.Flags().IntVar(&lines, "lines", 0, "lines from the end of each pod's log (default: the backend's, 100)")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeNames
}

func (h *functionHandler) renderLogs(stdout, stderr io.Writer, resp api.FunctionLogsResponse) error {
	if done, err := renderRaw(stdout, h.state.OutputFmt, resp); done {
		return err
	}
	if len(resp.Pods) == 0 {
		fmt.Fprintln(stderr, "No pod serves this function now.") //nolint:errcheck
	}
	for i, pod := range resp.Pods {
		if i > 0 {
			fmt.Fprintln(stdout) //nolint:errcheck
		}
		fmt.Fprintf(stdout, "==> %s <==\n", pod.Pod) //nolint:errcheck
		for _, line := range pod.Lines {
			fmt.Fprintln(stdout, line) //nolint:errcheck
		}
	}
	return nil
}
