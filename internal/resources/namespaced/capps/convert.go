package capps

// convert.go is the single place where frontend DTOs are translated to and
// from Kubernetes Capp objects. All coupling to the Kubernetes type structure
// is contained here — changing the K8s schema only requires updating this file.

import (
	"cmp"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dana-team/capp-backend/internal/resources/clientlabels"

	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	"github.com/dana-team/capp-backend/internal/resources/namespaced/containerspec"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/validation"
	"knative.dev/pkg/observability/runtime"
	knativev1 "knative.dev/serving/pkg/apis/serving/v1"
	"knative.dev/serving/pkg/networking"
)

// ToK8s converts a CappRequest into a rcs.dana.io/v1alpha1 Capp resource
// suitable for creating or replacing via the Kubernetes API.
//
// Fields that the frontend did not populate are omitted from the spec so
// the Kubernetes API server can apply CRD defaulting (e.g. scaleSpec.metric
// defaults to "concurrency", state defaults to "enabled").
// resourceVersion is NOT set here; the update handler reads it from the
// live object and sets it before calling Update.
func ToK8s(req CappRequest, existing *cappv1alpha1.Capp, namespace string, sizes config.CappSizes) (*cappv1alpha1.Capp, error) {
	imageUpdate, err := imageUpdateToK8s(req)
	if err = errors.Join(err, clientlabels.Validate(req.Labels)); err != nil {
		return nil, err
	}

	capp := &cappv1alpha1.Capp{
		TypeMeta: metav1.TypeMeta{
			APIVersion: "rcs.dana.io/v1alpha1",
			Kind:       "Capp",
		},
		ObjectMeta: metav1.ObjectMeta{
			Name:      req.Name,
			Namespace: namespace,
		},
		Spec: cappv1alpha1.CappSpec{},
	}
	capp.Spec.ConfigurationSpec = knativev1.ConfigurationSpec{
		Template: knativev1.RevisionTemplateSpec{
			Spec: knativev1.RevisionSpec{
				PodSpec: corev1.PodSpec{
					Containers: []corev1.Container{
						{},
					},
				},
			},
		},
	}

	// Copy unmanaged fields from the existing object to preserve them across updates.
	if existing != nil {
		capp.ObjectMeta = *existing.ObjectMeta.DeepCopy()
		capp.Name = req.Name
		capp.Namespace = namespace
		capp.Spec = *existing.Spec.DeepCopy()
	}

	capp.Labels = clientlabels.Apply(capp.Labels, req.Labels)

	setReloadOnBoundResourceChange(capp, req.ReloadOnBoundResourceChange)

	capp.Spec.State = req.State
	capp.Spec.ImageUpdate = imageUpdate

	capp.Spec.ScaleSpec = cappv1alpha1.ScaleSpec{
		Metric:            req.ScaleSpec.Metric,
		MinReplicas:       req.ScaleSpec.MinReplicas,
		MaxReplicas:       req.ScaleSpec.MaxReplicas,
		ActivationScale:   req.ScaleSpec.ActivationScale,
		ScaleDelaySeconds: req.ScaleSpec.ScaleDelaySeconds,
	}

	// Build the container spec.

	container := corev1.Container{}
	if len(capp.Spec.ConfigurationSpec.Template.Spec.Containers) > 0 {
		container = capp.Spec.ConfigurationSpec.Template.Spec.Containers[0]
	}
	container.Name = req.ContainerName
	container.Image = req.Image

	// An omitted port is kept: clients that predate the field would otherwise
	// reset it to Knative's default 8080 on every update. Changing the number
	// keeps the port's name (e.g. h2c) and protocol.
	if req.ContainerPort != nil {
		if err := validateContainerPort(*req.ContainerPort); err != nil {
			return nil, err
		}
		port := corev1.ContainerPort{}
		if len(container.Ports) > 0 {
			port = container.Ports[0]
		}
		port.ContainerPort = *req.ContainerPort
		container.Ports = []corev1.ContainerPort{port}
	}
	if err := setContainerProtocol(&container, req.ContainerProtocol); err != nil {
		return nil, err
	}

	if err := setEnv(&container, req); err != nil {
		return nil, err
	}

	container.VolumeMounts = nil
	capp.Spec.ConfigurationSpec.Template.Spec.Volumes = nil

	// Validate and collect volume/mount names to catch duplicates early.
	volumeNames := make(map[string]struct{}, len(req.VolumeMounts)+len(req.SecretVolumes)+len(req.ConfigMapVolumes))
	for _, vm := range req.VolumeMounts {
		if _, exists := volumeNames[vm.Name]; exists {
			return nil, fmt.Errorf("duplicate volume mount name %q in volumeMounts", vm.Name)
		}
		volumeNames[vm.Name] = struct{}{}
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name:      vm.Name,
			MountPath: vm.MountPath,
		})
	}

	// Secret volumes
	extraVolumes := make([]corev1.Volume, 0, len(req.SecretVolumes)+len(req.ConfigMapVolumes))
	for _, sv := range req.SecretVolumes {
		if _, exists := volumeNames[sv.Name]; exists {
			return nil, fmt.Errorf("duplicate volume name %q in secretVolumes", sv.Name)
		}
		volumeNames[sv.Name] = struct{}{}
		extraVolumes = append(extraVolumes, corev1.Volume{
			Name: sv.Name,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{SecretName: sv.SecretName},
			},
		})
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name:      sv.Name,
			MountPath: sv.MountPath,
		})
	}
	// ConfigMap volumes
	for _, cv := range req.ConfigMapVolumes {
		if _, exists := volumeNames[cv.Name]; exists {
			return nil, fmt.Errorf("duplicate volume name %q in configMapVolumes", cv.Name)
		}
		volumeNames[cv.Name] = struct{}{}
		extraVolumes = append(extraVolumes, corev1.Volume{
			Name: cv.Name,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: cv.ConfigMapName},
				},
			},
		})
		container.VolumeMounts = append(container.VolumeMounts, corev1.VolumeMount{
			Name:      cv.Name,
			MountPath: cv.MountPath,
		})
	}

	capp.Spec.ConfigurationSpec.Template.Spec.Volumes = extraVolumes
	capp.Spec.ConfigurationSpec.Template.Spec.Containers = []corev1.Container{container}

	// Image pull secrets: replaced as a whole, so omitting the field clears them.
	pullSecrets, err := imagePullSecretsToK8s(req.ImagePullSecrets)
	if err != nil {
		return nil, err
	}
	capp.Spec.ConfigurationSpec.Template.Spec.ImagePullSecrets = pullSecrets

	// Route spec.
	// An omitted strategy is kept: removing one mid-rollout promotes or pins the
	// candidate, so it must not happen as a side effect of an unrelated update.
	rolloutStrategy := capp.Spec.RouteSpec.RolloutStrategy
	capp.Spec.RouteSpec = cappv1alpha1.RouteSpec{}
	if req.RouteSpec != nil {
		capp.Spec.RouteSpec = cappv1alpha1.RouteSpec{
			Hostname:            req.RouteSpec.Hostname,
			TlsEnabled:          req.RouteSpec.TLSEnabled,
			RouteTimeoutSeconds: req.RouteSpec.RouteTimeoutSeconds,
		}
		if req.RouteSpec.RolloutStrategy != nil {
			rolloutStrategy, err = rolloutStrategyToK8s(req.RouteSpec.RolloutStrategy)
			if err != nil {
				return nil, err
			}
		}
	}
	capp.Spec.RouteSpec.RolloutStrategy = rolloutStrategy

	// Log spec.
	capp.Spec.LogSpec = cappv1alpha1.LogSpec{}
	if req.LogSpec != nil {
		capp.Spec.LogSpec = cappv1alpha1.LogSpec{
			Type:           cappv1alpha1.LogType(req.LogSpec.Type),
			Host:           req.LogSpec.Host,
			Target:         req.LogSpec.Target,
			User:           req.LogSpec.User,
			PasswordSecret: req.LogSpec.PasswordSecret,
			PasswordKey:    req.LogSpec.PasswordKey,
		}
	}

	nfsVols, err := nfsVolumesToK8s(req.NFSVolumes, existing)
	if err != nil {
		return nil, err
	}
	capp.Spec.VolumesSpec = cappv1alpha1.VolumesSpec{NFSVolumes: nfsVols}

	// resources — size and customResources are mutually exclusive
	if req.Size != "" && req.CustomResources != nil {
		return nil, fmt.Errorf("size and customResources are mutually exclusive: set one or the other, not both")
	}

	if req.Size != "" {
		var requests, limits config.ResourceQuantities
		switch req.Size {
		case CappSizeSmall:
			requests = sizes.Small.Requests
			limits = sizes.Small.Limits
		case CappSizeLarge:
			requests = sizes.Large.Requests
			limits = sizes.Large.Limits
		case CappSizeMedium:
			requests = sizes.Medium.Requests
			limits = sizes.Medium.Limits
		default:
			return nil, fmt.Errorf("invalid size %q: must be one of small, medium, or large", req.Size)
		}

		resources, err := containerspec.ParseResourceQuantities(requests, limits)
		if err != nil {
			return nil, fmt.Errorf("size %q: %w", req.Size, err)
		}
		capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources = resources
	} else if req.CustomResources != nil {
		resources, err := containerspec.ParseCustomResources(req.CustomResources)
		if err != nil {
			return nil, fmt.Errorf("customResources: %w", err)
		}
		capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources = resources
	}
	return capp, nil
}

