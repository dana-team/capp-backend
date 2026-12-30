package capps

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dana-team/capp-backend/internal/cli/client"
	"github.com/dana-team/capp-backend/internal/cli/config"
	"github.com/dana-team/capp-backend/internal/cli/driftcmd"
	"github.com/dana-team/capp-backend/internal/cli/output"
	"github.com/dana-team/capp-backend/internal/cli/resource"
	"github.com/dana-team/capp-backend/internal/cli/root"
	"github.com/dana-team/capp-backend/internal/cli/utils"
	"github.com/dana-team/capp-backend/pkg/api/boundcapps"
	apitypes "github.com/dana-team/capp-backend/pkg/api/capps"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	"github.com/dana-team/capp-backend/pkg/clientversion"
)

const (
	outputJSON = "json"
	outputYAML = "yaml"
)

// ── Table column definitions ──────────────────────────────────────────────────

var tableCols = []output.Column[apitypes.CappResponse]{
	{Header: "NAME", Value: func(c apitypes.CappResponse) string { return c.Name }},
	{Header: "NAMESPACE", Value: func(c apitypes.CappResponse) string { return c.Namespace }},
	{Header: "IMAGE", Value: imageSource},
	{Header: "STATE", Value: func(c apitypes.CappResponse) string { return c.State }},
	{Header: "METRIC", Value: func(c apitypes.CappResponse) string { return c.ScaleSpec.Metric }},
	{Header: "AGE", Value: func(c apitypes.CappResponse) string { return utils.Age(c.CreatedAt) }},
	{Header: "UID", Value: func(c apitypes.CappResponse) string { return c.UID }, Wide: true},
	{Header: "ROLLOUT", Value: func(c apitypes.CappResponse) string {
		if c.Status.Rollout == nil {
			return ""
		}
		return c.Status.Rollout.Phase
	}, Wide: true},
	{Header: "SELECTED-TAG", Value: func(c apitypes.CappResponse) string {
		if c.Status.ImageUpdate == nil {
			return ""
		}
		return c.Status.ImageUpdate.SelectedTag
	}, Wide: true},
	{Header: "DIGEST", Value: func(c apitypes.CappResponse) string {
		if c.Status.ImageUpdate == nil {
			return ""
		}
		return c.Status.ImageUpdate.ResolvedDigest
	}, Wide: true},
	{Header: "IMAGE-RESOLUTION", Value: imageResolution, Wide: true},
	{Header: "DRIFT", Value: driftState, Wide: true},
	{Header: "RELOAD-ON-CHANGE", Value: func(c apitypes.CappResponse) string {
		return fmt.Sprintf("%t", c.ReloadOnBoundResourceChange)
	}, Wide: true},
}

func imageSource(c apitypes.CappResponse) string {
	if c.ImageUpdate != nil {
		return "tracked"
	}
	return c.Image
}

func imageResolution(c apitypes.CappResponse) string {
	if c.Status.ImageUpdate == nil {
		return ""
	}
	for _, condition := range c.Status.ImageUpdate.Conditions {
		if condition.Type == "ImageUpdateResolved" {
			return condition.Status + ":" + condition.Reason
		}
	}
	return ""
}

// boundRow is one row of `get capps --bound-to`.
type boundRow struct {
	Name   string
	Reload bool
}

var boundCols = []output.Column[boundRow]{
	{Header: "NAME", Value: func(r boundRow) string { return r.Name }},
	{Header: "RELOADS", Value: func(r boundRow) string { return fmt.Sprintf("%t", r.Reload) }},
}

// ── Handler ───────────────────────────────────────────────────────────────────

type handler struct{ state *root.State }

// New returns a ResourceCommand for Capps.
func New(state *root.State) resource.ResourceCommand { return &handler{state: state} }

// useWithName is the Use line of every sub-command that targets one Capp.
const useWithName = "capps <name>"

func (h *handler) Name() string      { return "capps" }
func (h *handler) Aliases() []string { return []string{"capp", "ca"} }

func (h *handler) RegisterGetCommand(parent *cobra.Command) {
	var (
		allNamespaces bool
		boundTo       string
	)
	cmd := &cobra.Command{
		Use:     "capps [name]",
		Aliases: h.Aliases(),
		Short:   "List Capps or get one by name",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster := h.state.Cluster
			if cluster == "" {
				return fmt.Errorf("--cluster is required (or set it in your context)")
			}
			ns := h.state.Namespace

			if boundTo != "" {
				if len(args) == 1 || allNamespaces {
					return fmt.Errorf("--bound-to cannot be combined with a Capp name or --all-namespaces")
				}
				if ns == "" {
					return fmt.Errorf("--namespace is required with --bound-to")
				}
				return h.getBound(cmd, cluster, ns, boundTo)
			}

			if len(args) == 1 {
				if ns == "" {
					return fmt.Errorf("--namespace is required for get by name")
				}
				path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps/%s", cluster, ns, args[0])
				var item apitypes.CappResponse
				if err := h.state.Client.Get(cmd.Context(), path, &item); err != nil {
					return err
				}
				return h.render(cmd.OutOrStdout(), []apitypes.CappResponse{item}, item)
			}

			var list apitypes.CappListResponse
			if allNamespaces || ns == "" {
				path := fmt.Sprintf("/api/v1/clusters/%s/capps", cluster)
				if err := h.state.Client.Get(cmd.Context(), path, &list); err != nil {
					return err
				}
			} else {
				path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps", cluster, ns)
				if err := h.state.Client.Get(cmd.Context(), path, &list); err != nil {
					return err
				}
			}
			return h.render(cmd.OutOrStdout(), list.Items, list)
		},
	}
	cmd.Flags().BoolVarP(&allNamespaces, "all-namespaces", "A", false, "list across all namespaces")
	cmd.Flags().StringVar(&boundTo, "bound-to", "", "list Capps that reference a Secret or ConfigMap: secret/<name> or configmap/<name> (requires --namespace)")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeCappNames
}