// setEnv writes the request's env and envFrom to the container. Env replaces
// the current list. An omitted envFrom is kept: clients that predate the field
// would otherwise drop all of its variables on every update. An empty list
// clears it.
func setEnv(container *corev1.Container, req CappRequest) error {
	env, err := containerspec.EnvVarsToK8s(req.Env)
	if err != nil {
		return err
	}
	container.Env = containerspec.MergeEnvVars(env, container.Env)

	if req.EnvFrom == nil {
		return nil
	}
	envFrom, err := containerspec.EnvFromToK8s(req.EnvFrom, container.EnvFrom)
	if err != nil {
		return err
	}
	container.EnvFrom = envFrom
	return nil
}

// rolloutStrategyToK8s converts the DTO RolloutStrategy into the K8s type. Only
// what the conversion needs is validated here; the operator's webhook owns the
// rules on stage order and durations.
func rolloutStrategyToK8s(strategy *RolloutStrategy) (*cappv1alpha1.RolloutStrategy, error) {
	out := &cappv1alpha1.RolloutStrategy{
		Stages:       make([]cappv1alpha1.RolloutStage, 0, len(strategy.Stages)),
		AutoRollback: strategy.AutoRollback,
	}
	for i, stage := range strategy.Stages {
		if stage.Percent == nil {
			return nil, fmt.Errorf("rolloutStrategy: stage %d: percent is required", i)
		}
		duration, err := parseOptionalDuration(stage.Duration)
		if err != nil {
			return nil, fmt.Errorf("rolloutStrategy: stage %d: invalid duration %q: %w", i, stage.Duration, err)
		}
		out.Stages = append(out.Stages, cappv1alpha1.RolloutStage{Percent: *stage.Percent, Duration: duration})
	}
	deadline, err := parseOptionalDuration(strategy.ProgressDeadline)
	if err != nil {
		return nil, fmt.Errorf("rolloutStrategy: invalid progressDeadline %q: %w", strategy.ProgressDeadline, err)
	}
	out.ProgressDeadline = deadline
	return out, nil
}

// parseOptionalDuration parses a Go duration string. Empty means unset.
func parseOptionalDuration(value string) (*metav1.Duration, error) {
	if value == "" {
		return nil, nil
	}
	d, err := time.ParseDuration(value)
	if err != nil {
		return nil, err
	}
	return &metav1.Duration{Duration: d}, nil
}

// rolloutStrategyFromK8s converts a K8s RolloutStrategy into the DTO. Returns nil when unset.
func rolloutStrategyFromK8s(strategy *cappv1alpha1.RolloutStrategy) *RolloutStrategy {
	if strategy == nil {
		return nil
	}
	out := &RolloutStrategy{
		Stages:       make([]RolloutStage, 0, len(strategy.Stages)),
		AutoRollback: strategy.AutoRollback,
	}
	for _, stage := range strategy.Stages {
		percent := stage.Percent
		s := RolloutStage{Percent: &percent}
		if stage.Duration != nil {
			s.Duration = stage.Duration.Duration.String()
		}
		out.Stages = append(out.Stages, s)
	}
	if strategy.ProgressDeadline != nil {
		out.ProgressDeadline = strategy.ProgressDeadline.Duration.String()
	}
	return out
}

// rolloutStatusFromK8s converts a K8s RolloutStatus into the DTO. Returns nil when unset.
func rolloutStatusFromK8s(status *cappv1alpha1.RolloutStatus) *RolloutStatusResponse {
	if status == nil {
		return nil
	}
	out := &RolloutStatusResponse{
		StableRevision:     status.StableRevision,
		CandidateRevision:  status.CandidateRevision,
		PinnedRevision:     status.PinnedRevision,
		Phase:              string(status.Phase),
		StageIndex:         status.StageIndex,
		HeldPercent:        status.HeldPercent,
		CandidateReadyOnce: status.CandidateReadyOnce,
		Message:            status.Message,
	}
	if status.StageStartTime != nil {
		out.StageStartTime = status.StageStartTime.UTC().Format("2006-01-02T15:04:05Z")
	}
	if status.CandidateSince != nil {
		out.CandidateSince = status.CandidateSince.UTC().Format("2006-01-02T15:04:05Z")
	}
	for _, t := range status.Traffic {
		out.Traffic = append(out.Traffic, RevisionTrafficResponse{RevisionName: t.RevisionName, Percent: t.Percent, Tag: t.Tag})
	}
	return out
}