func (h *handler) RegisterCreateCommand(parent *cobra.Command) {
	var (
		name              string
		image             string
		metric            string
		cappState         string
		size              string
		minReplicas       int
		maxReplicas       int
		activationScale   int
		scaleDelaySeconds int
		containerName     string
		containerPort     int32
		containerProtocol string
		envPairs          []string
		envFrom           []string
		cpuRequest        string
		cpuLimit          string
		memoryRequest     string
		memoryLimit       string
		routeHostname     string
		routeTLSEnabled   bool
		routeTimeoutSecs  int64
		rolloutStages     []string
		rolloutAutoRB     bool
		rolloutDeadline   string
		reloadOnChange    bool
		repository        string
		credentialsSecret string
		tag               string
		semver            string
		semverPrefix      string
	)

	cmd := &cobra.Command{
		Use:     "capps",
		Aliases: h.Aliases(),
		Short:   "Create a Capp",
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster := h.state.Cluster
			ns := h.state.Namespace
			if cluster == "" {
				return fmt.Errorf("--cluster is required")
			}
			if ns == "" {
				return fmt.Errorf("--namespace is required")
			}
			if name == "" {
				return fmt.Errorf("--name is required")
			}
			if image == "" && repository == "" {
				return fmt.Errorf("--image is required")
			}
			if image != "" && repository != "" {
				return fmt.Errorf("--image and --repository are mutually exclusive")
			}
			imageUpdate, err := imageUpdateFromFlags(repository, credentialsSecret, tag, semver, semverPrefix)
			if err != nil {
				return err
			}
			if imageUpdate != nil {
				image = ""
			}

			hasCustom := cmd.Flags().Changed("cpu-request") || cmd.Flags().Changed("cpu-limit") ||
				cmd.Flags().Changed("memory-request") || cmd.Flags().Changed("memory-limit")
			if size != "" && hasCustom {
				return fmt.Errorf("--size and custom resource flags (--cpu-request, --cpu-limit, --memory-request, --memory-limit) are mutually exclusive")
			}

			if routeTLSEnabled && routeHostname == "" {
				return fmt.Errorf("--hostname is required when --tls-enabled is set")
			}

			envVars, err := parseEnvPairs(envPairs)
			if err != nil {
				return err
			}

			var cappSize apitypes.CappSize
			if size != "" {
				cappSize = apitypes.CappSize(size)
			}

			req := apitypes.CappRequest{
				Name:          name,
				Image:         image,
				ImageUpdate:   imageUpdate,
				Size:          cappSize,
				ContainerName: containerName,
				Env:           envVars,

				ReloadOnBoundResourceChange: reloadOnChange,
			}
			if err := applyEnvFromFlag(cmd, &req, envFrom); err != nil {
				return err
			}
			applyScalingFlags(cmd, &req, scalingFlagValues{
				metric: metric, state: cappState, minReplicas: minReplicas,
				maxReplicas: maxReplicas, activationScale: activationScale,
				scaleDelaySeconds: scaleDelaySeconds,
			})
			if cmd.Flags().Changed(containerPortFlag) {
				req.ContainerPort = &containerPort
			}
			req.ContainerProtocol = apitypes.ContainerProtocol(containerProtocol)
			if hasCustom {
				req.CustomResources = buildCustomResources(cpuRequest, cpuLimit, memoryRequest, memoryLimit)
			}

			if cmd.Flags().Changed("hostname") || cmd.Flags().Changed("tls-enabled") || cmd.Flags().Changed("timeout-seconds") {
				rs := &apitypes.RouteSpec{Hostname: routeHostname, TLSEnabled: routeTLSEnabled}
				if cmd.Flags().Changed("timeout-seconds") {
					rs.RouteTimeoutSeconds = int64Ptr(routeTimeoutSecs)
				}
				req.RouteSpec = rs
			}

			if err := applyRolloutFlags(cmd, &req, rolloutStages, rolloutAutoRB, rolloutDeadline); err != nil {
				return err
			}

			path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps", cluster, ns)
			var created apitypes.CappResponse
			if err := h.state.Client.Post(cmd.Context(), path, req, &created); err != nil {
				return err
			}
			return h.render(cmd.OutOrStdout(), []apitypes.CappResponse{created}, created)
		},
	}

	cmd.Flags().StringVar(&name, "name", "", "Capp name (required)")
	cmd.Flags().StringVar(&image, "image", "", "container image (required)")
	cmd.Flags().StringVar(&repository, "repository", "", "tracked image repository (mutually exclusive with --image)")
	cmd.Flags().StringVar(&credentialsSecret, "credentials-secret-ref", "", "same-namespace Secret name for tracked image registry discovery")
	cmd.Flags().StringVar(&tag, "tag", "", "exact tracked image tag (mutually exclusive with --semver)")
	cmd.Flags().StringVar(&semver, "semver", "", "tracked image SemVer range (mutually exclusive with --tag)")
	cmd.Flags().StringVar(&semverPrefix, "semver-prefix", "", "prefix removed before evaluating tracked SemVer tags")
	cmd.Flags().StringVar(&metric, "metric", "", "scale metric: concurrency|cpu|memory|rps")
	cmd.Flags().StringVar(&cappState, "state", "", "state: enabled|disabled")
	cmd.Flags().IntVar(&minReplicas, "min-replicas", 0, "minimum replica count (unset if not passed)")
	cmd.Flags().IntVar(&maxReplicas, "max-replicas", 0, "maximum replica count (unset if not passed)")
	cmd.Flags().IntVar(&activationScale, "activation-scale", 0, "replicas to start when scaling up from zero, at least 1; applies only without --min-replicas (cluster default if not passed)")
	cmd.Flags().IntVar(&scaleDelaySeconds, "scale-delay-seconds", 0, "delay before scaling down to zero (unset if not passed)")
	cmd.Flags().StringVar(&containerName, "container-name", "", "container name")
	addContainerPortFlag(cmd, &containerPort)
	addContainerProtocolFlag(cmd, &containerProtocol)
	cmd.Flags().StringArrayVar(&envPairs, "env", nil, "environment variable KEY=VALUE (repeatable)")
	addEnvFromFlag(cmd, &envFrom, "repeatable")
	cmd.Flags().StringVar(&size, "size", "", fmt.Sprintf("Capp size available values: %s, %s, %s (mutually exclusive with custom resource flags)", apitypes.CappSizeSmall, apitypes.CappSizeMedium, apitypes.CappSizeLarge))
	cmd.Flags().StringVar(&cpuRequest, "cpu-request", "", "custom CPU request (e.g. 250m)")
	cmd.Flags().StringVar(&cpuLimit, "cpu-limit", "", "custom CPU limit (e.g. 500m)")
	cmd.Flags().StringVar(&memoryRequest, "memory-request", "", "custom memory request (e.g. 256Mi)")
	cmd.Flags().StringVar(&memoryLimit, "memory-limit", "", "custom memory limit (e.g. 512Mi)")
	cmd.Flags().StringVar(&routeHostname, "hostname", "", "custom DNS hostname for the Capp route")
	cmd.Flags().BoolVar(&routeTLSEnabled, "tls-enabled", false, "enable TLS for the Capp route (requires --hostname)")
	cmd.Flags().Int64Var(&routeTimeoutSecs, "timeout-seconds", 0, "maximum request duration for the Capp route, in seconds")
	addRolloutFlags(cmd, &rolloutStages, &rolloutAutoRB, &rolloutDeadline)
	addReloadOnChangeFlag(cmd, &reloadOnChange)
	parent.AddCommand(cmd)
}

func (h *handler) RegisterUpdateCommand(parent *cobra.Command) {
	var (
		image             string
		metric            string
		cappState         string
		size              string
		minReplicas       int
		maxReplicas       int
		activationScale   int
		scaleDelaySeconds int
		containerName     string
		containerPort     int32
		containerProtocol string
		envPairs          []string
		envFrom           []string
		cpuRequest        string
		cpuLimit          string
		memoryRequest     string
		memoryLimit       string
		routeHostname     string
		routeTLSEnabled   bool
		routeTimeoutSecs  int64
		rolloutStages     []string
		rolloutAutoRB     bool
		rolloutDeadline   string
		reloadOnChange    bool
		onDrift           string
		repository        string
		credentialsSecret string
		tag               string
		semver            string
		semverPrefix      string
	)

	cmd := &cobra.Command{
		Use:     useWithName,
		Aliases: h.Aliases(),
		Short:   "Update a Capp (fetch current, apply flags, PUT)",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster := h.state.Cluster
			ns := h.state.Namespace
			if cluster == "" {
				return fmt.Errorf("--cluster is required")
			}
			if ns == "" {
				return fmt.Errorf("--namespace is required")
			}
			cappName := args[0]
			if err := driftcmd.Validate(onDrift); err != nil {
				return err
			}

			hasCustom := cmd.Flags().Changed("cpu-request") || cmd.Flags().Changed("cpu-limit") ||
				cmd.Flags().Changed("memory-request") || cmd.Flags().Changed("memory-limit")
			if cmd.Flags().Changed("size") && hasCustom {
				return fmt.Errorf("--size and custom resource flags (--cpu-request, --cpu-limit, --memory-request, --memory-limit) are mutually exclusive")
			}
			getPath := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps/%s", cluster, ns, cappName)
			var current apitypes.CappResponse
			if err := h.state.Client.Get(cmd.Context(), getPath, &current); err != nil {
				return fmt.Errorf("fetching current state: %w", err)
			}
			if onDrift == drift.OnDriftRevert {
				if err := h.revertDrift(cmd.Context(), getPath, &current); err != nil {
					return err
				}
			}

			// Seed request from current state to preserve all fields.
			req := apitypes.CappRequest{
				Name:              cappName,
				Image:             current.Image,
				ImageUpdate:       current.ImageUpdate,
				ScaleSpec:         current.ScaleSpec,
				State:             current.State,
				ContainerName:     current.ContainerName,
				ContainerPort:     current.ContainerPort,
				ContainerProtocol: current.ContainerProtocol,
				Size:              current.Size,
				Env:               current.Env,
				EnvFrom:           current.EnvFrom,
				VolumeMounts:      current.VolumeMounts,
				RouteSpec:         current.RouteSpec,
				LogSpec:           current.LogSpec,
				NFSVolumes:        current.NFSVolumes,
				SecretVolumes:     current.SecretVolumes,
				ConfigMapVolumes:  current.ConfigMapVolumes,
				ImagePullSecrets:  current.ImagePullSecrets,

				ReloadOnBoundResourceChange: current.ReloadOnBoundResourceChange,
			}

			if err := applyImageFlags(cmd, &req, imageFlagValues{
				image: image, repository: repository, credentialsSecret: credentialsSecret,
				tag: tag, semver: semver, semverPrefix: semverPrefix,
			}); err != nil {
				return err
			}
			applyScalingFlags(cmd, &req, scalingFlagValues{
				metric: metric, state: cappState, minReplicas: minReplicas,
				maxReplicas: maxReplicas, activationScale: activationScale,
				scaleDelaySeconds: scaleDelaySeconds,
			})
			if err := applyContainerFlags(cmd, &req, containerFlagValues{
				containerName: containerName, containerPort: containerPort, containerProtocol: containerProtocol,
				envPairs: envPairs, envFrom: envFrom, reloadOnChange: reloadOnChange,
			}); err != nil {
				return err
			}
			applyResourceFlags(cmd, &req, resourceFlagValues{
				size: size, cpuRequest: cpuRequest, cpuLimit: cpuLimit,
				memoryRequest: memoryRequest, memoryLimit: memoryLimit,
			})

			if err := applyRouteFlags(cmd, &req, routeHostname, routeTLSEnabled, routeTimeoutSecs); err != nil {
				return err
			}

			if err := applyRolloutFlags(cmd, &req, rolloutStages, rolloutAutoRB, rolloutDeadline); err != nil {
				return err
			}

			putPath := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps/%s", cluster, ns, cappName)
			var updated apitypes.CappResponse
			if err := h.state.Client.Put(cmd.Context(), putPath+acceptQuery(onDrift), req, &updated); err != nil {
				return driftcmd.Explain(err, kindCapp)
			}
			return h.render(cmd.OutOrStdout(), []apitypes.CappResponse{updated}, updated)
		},
	}

	cmd.Flags().StringVar(&image, "image", "", "container image")
	cmd.Flags().StringVar(&repository, "repository", "", "tracked image repository (mutually exclusive with --image)")
	cmd.Flags().StringVar(&credentialsSecret, "credentials-secret-ref", "", "same-namespace Secret name for tracked image registry discovery")
	cmd.Flags().StringVar(&tag, "tag", "", "exact tracked image tag (mutually exclusive with --semver)")
	cmd.Flags().StringVar(&semver, "semver", "", "tracked image SemVer range (mutually exclusive with --tag)")
	cmd.Flags().StringVar(&semverPrefix, "semver-prefix", "", "prefix removed before evaluating tracked SemVer tags")
	cmd.Flags().StringVar(&metric, "metric", "", "scale metric: concurrency|cpu|memory|rps")
	cmd.Flags().StringVar(&cappState, "state", "", "state: enabled|disabled")
	cmd.Flags().IntVar(&minReplicas, "min-replicas", 0, "minimum replica count")
	cmd.Flags().IntVar(&maxReplicas, "max-replicas", 0, "maximum replica count")
	cmd.Flags().IntVar(&activationScale, "activation-scale", 0, "replicas to start when scaling up from zero, at least 1; applies only while the Capp has no minimum replica count")
	cmd.Flags().IntVar(&scaleDelaySeconds, "scale-delay-seconds", 0, "delay before scaling down to zero")
	cmd.Flags().StringVar(&containerName, "container-name", "", "container name")
	addContainerPortFlag(cmd, &containerPort)
	addContainerProtocolFlag(cmd, &containerProtocol)
	cmd.Flags().StringArrayVar(&envPairs, "env", nil, "environment variable KEY=VALUE (replaces all env vars)")
	addEnvFromFlag(cmd, &envFrom, "replaces all sources; an empty value removes them")
	cmd.Flags().StringVar(&size, "size", "", fmt.Sprintf("Capp size, available values: %s, %s, %s (mutually exclusive with custom resource flags)", apitypes.CappSizeSmall, apitypes.CappSizeMedium, apitypes.CappSizeLarge))
	cmd.Flags().StringVar(&cpuRequest, "cpu-request", "", "custom CPU request (e.g. 250m)")
	cmd.Flags().StringVar(&cpuLimit, "cpu-limit", "", "custom CPU limit (e.g. 500m)")
	cmd.Flags().StringVar(&memoryRequest, "memory-request", "", "custom memory request (e.g. 256Mi)")
	cmd.Flags().StringVar(&memoryLimit, "memory-limit", "", "custom memory limit (e.g. 512Mi)")
	cmd.Flags().StringVar(&routeHostname, "hostname", "", "custom DNS hostname for the Capp route (immutable once set: only settable while currently unset)")
	cmd.Flags().BoolVar(&routeTLSEnabled, "tls-enabled", false, "enable TLS for the Capp route (requires --hostname, existing or new)")
	cmd.Flags().Int64Var(&routeTimeoutSecs, "timeout-seconds", 0, "maximum request duration for the Capp route, in seconds")
	addRolloutFlags(cmd, &rolloutStages, &rolloutAutoRB, &rolloutDeadline)
	addReloadOnChangeFlag(cmd, &reloadOnChange)
	driftcmd.AddFlag(cmd, &onDrift, kindCapp)
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeCappNames
}