// sizeFromResources reverse-maps container resource limits back to a t-shirt
// size label by comparing against the configured size definitions.
// Returns empty string when no size matches (e.g. custom resource limits).
func sizeFromResources(res corev1.ResourceRequirements, sizes config.CappSizes) string {
	type candidate struct {
		name   string
		limits config.ResourceQuantities
	}
	for _, c := range []candidate{
		{string(CappSizeSmall), sizes.Small.Limits},
		{string(CappSizeMedium), sizes.Medium.Limits},
		{string(CappSizeLarge), sizes.Large.Limits},
	} {
		cpu, errC := resource.ParseQuantity(c.limits.CPU)
		mem, errM := resource.ParseQuantity(c.limits.Memory)
		if errC != nil || errM != nil {
			continue
		}
		gotCPU := res.Limits[corev1.ResourceCPU]
		gotMem := res.Limits[corev1.ResourceMemory]
		if cpu.Cmp(gotCPU) == 0 && mem.Cmp(gotMem) == 0 {
			return c.name
		}
	}
	return ""
}

// volumeMountsFromK8s converts K8s VolumeMounts into DTO VolumeMounts.
func volumeMountsFromK8s(mounts []corev1.VolumeMount) []VolumeMount {
	result := make([]VolumeMount, 0, len(mounts))
	for _, vm := range mounts {
		result = append(result, VolumeMount{Name: vm.Name, MountPath: vm.MountPath})
	}
	return result
}

// FromK8s converts a live rcs.dana.io/v1alpha1.Capp into a CappResponse DTO.
// Status fields are included verbatim from the resource's Status sub-object.
func FromK8s(capp *cappv1alpha1.Capp, sizes config.CappSizes) CappResponse {
	return CappResponse{
		BareCappResponse: BareFromK8s(capp.ObjectMeta, capp.Spec, sizes),
		Status:           buildStatus(capp),
	}
}

// BareFromK8s converts Capp metadata and spec into a BareCappResponse. It is
// shared by FromK8s and CappRevision conversion, which has no status.
func BareFromK8s(meta metav1.ObjectMeta, spec cappv1alpha1.CappSpec, sizes config.CappSizes) BareCappResponse {
	resp := BareCappResponse{
		Name:            meta.Name,
		Namespace:       meta.Namespace,
		UID:             string(meta.UID),
		ResourceVersion: meta.ResourceVersion,
		Labels:          meta.Labels,
		Annotations:     filterAnnotations(meta.Annotations),

		ScaleSpec: ScaleSpec{
			Metric:            spec.ScaleSpec.Metric,
			MinReplicas:       spec.ScaleSpec.MinReplicas,
			MaxReplicas:       spec.ScaleSpec.MaxReplicas,
			ActivationScale:   spec.ScaleSpec.ActivationScale,
			ScaleDelaySeconds: spec.ScaleSpec.ScaleDelaySeconds,
		},
		State: spec.State,
	}
	if spec.ImageUpdate != nil {
		resp.ImageUpdate = &ImageUpdate{
			Repository:           spec.ImageUpdate.Repository,
			CredentialsSecretRef: spec.ImageUpdate.CredentialsSecretRef.Name,
			Tag:                  spec.ImageUpdate.Tag,
		}
		if spec.ImageUpdate.Semver != nil {
			resp.ImageUpdate.Semver = &ImageUpdateSemver{
				Range:  spec.ImageUpdate.Semver.Range,
				Prefix: spec.ImageUpdate.Semver.Prefix,
			}
		}
	}

	resp.ReloadOnBoundResourceChange = meta.Annotations[consts.BoundResourceRolloutAnnotation] == consts.BoundResourceRolloutEnabled

	if !meta.CreationTimestamp.IsZero() {
		resp.CreatedAt = meta.CreationTimestamp.UTC().Format("2006-01-02T15:04:05Z")
	}

	// Extract the first container's details.
	containers := spec.ConfigurationSpec.Template.Spec.Containers
	if len(containers) > 0 {
		c := containers[0]
		resp.Image = c.Image
		resp.ContainerName = c.Name
		if len(c.Ports) > 0 {
			port := c.Ports[0].ContainerPort
			resp.ContainerPort = &port
		}
		resp.ContainerProtocol = containerProtocolFromK8s(c.Ports)
		if s := sizeFromResources(c.Resources, sizes); s != "" {
			resp.Size = CappSize(s)
		}
		resp.Resources = containerspec.ResourceSpecFromK8s(c.Resources)
		resp.Env = containerspec.EnvVarsFromK8s(c.Env)
		resp.EnvFrom = containerspec.EnvFromFromK8s(c.EnvFrom)
		resp.VolumeMounts = volumeMountsFromK8s(c.VolumeMounts)
	}

	// Secret and ConfigMap volumes.
	podSpec := spec.ConfigurationSpec.Template.Spec
	for _, ps := range podSpec.ImagePullSecrets {
		resp.ImagePullSecrets = append(resp.ImagePullSecrets, ps.Name)
	}
	mountByName := make(map[string]string)
	if len(containers) > 0 {
		for _, vm := range containers[0].VolumeMounts {
			mountByName[vm.Name] = vm.MountPath
		}
	}
	for _, vol := range podSpec.Volumes {
		mountPath, mounted := mountByName[vol.Name]
		if !mounted {
			continue
		}
		if vol.Secret != nil {
			resp.SecretVolumes = append(resp.SecretVolumes, SecretVolume{
				Name:       vol.Name,
				SecretName: vol.Secret.SecretName,
				MountPath:  mountPath,
			})
		} else if vol.ConfigMap != nil {
			resp.ConfigMapVolumes = append(resp.ConfigMapVolumes, ConfigMapVolume{
				Name:          vol.Name,
				ConfigMapName: vol.ConfigMap.Name,
				MountPath:     mountPath,
			})
		}
	}

	// Route spec.
	if rs := spec.RouteSpec; rs.Hostname != "" || rs.TlsEnabled || rs.RouteTimeoutSeconds != nil || rs.RolloutStrategy != nil {
		resp.RouteSpec = &RouteSpec{
			Hostname:            rs.Hostname,
			TLSEnabled:          rs.TlsEnabled,
			RouteTimeoutSeconds: rs.RouteTimeoutSeconds,
			RolloutStrategy:     rolloutStrategyFromK8s(rs.RolloutStrategy),
		}
	}

	// Log spec.
	if ls := spec.LogSpec; ls.Type != "" {
		resp.LogSpec = &LogSpec{
			Type:           string(ls.Type),
			Host:           ls.Host,
			Target:         ls.Target,
			User:           ls.User,
			PasswordSecret: ls.PasswordSecret,
			PasswordKey:    ls.PasswordKey,
		}
	}

	// NFS volumes.
	for _, v := range spec.VolumesSpec.NFSVolumes {
		capacity := ""
		if q, ok := v.Capacity[corev1.ResourceStorage]; ok {
			capacity = q.String()
		}
		resp.NFSVolumes = append(resp.NFSVolumes, NFSVolume{
			Name:       v.Name,
			Server:     v.Server,
			Path:       v.Path,
			Capacity:   capacity,
			NFSVersion: v.NFSVersion,
		})
	}

	return resp
}