type imageFlagValues struct {
	image, repository, credentialsSecret, tag, semver, semverPrefix string
}

func applyImageFlags(cmd *cobra.Command, req *apitypes.CappRequest, values imageFlagValues) error {
	if cmd.Flags().Changed("image") {
		req.Image = values.image
		req.ImageUpdate = nil
	}
	imageUpdateFlagsChanged := cmd.Flags().Changed("repository") || cmd.Flags().Changed("credentials-secret-ref") ||
		cmd.Flags().Changed("tag") || cmd.Flags().Changed("semver") || cmd.Flags().Changed("semver-prefix")
	if imageUpdateFlagsChanged {
		if cmd.Flags().Changed("image") && values.repository != "" {
			return fmt.Errorf("--image and --repository are mutually exclusive")
		}
		imageUpdate, err := imageUpdateFromFlags(values.repository, values.credentialsSecret, values.tag, values.semver, values.semverPrefix)
		if err != nil {
			return err
		}
		req.ImageUpdate = imageUpdate
		req.Image = ""
	}
	return nil
}

type scalingFlagValues struct {
	metric, state                      string
	minReplicas, maxReplicas           int
	activationScale, scaleDelaySeconds int
}

func applyScalingFlags(cmd *cobra.Command, req *apitypes.CappRequest, values scalingFlagValues) {
	if cmd.Flags().Changed("metric") {
		req.ScaleSpec.Metric = values.metric
	}
	if cmd.Flags().Changed("state") {
		req.State = values.state
	}
	if cmd.Flags().Changed("min-replicas") {
		req.ScaleSpec.MinReplicas = int32Ptr(values.minReplicas)
	}
	if cmd.Flags().Changed("max-replicas") {
		req.ScaleSpec.MaxReplicas = int32Ptr(values.maxReplicas)
	}
	if cmd.Flags().Changed("activation-scale") {
		req.ScaleSpec.ActivationScale = int32Ptr(values.activationScale)
	}
	if cmd.Flags().Changed("scale-delay-seconds") {
		req.ScaleSpec.ScaleDelaySeconds = int32Ptr(values.scaleDelaySeconds)
	}
}

type containerFlagValues struct {
	containerName     string
	containerPort     int32
	containerProtocol string
	envPairs          []string
	envFrom           []string
	reloadOnChange    bool
}

func applyContainerFlags(cmd *cobra.Command, req *apitypes.CappRequest, values containerFlagValues) error {
	if cmd.Flags().Changed("container-name") {
		req.ContainerName = values.containerName
	}
	if cmd.Flags().Changed(containerPortFlag) {
		req.ContainerPort = &values.containerPort
	}
	if cmd.Flags().Changed(containerProtocolFlag) {
		req.ContainerProtocol = apitypes.ContainerProtocol(values.containerProtocol)
	}
	if cmd.Flags().Changed(reloadOnChangeFlag) {
		req.ReloadOnBoundResourceChange = values.reloadOnChange
	}
	if cmd.Flags().Changed("env") {
		envVars, err := parseEnvPairs(values.envPairs)
		if err != nil {
			return err
		}
		req.Env = envVars
	}
	return applyEnvFromFlag(cmd, req, values.envFrom)
}

type resourceFlagValues struct {
	size, cpuRequest, cpuLimit, memoryRequest, memoryLimit string
}

func applyResourceFlags(cmd *cobra.Command, req *apitypes.CappRequest, values resourceFlagValues) {
	if cmd.Flags().Changed("size") {
		req.Size = apitypes.CappSize(values.size)
		req.CustomResources = nil
	}
	if hasCustomResourceFlags(cmd) {
		req.Size = ""
		req.CustomResources = buildCustomResources(values.cpuRequest, values.cpuLimit, values.memoryRequest, values.memoryLimit)
	}
}

func hasCustomResourceFlags(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("cpu-request") || cmd.Flags().Changed("cpu-limit") ||
		cmd.Flags().Changed("memory-request") || cmd.Flags().Changed("memory-limit")
}