// buildStatus converts the Capp status for the UI. Only the Capp's own
// conditions are returned; the embedded child statuses are deprecated.
func buildStatus(capp *cappv1alpha1.Capp) CappStatusResponse {
	stateStatus := StateStatusResponse{State: capp.Status.StateStatus.State}
	if !capp.Status.StateStatus.LastChange.IsZero() {
		stateStatus.LastChange = capp.Status.StateStatus.LastChange.UTC().Format("2006-01-02T15:04:05Z")
	}

	status := CappStatusResponse{
		Conditions:  conditionsFromK8s(capp.Status.Conditions),
		StateStatus: stateStatus,
		Rollout:     rolloutStatusFromK8s(capp.Status.Rollout),
		DefaultURL:  defaultURLFromK8s(capp),
	}
	if imageUpdate := capp.Status.ImageUpdate; imageUpdate != nil {
		status.ImageUpdate = &ImageUpdateStatusResponse{
			SelectedTag:                   imageUpdate.SelectedTag,
			ResolvedDigest:                imageUpdate.ResolvedDigest,
			ObservedSecretResourceVersion: imageUpdate.ObservedSecretResourceVersion,
			Conditions:                    conditionsFromK8s(imageUpdate.Conditions),
		}
		if imageUpdate.LastObservedTime != nil {
			status.ImageUpdate.LastObservedTime = imageUpdate.LastObservedTime.UTC().Format("2006-01-02T15:04:05Z")
		}
	}
	return status
}

// defaultURLFromK8s returns the URL of the Capp's Knative Service, its default
// route. The operator writes it only to status.knativeObjectStatus, an old
// field that is being replaced by conditions. No condition carries the URL,
// so it is read from there until the operator offers another field.
func defaultURLFromK8s(capp *cappv1alpha1.Capp) string {
	knativeURL := capp.Status.KnativeObjectStatus.URL //nolint:staticcheck // SA1019: the only field that holds the default URL
	if knativeURL == nil {
		return ""
	}
	return knativeURL.String()
}

func conditionsFromK8s(conditions []metav1.Condition) []ConditionResponse {
	result := make([]ConditionResponse, 0, len(conditions))
	for _, condition := range conditions {
		result = append(result, ConditionResponse{
			Type:               condition.Type,
			Status:             string(condition.Status),
			LastTransitionTime: condition.LastTransitionTime.UTC().Format("2006-01-02T15:04:05Z"),
			Reason:             condition.Reason,
			Message:            condition.Message,
		})
	}
	return result
}