func (h *handler) RegisterDeleteCommand(parent *cobra.Command) {
	var skipConfirm bool

	cmd := &cobra.Command{
		Use:     useWithName,
		Aliases: h.Aliases(),
		Short:   "Delete a Capp",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster := h.state.Cluster
			ns := h.state.Namespace
			if cluster == "" {
				return fmt.Errorf("--cluster is required")
			}
			if ns == "" {
				return fmt.Errorf("--namespace is required")
			}
			cappName := args[0]

			if !skipConfirm {
				fmt.Fprintf(cmd.OutOrStdout(), "Delete Capp %q in namespace %q on cluster %q? [y/N] ", cappName, ns, cluster) //nolint:errcheck
				var answer string
				fmt.Fscan(cmd.InOrStdin(), &answer) //nolint:errcheck
				if answer != "y" && answer != "Y" {
					fmt.Fprintln(cmd.OutOrStdout(), "Aborted.") //nolint:errcheck
					return nil
				}
			}

			path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps/%s", cluster, ns, cappName)
			if err := h.state.Client.Delete(cmd.Context(), path, nil); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Capp %q deleted.\n", cappName) //nolint:errcheck
			return nil
		},
	}

	cmd.Flags().BoolVarP(&skipConfirm, "yes", "y", false, "skip confirmation prompt")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeCappNames
}

func (h *handler) RegisterMigrateCommand(parent *cobra.Command) {
	var (
		targetCluster   string
		targetNamespace string
		targetHostname  string
		deleteSource    bool
		skipConfirm     bool
	)

	cmd := &cobra.Command{
		Use:     useWithName,
		Aliases: h.Aliases(),
		Short:   "Migrate a Capp to another cluster or namespace",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster := h.state.Cluster
			ns := h.state.Namespace
			if cluster == "" {
				return fmt.Errorf("--cluster is required")
			}
			if ns == "" {
				return fmt.Errorf("--namespace is required")
			}
			if targetCluster == "" {
				return fmt.Errorf("--target-cluster is required")
			}
			if targetNamespace == "" {
				return fmt.Errorf("--target-namespace is required")
			}
			cappName := args[0]

			if deleteSource && !skipConfirm {
				fmt.Fprintf(cmd.OutOrStdout(), "Migrate Capp %q from %s/%s to %s/%s and DELETE source? [y/N] ", cappName, cluster, ns, targetCluster, targetNamespace) //nolint:errcheck
				var answer string
				fmt.Fscan(cmd.InOrStdin(), &answer) //nolint:errcheck
				if answer != "y" && answer != "Y" {
					fmt.Fprintln(cmd.OutOrStdout(), "Aborted.") //nolint:errcheck
					return nil
				}
			}

			req := apitypes.MigrateRequest{
				TargetCluster:   targetCluster,
				TargetNamespace: targetNamespace,
				DeleteSource:    deleteSource,
				TargetHostname:  targetHostname,
			}

			path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps/%s/migrate", cluster, ns, cappName)
			var result apitypes.MigrateResponse
			if err := h.state.Client.Post(cmd.Context(), path, req, &result); err != nil {
				return err
			}

			switch h.state.OutputFmt {
			case outputJSON:
				return output.PrintJSON(cmd.OutOrStdout(), result)
			case outputYAML:
				return output.PrintYAML(cmd.OutOrStdout(), result)
			default:
				summary := fmt.Sprintf("Migrated %q from %s/%s to %s/%s", result.Name, result.SourceCluster, result.SourceNamespace, result.TargetCluster, result.TargetNamespace)
				if len(result.CopiedSecrets) > 0 || len(result.CopiedConfigMaps) > 0 {
					summary += fmt.Sprintf(" (copied: %d secrets, %d configmaps)", len(result.CopiedSecrets), len(result.CopiedConfigMaps))
				}
				if len(result.ReusedSecrets) > 0 || len(result.ReusedConfigMaps) > 0 {
					summary += fmt.Sprintf(" (reused on target: %d secrets, %d configmaps)", len(result.ReusedSecrets), len(result.ReusedConfigMaps))
				}
				if result.SourceDeleted {
					summary += " (source deleted)"
				}
				fmt.Fprintln(cmd.OutOrStdout(), summary) //nolint:errcheck
			}
			return nil
		},
	}

	cmd.Flags().StringVar(&targetCluster, "target-cluster", "", "target cluster name (required)")
	cmd.Flags().StringVar(&targetNamespace, "target-namespace", "", "target namespace (required)")
	cmd.Flags().StringVar(&targetHostname, "target-hostname", "", "replacement hostname for the target Capp")
	cmd.Flags().BoolVar(&deleteSource, "delete-source", false, "delete the source Capp after migration")
	cmd.Flags().BoolVarP(&skipConfirm, "yes", "y", false, "skip confirmation prompt")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeCappNames
}