func imageUpdateToK8s(req CappRequest) (*cappv1alpha1.ImageUpdateSpec, error) {
	if req.ImageUpdate == nil {
		if req.Image == "" {
			return nil, fmt.Errorf("image is required when imageUpdate is omitted")
		}
		return nil, nil
	}
	if req.Image != "" {
		return nil, fmt.Errorf("image must be omitted when imageUpdate is set")
	}
	if req.ContainerName == "" {
		return nil, fmt.Errorf("containerName is required when imageUpdate is set")
	}

	imageUpdate := req.ImageUpdate
	if imageUpdate.Repository == "" {
		return nil, fmt.Errorf("imageUpdate.repository is required")
	}
	if strings.Contains(imageUpdate.Repository, "@") || strings.LastIndex(imageUpdate.Repository, ":") > strings.LastIndex(imageUpdate.Repository, "/") {
		return nil, fmt.Errorf("imageUpdate.repository must not include a tag or digest")
	}
	if errs := validation.IsDNS1123Subdomain(imageUpdate.CredentialsSecretRef); len(errs) > 0 {
		return nil, fmt.Errorf("imageUpdate.credentialsSecretRef: invalid secret name %q: %s", imageUpdate.CredentialsSecretRef, errs[0])
	}
	if imageUpdate.Tag == nil && imageUpdate.Semver == nil {
		return nil, fmt.Errorf("imageUpdate: exactly one of tag or semver is required")
	}
	if imageUpdate.Tag != nil && imageUpdate.Semver != nil {
		return nil, fmt.Errorf("imageUpdate: tag and semver are mutually exclusive")
	}

	result := &cappv1alpha1.ImageUpdateSpec{
		ContainerName:        req.ContainerName,
		Repository:           imageUpdate.Repository,
		CredentialsSecretRef: cappv1alpha1.ImageUpdateSecretReference{Name: imageUpdate.CredentialsSecretRef},
	}
	if imageUpdate.Tag != nil {
		if *imageUpdate.Tag == "" {
			return nil, fmt.Errorf("imageUpdate.tag must not be empty")
		}
		result.Tag = imageUpdate.Tag
		return result, nil
	}
	if imageUpdate.Semver.Range == "" {
		return nil, fmt.Errorf("imageUpdate.semver.range is required")
	}
	result.Semver = &cappv1alpha1.ImageUpdateSemver{
		Range:  imageUpdate.Semver.Range,
		Prefix: imageUpdate.Semver.Prefix,
	}
	return result, nil
}

// setReloadOnBoundResourceChange sets or removes the opt-in annotation that
// makes Secret/ConfigMap updates restart the Capp.
func setReloadOnBoundResourceChange(capp *cappv1alpha1.Capp, enabled bool) {
	if !enabled {
		delete(capp.Annotations, consts.BoundResourceRolloutAnnotation)
		return
	}
	if capp.Annotations == nil {
		capp.Annotations = map[string]string{}
	}
	capp.Annotations[consts.BoundResourceRolloutAnnotation] = consts.BoundResourceRolloutEnabled
}