func (h *handler) RegisterRollbackCommand(parent *cobra.Command) {
	var (
		toRevision  int
		skipConfirm bool
	)

	cmd := &cobra.Command{
		Use:     useWithName,
		Aliases: h.Aliases(),
		Short:   "Roll a Capp back to a previous revision",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cluster := h.state.Cluster
			ns := h.state.Namespace
			if cluster == "" {
				return fmt.Errorf("--cluster is required")
			}
			if ns == "" {
				return fmt.Errorf("--namespace is required")
			}
			if toRevision <= 0 {
				return fmt.Errorf("--to-revision is required and must be a positive integer")
			}
			cappName := args[0]

			if !skipConfirm {
				fmt.Fprintf(cmd.OutOrStdout(), "Roll back Capp %q in namespace %q on cluster %q to revision %d? This overwrites its current spec. [y/N] ", cappName, ns, cluster, toRevision) //nolint:errcheck
				var answer string
				fmt.Fscan(cmd.InOrStdin(), &answer) //nolint:errcheck
				if answer != "y" && answer != "Y" {
					fmt.Fprintln(cmd.OutOrStdout(), "Aborted.") //nolint:errcheck
					return nil
				}
			}

			path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps/%s/revisions/%d/rollback", cluster, ns, cappName, toRevision)
			var rolledBack apitypes.CappResponse
			if err := h.state.Client.Post(cmd.Context(), path, nil, &rolledBack); err != nil {
				return err
			}
			return h.render(cmd.OutOrStdout(), []apitypes.CappResponse{rolledBack}, rolledBack)
		},
	}

	cmd.Flags().IntVar(&toRevision, "to-revision", 0, "revision number to roll back to (required)")
	cmd.Flags().BoolVarP(&skipConfirm, "yes", "y", false, "skip confirmation prompt")
	parent.AddCommand(cmd)
	cmd.ValidArgsFunction = h.completeCappNames
}

// ── Helpers ───────────────────────────────────────────────────────────────────

func (h *handler) render(w io.Writer, items []apitypes.CappResponse, raw any) error {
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

// containerPortFlag is the create/update flag for containerPort.
const containerPortFlag = "container-port"

func addContainerPortFlag(cmd *cobra.Command, v *int32) {
	cmd.Flags().Int32Var(v, containerPortFlag, 0,
		"port the container listens on (Knative default 8080 if never set)")
}

// containerProtocolFlag is the create/update flag for containerProtocol.
const containerProtocolFlag = "container-protocol"

func addContainerProtocolFlag(cmd *cobra.Command, v *string) {
	cmd.Flags().StringVar(v, containerProtocolFlag, "",
		"protocol the container serves: http1|h2c (http1 if never set; gRPC needs h2c)")
}

// reloadOnChangeFlag is the create/update flag for reloadOnBoundResourceChange.
const reloadOnChangeFlag = "reload-on-bound-change"

func addReloadOnChangeFlag(cmd *cobra.Command, v *bool) {
	cmd.Flags().BoolVar(v, reloadOnChangeFlag, false,
		"restart the Capp when a Secret or ConfigMap it references is updated through capp-backend (use =false to turn off)")
}

// getBound handles `get capps --bound-to kind/name`.
func (h *handler) getBound(cmd *cobra.Command, cluster, ns, boundTo string) error {
	collection, name, err := parseObjectRef("bound-to", boundTo)
	if err != nil {
		return err
	}
	path := fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/%s/%s/bound", cluster, ns, collection, name)
	var resp boundcapps.Response
	if err := h.state.Client.Get(cmd.Context(), path, &resp); err != nil {
		return err
	}

	switch h.state.OutputFmt {
	case outputJSON:
		return output.PrintJSON(cmd.OutOrStdout(), resp)
	case outputYAML:
		return output.PrintYAML(cmd.OutOrStdout(), resp)
	}
	reload := make(map[string]bool, len(resp.ToReload))
	for _, n := range resp.ToReload {
		reload[n] = true
	}
	rows := make([]boundRow, 0, len(resp.BoundCapps))
	for _, n := range resp.BoundCapps {
		rows = append(rows, boundRow{Name: n, Reload: reload[n]})
	}
	output.PrintTable(cmd.OutOrStdout(), boundCols, rows, false)
	return nil
}

// secretsCollection is the API path segment of Secrets.
const secretsCollection = "secrets"

// parseObjectRef splits a flag value "secret/<name>" or "configmap/<name>"
// into the API collection path segment and the object name.
func parseObjectRef(flag, v string) (collection, name string, err error) {
	kind, name, ok := strings.Cut(v, "/")
	if !ok || name == "" || strings.Contains(name, "/") {
		return "", "", fmt.Errorf("--%s must be secret/<name> or configmap/<name>, got %q", flag, v)
	}
	switch strings.ToLower(kind) {
	case "secret", secretsCollection:
		return secretsCollection, name, nil
	case "configmap", "configmaps", "cm":
		return "configmaps", name, nil
	}
	return "", "", fmt.Errorf("--%s kind must be secret or configmap, got %q", flag, kind)
}

// buildCustomResources assembles a ResourceSpec from individual CLI flag values.
// Returns nil when no values are provided to avoid silently wiping existing resources.
func buildCustomResources(cpuReq, cpuLim, memReq, memLim string) *apitypes.ResourceSpec {
	spec := &apitypes.ResourceSpec{}
	if cpuReq != "" || memReq != "" {
		spec.Requests = &apitypes.ResourceQuantities{CPU: cpuReq, Memory: memReq}
	}
	if cpuLim != "" || memLim != "" {
		spec.Limits = &apitypes.ResourceQuantities{CPU: cpuLim, Memory: memLim}
	}
	if spec.Requests == nil && spec.Limits == nil {
		return nil
	}
	return spec
}

func imageUpdateFromFlags(repository, credentialsSecret, tag, semver, prefix string) (*apitypes.ImageUpdate, error) {
	if repository == "" && credentialsSecret == "" && tag == "" && semver == "" && prefix == "" {
		return nil, nil
	}
	if repository == "" {
		return nil, fmt.Errorf("--repository is required for tracked image mode")
	}
	if credentialsSecret == "" {
		return nil, fmt.Errorf("--credentials-secret-ref is required for tracked image mode")
	}
	if tag != "" && semver != "" {
		return nil, fmt.Errorf("--tag and --semver are mutually exclusive")
	}
	if tag == "" && semver == "" {
		return nil, fmt.Errorf("one of --tag or --semver is required for tracked image mode")
	}
	if prefix != "" && semver == "" {
		return nil, fmt.Errorf("--semver-prefix requires --semver")
	}
	update := &apitypes.ImageUpdate{Repository: repository, CredentialsSecretRef: credentialsSecret}
	if tag != "" {
		update.Tag = &tag
	} else {
		update.Semver = &apitypes.ImageUpdateSemver{Range: semver, Prefix: prefix}
	}
	return update, nil
}

// int32Ptr returns a pointer to v converted to int32, for optional scale spec flags.
func int32Ptr(v int) *int32 {
	i := int32(v)
	return &i
}

// int64Ptr returns a pointer to v, for optional route spec flags.
func int64Ptr(v int64) *int64 {
	return &v
}

// applyRouteFlags merges route-related CLI flags into the request when any are set.
func applyRouteFlags(cmd *cobra.Command, req *apitypes.CappRequest, hostname string, tlsEnabled bool, timeoutSecs int64) error {
	if !cmd.Flags().Changed("hostname") && !cmd.Flags().Changed("tls-enabled") && !cmd.Flags().Changed("timeout-seconds") {
		return nil
	}
	rs := apitypes.RouteSpec{}
	if req.RouteSpec != nil {
		rs = *req.RouteSpec
	}
	if cmd.Flags().Changed("hostname") {
		rs.Hostname = hostname
	}
	if cmd.Flags().Changed("tls-enabled") {
		rs.TLSEnabled = tlsEnabled
	}
	if cmd.Flags().Changed("timeout-seconds") {
		rs.RouteTimeoutSeconds = int64Ptr(timeoutSecs)
	}
	if rs.TLSEnabled && rs.Hostname == "" {
		return fmt.Errorf("--hostname is required when --tls-enabled is set")
	}
	req.RouteSpec = &rs
	return nil
}

// parseEnvPairs converts ["KEY=VALUE", ...] into []apitypes.EnvVar.
func parseEnvPairs(pairs []string) ([]apitypes.EnvVar, error) {
	result := make([]apitypes.EnvVar, 0, len(pairs))
	for _, p := range pairs {
		idx := 0
		for idx < len(p) && p[idx] != '=' {
			idx++
		}
		if idx == 0 {
			return nil, fmt.Errorf("invalid env var %q: key must not be empty", p)
		}
		if idx == len(p) {
			result = append(result, apitypes.EnvVar{Name: p})
		} else {
			result = append(result, apitypes.EnvVar{Name: p[:idx], Value: p[idx+1:]})
		}
	}
	return result, nil
}

// completeCappNames fetches capp names from the API for shell completion.
// It reads the active context from config directly (PersistentPreRunE does not
// run during completion), builds a temporary client, and lists capps.
// Any error silently returns nothing — broken completion is better than an error.
func (h *handler) completeCappNames(cmd *cobra.Command, args []string, toComplete string) ([]string, cobra.ShellCompDirective) {
	// already have a name, no more completions needed
	if len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// load config the same way auth commands do
	cfg, err := config.Load(config.DefaultPath())
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	ctx, err := cfg.ActiveContext()
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	if ctx.Server == "" || ctx.Token == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// resolve cluster and namespace: flag > state > context
	cluster := h.state.Cluster
	if cluster == "" {
		cluster = ctx.Cluster
	}

	ns := h.state.Namespace
	if ns == "" {
		ns = ctx.Namespace
	}

	if cluster == "" {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	// Identify as cappctl, but print no upgrade warning: stderr output during
	// shell completion corrupts the user's prompt.
	c := client.New(ctx.Server, ctx.Token, false).WithClientVersion(clientversion.Cappctl, h.state.Version, nil)

	var list apitypes.CappListResponse
	var path string
	if ns == "" {
		path = fmt.Sprintf("/api/v1/clusters/%s/capps", cluster)
	} else {
		path = fmt.Sprintf("/api/v1/clusters/%s/namespaces/%s/capps", cluster, ns)
	}

	if err := c.Get(cmd.Context(), path, &list); err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}

	names := make([]string, 0, len(list.Items))
	for _, item := range list.Items {
		names = append(names, item.Name)
	}

	return names, cobra.ShellCompDirectiveNoFileComp
}