// filterAnnotations removes internal Kubernetes annotations (kubectl.kubernetes.io/*)
// from the response to avoid leaking operational metadata to the frontend.
func filterAnnotations(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		// Keep only non-internal annotations.
		if len(k) < 20 || k[:20] != "kubectl.kubernetes.i" {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// nfsVolumesToK8s keeps the current version of a volume when the request omits
// it, so clients that predate the field don't reset it.
func nfsVolumesToK8s(volumes []NFSVolume, existing *cappv1alpha1.Capp) ([]cappv1alpha1.NFSVolume, error) {
	currentVersions := map[string]string{}
	if existing != nil {
		for _, v := range existing.Spec.VolumesSpec.NFSVolumes {
			currentVersions[v.Name] = v.NFSVersion
		}
	}
	nfsVols := make([]cappv1alpha1.NFSVolume, 0, len(volumes))
	for _, v := range volumes {
		qty, err := resource.ParseQuantity(v.Capacity)
		if err != nil {
			return nil, fmt.Errorf("invalid NFS volume capacity %q: %w", v.Capacity, err)
		}
		nfsVols = append(nfsVols, cappv1alpha1.NFSVolume{
			Name:       v.Name,
			Server:     v.Server,
			Path:       v.Path,
			Capacity:   corev1.ResourceList{corev1.ResourceStorage: qty},
			NFSVersion: cmp.Or(v.NFSVersion, currentVersions[v.Name]),
		})
	}
	return nfsVols, nil
}

// imagePullSecretsToK8s validates Secret names and converts them to pod-spec
// references. Existence of the Secrets is not checked, matching env and volume refs.
func imagePullSecretsToK8s(names []string) ([]corev1.LocalObjectReference, error) {
	if len(names) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(names))
	refs := make([]corev1.LocalObjectReference, 0, len(names))
	for _, name := range names {
		if errs := validation.IsDNS1123Subdomain(name); len(errs) > 0 {
			return nil, fmt.Errorf("imagePullSecrets: invalid secret name %q: %s", name, errs[0])
		}
		if _, dup := seen[name]; dup {
			return nil, fmt.Errorf("imagePullSecrets: duplicate secret name %q", name)
		}
		seen[name] = struct{}{}
		refs = append(refs, corev1.LocalObjectReference{Name: name})
	}
	return refs, nil
}

// setContainerProtocol sets the name of the container's port, which is how
// Knative picks the protocol. An omitted protocol is kept.
func setContainerProtocol(container *corev1.Container, protocol ContainerProtocol) error {
	switch protocol {
	case "":
		return nil
	case ContainerProtocolHTTP1:
		// Only h2c is cleared: any other change would start a new revision for nothing.
		if containerProtocolFromK8s(container.Ports) != ContainerProtocolH2C {
			return nil
		}
		port := container.Ports[0]
		port.Name = ""
		container.Ports = []corev1.ContainerPort{port}
		return nil
	case ContainerProtocolH2C:
		port := corev1.ContainerPort{ContainerPort: defaultContainerPort}
		if len(container.Ports) > 0 {
			port = container.Ports[0]
		}
		port.Name = string(ContainerProtocolH2C)
		container.Ports = []corev1.ContainerPort{port}
		return nil
	default:
		return fmt.Errorf("containerProtocol: %q is not supported, must be %q or %q", protocol, ContainerProtocolHTTP1, ContainerProtocolH2C)
	}
}

func containerProtocolFromK8s(ports []corev1.ContainerPort) ContainerProtocol {
	if len(ports) > 0 && ports[0].Name == string(ContainerProtocolH2C) {
		return ContainerProtocolH2C
	}
	return ContainerProtocolHTTP1
}

// defaultContainerPort is Knative's default, written when h2c is asked for
// without a port, because a port entry needs a number.
const defaultContainerPort = 8080

// reservedContainerPorts are the queue-proxy and profiling ports Knative
// rejects on the user container.
var reservedContainerPorts = sets.New[int32](
	networking.BackendHTTPPort,
	networking.BackendHTTP2Port,
	networking.QueueAdminPort,
	networking.AutoscalingQueueMetricsPort,
	networking.UserQueueMetricsPort,
	runtime.ProfilingDefaultPort,
)

// validateContainerPort applies Knative's port rules here, because the
// operator webhook does not check them and a port Knative rejects would
// otherwise surface only later, in the Capp status.
func validateContainerPort(port int32) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("containerPort: %d is out of range, must be between 1 and 65535", port)
	}
	if reservedContainerPorts.Has(port) {
		return fmt.Errorf("containerPort: %d is reserved by Knative", port)
	}
	return nil
}
