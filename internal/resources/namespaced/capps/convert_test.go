package capps

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/resources/consts"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	kapis "knative.dev/pkg/apis"
	duckv1 "knative.dev/pkg/apis/duck/v1"
	knativev1 "knative.dev/serving/pkg/apis/serving/v1"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func minimalSizes() config.CappSizes {
	small := config.ResourceSize{
		Requests: config.ResourceQuantities{CPU: "100m", Memory: "128Mi"},
		Limits:   config.ResourceQuantities{CPU: "200m", Memory: "256Mi"},
	}
	medium := config.ResourceSize{
		Requests: config.ResourceQuantities{CPU: "200m", Memory: "256Mi"},
		Limits:   config.ResourceQuantities{CPU: "400m", Memory: "512Mi"},
	}
	large := config.ResourceSize{
		Requests: config.ResourceQuantities{CPU: "400m", Memory: "512Mi"},
		Limits:   config.ResourceQuantities{CPU: "800m", Memory: "1Gi"},
	}
	return config.CappSizes{
		Small:  small,
		Medium: medium,
		Large:  large,
	}
}

func minimalRequest() CappRequest {
	return CappRequest{
		Name:  "my-app",
		Image: "nginx:latest",
	}
}

func minimalCapp() *cappv1alpha1.Capp {
	return &cappv1alpha1.Capp{
		ObjectMeta: metav1.ObjectMeta{Name: "my-app", Namespace: "ns1"},
		Spec: cappv1alpha1.CappSpec{
			ConfigurationSpec: knativev1.ConfigurationSpec{
				Template: knativev1.RevisionTemplateSpec{
					Spec: knativev1.RevisionSpec{
						PodSpec: corev1.PodSpec{
							Containers: []corev1.Container{{Name: "main", Image: "nginx:latest"}},
						},
					},
				},
			},
		},
	}
}

// -- ToK8s tests --

func TestToK8s_MinimalRequest(t *testing.T) {
	capp, err := ToK8s(minimalRequest(), nil, "ns1", minimalSizes())
	require.NoError(t, err)
	require.NotNil(t, capp)
	assert.Equal(t, "my-app", capp.Name)
	assert.Equal(t, "ns1", capp.Namespace)
	assert.Equal(t, "Capp", capp.Kind)
	assert.Len(t, capp.Spec.ConfigurationSpec.Template.Spec.Containers, 1)
	assert.Equal(t, "nginx:latest", capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Image)
}

func TestToK8s_WithRoute(t *testing.T) {
	req := minimalRequest()
	timeout := int64(30)
	req.RouteSpec = &RouteSpec{Hostname: "app.example.com", TLSEnabled: true, RouteTimeoutSeconds: &timeout}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, "app.example.com", capp.Spec.RouteSpec.Hostname)
	assert.True(t, capp.Spec.RouteSpec.TlsEnabled)
	require.NotNil(t, capp.Spec.RouteSpec.RouteTimeoutSeconds)
	assert.Equal(t, int64(30), *capp.Spec.RouteSpec.RouteTimeoutSeconds)
}

func TestToK8s_WithLogSpec(t *testing.T) {
	req := minimalRequest()
	req.LogSpec = &LogSpec{Type: "elastic", Host: "es.example.com", Target: "logs", User: "admin", PasswordSecret: "pw-secret", PasswordKey: "password"}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, cappv1alpha1.LogType("elastic"), capp.Spec.LogSpec.Type)
	assert.Equal(t, "es.example.com", capp.Spec.LogSpec.Host)
	assert.Equal(t, "password", capp.Spec.LogSpec.PasswordKey)
}

func TestToK8s_WithNFSVolumes(t *testing.T) {
	req := minimalRequest()
	req.NFSVolumes = []NFSVolume{{Name: "data", Server: "nfs.local", Path: "/export", Capacity: "10Gi"}}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	require.Len(t, capp.Spec.VolumesSpec.NFSVolumes, 1)
	assert.Equal(t, "data", capp.Spec.VolumesSpec.NFSVolumes[0].Name)
}

func TestToK8s_NFSVersion(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.VolumesSpec.NFSVolumes = []cappv1alpha1.NFSVolume{{Name: "data", NFSVersion: "3"}}

	for name, tc := range map[string]struct {
		existing *cappv1alpha1.Capp
		volume   string
		version  string
		want     string
	}{
		"omitted on create leaves the CRD default":    {nil, "data", "", ""},
		"omitted on update keeps the current version": {existing, "data", "", "3"},
		"omitted for a new volume leaves the default": {existing, "other", "", ""},
		"set on update replaces the current version":  {existing, "data", "4.2", "4.2"},
	} {
		t.Run(name, func(t *testing.T) {
			req := minimalRequest()
			req.NFSVolumes = []NFSVolume{{Name: tc.volume, Server: "nfs.local", Path: "/export", Capacity: "10Gi", NFSVersion: tc.version}}
			capp, err := ToK8s(req, tc.existing, "ns1", minimalSizes())
			require.NoError(t, err)
			require.Len(t, capp.Spec.VolumesSpec.NFSVolumes, 1)
			assert.Equal(t, tc.want, capp.Spec.VolumesSpec.NFSVolumes[0].NFSVersion)
		})
	}
}

func TestToK8s_InvalidNFSCapacity(t *testing.T) {
	req := minimalRequest()
	req.NFSVolumes = []NFSVolume{{Name: "data", Server: "nfs.local", Path: "/export", Capacity: "not-a-quantity"}}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid NFS volume capacity")
}

func TestToK8s_WithScaleSpec(t *testing.T) {
	req := minimalRequest()
	minReplicas, maxReplicas, scaleDelaySeconds := int32(2), int32(5), int32(30)
	req.ScaleSpec = ScaleSpec{Metric: "cpu", MinReplicas: &minReplicas, MaxReplicas: &maxReplicas, ScaleDelaySeconds: &scaleDelaySeconds}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, "cpu", capp.Spec.ScaleSpec.Metric)
	require.NotNil(t, capp.Spec.ScaleSpec.MinReplicas)
	assert.Equal(t, int32(2), *capp.Spec.ScaleSpec.MinReplicas)
	require.NotNil(t, capp.Spec.ScaleSpec.MaxReplicas)
	assert.Equal(t, int32(5), *capp.Spec.ScaleSpec.MaxReplicas)
	require.NotNil(t, capp.Spec.ScaleSpec.ScaleDelaySeconds)
	assert.Equal(t, int32(30), *capp.Spec.ScaleSpec.ScaleDelaySeconds)
}

func TestToK8s_WithEnvVars(t *testing.T) {
	req := minimalRequest()
	req.Env = []EnvVar{{Name: "FOO", Value: "bar"}}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	require.Len(t, capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env, 1)
	assert.Equal(t, "FOO", capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env[0].Name)
}

func TestToK8s_WithVolumeMounts(t *testing.T) {
	req := minimalRequest()
	req.VolumeMounts = []VolumeMount{{Name: "data", MountPath: "/data"}}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	require.Len(t, capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].VolumeMounts, 1)
	assert.Equal(t, "/data", capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].VolumeMounts[0].MountPath)
}

func TestToK8s_ExistingPreservedOnUpdate(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Limits: corev1.ResourceList{"cpu": resource.MustParse("500m")},
	}
	req := minimalRequest()
	updated, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	require.NotNil(t, updated)
	assert.Equal(t, resource.MustParse("500m"), updated.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources.Limits["cpu"])
}

func TestToK8s_ImageUpdate(t *testing.T) {
	tag := "stable"
	req := CappRequest{
		Name:          "my-app",
		ContainerName: "web",
		ImageUpdate: &ImageUpdate{
			Repository:           "ghcr.io/example/my-app",
			CredentialsSecretRef: "registry-credentials",
			Tag:                  &tag,
		},
	}

	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Empty(t, capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Image)
	require.NotNil(t, capp.Spec.ImageUpdate)
	assert.Equal(t, req.ContainerName, capp.Spec.ImageUpdate.ContainerName)
	assert.Equal(t, req.ImageUpdate.Repository, capp.Spec.ImageUpdate.Repository)
	assert.Equal(t, req.ImageUpdate.CredentialsSecretRef, capp.Spec.ImageUpdate.CredentialsSecretRef.Name)
	assert.Equal(t, req.ImageUpdate.Tag, capp.Spec.ImageUpdate.Tag)

	resp := FromK8s(capp, minimalSizes())
	assert.Equal(t, req.ImageUpdate, resp.ImageUpdate)
}

func TestToK8s_ImageUpdateSemver(t *testing.T) {
	req := CappRequest{
		Name:          "my-app",
		ContainerName: "web",
		ImageUpdate: &ImageUpdate{
			Repository:           "ghcr.io/example/my-app",
			CredentialsSecretRef: "registry-credentials",
			Semver:               &ImageUpdateSemver{Range: ">=1.0.0 <2.0.0", Prefix: "v"},
		},
	}

	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	require.NotNil(t, capp.Spec.ImageUpdate)
	require.NotNil(t, capp.Spec.ImageUpdate.Semver)
	assert.Equal(t, req.ImageUpdate.Semver.Range, capp.Spec.ImageUpdate.Semver.Range)
	assert.Equal(t, req.ImageUpdate.Semver.Prefix, capp.Spec.ImageUpdate.Semver.Prefix)
	assert.Nil(t, capp.Spec.ImageUpdate.Tag)

	assert.Equal(t, req.ImageUpdate, FromK8s(capp, minimalSizes()).ImageUpdate)
}

func TestToK8s_ImageUpdateValidation(t *testing.T) {
	tag := "stable"
	cases := []struct {
		name string
		req  CappRequest
	}{
		{name: "static image is required", req: CappRequest{Name: "my-app"}},
		{
			name: "tracked image cannot also be static",
			req: CappRequest{Name: "my-app", Image: "nginx", ContainerName: "web", ImageUpdate: &ImageUpdate{
				Repository: "ghcr.io/example/my-app", CredentialsSecretRef: "registry-credentials", Tag: &tag,
			}},
		},
		{
			name: "tracked image requires a container name",
			req: CappRequest{Name: "my-app", ImageUpdate: &ImageUpdate{
				Repository: "ghcr.io/example/my-app", CredentialsSecretRef: "registry-credentials", Tag: &tag,
			}},
		},
		{
			name: "tracked image requires one selector",
			req: CappRequest{Name: "my-app", ContainerName: "web", ImageUpdate: &ImageUpdate{
				Repository: "ghcr.io/example/my-app", CredentialsSecretRef: "registry-credentials",
			}},
		},
		{
			name: "tracked image rejects both selectors",
			req: CappRequest{Name: "my-app", ContainerName: "web", ImageUpdate: &ImageUpdate{
				Repository: "ghcr.io/example/my-app", CredentialsSecretRef: "registry-credentials", Tag: &tag,
				Semver: &ImageUpdateSemver{Range: ">=1.0.0"},
			}},
		},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ToK8s(tt.req, nil, "ns1", minimalSizes())
			require.Error(t, err)
		})
	}
}

// -- FromK8s tests --

func TestEnvVars_UnrepresentableSourceSurvivesAnUpdate(t *testing.T) {
	podIP := corev1.EnvVar{Name: "POD_IP", ValueFrom: &corev1.EnvVarSource{FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.podIP"}}}
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{Name: "LOG_LEVEL", Value: "debug"}, podIP}

	got := FromK8s(existing, minimalSizes())
	assert.Equal(t, []EnvVar{{Name: "LOG_LEVEL", Value: "debug"}}, got.Env, "a fieldRef cannot be expressed, so it is left out rather than sent as an empty valueFrom")

	req := minimalRequest()
	req.Env = got.Env
	updated, err := ToK8s(req, existing, "default", minimalSizes())
	require.NoError(t, err, "a GET response must be accepted back")
	assert.Equal(t, []corev1.EnvVar{{Name: "LOG_LEVEL", Value: "debug"}, podIP}, updated.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env)
}

func TestFromK8s_MinimalCapp(t *testing.T) {
	capp := minimalCapp()
	resp := FromK8s(capp, config.CappSizes{})
	assert.Equal(t, "my-app", resp.Name)
	assert.Equal(t, "ns1", resp.Namespace)
	assert.Equal(t, "nginx:latest", resp.Image)
	assert.Equal(t, "main", resp.ContainerName)
}

func TestFromK8s_WithHostname(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.RouteSpec.Hostname = "app.example.com"
	resp := FromK8s(capp, config.CappSizes{})
	require.NotNil(t, resp.RouteSpec)
	assert.Equal(t, "app.example.com", resp.RouteSpec.Hostname)
}

func TestFromK8s_WithTLS(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.RouteSpec.TlsEnabled = true
	resp := FromK8s(capp, config.CappSizes{})
	require.NotNil(t, resp.RouteSpec)
	assert.True(t, resp.RouteSpec.TLSEnabled)
}

func TestFromK8s_WithTimeout(t *testing.T) {
	capp := minimalCapp()
	timeout := int64(60)
	capp.Spec.RouteSpec.RouteTimeoutSeconds = &timeout
	resp := FromK8s(capp, config.CappSizes{})
	require.NotNil(t, resp.RouteSpec)
	require.NotNil(t, resp.RouteSpec.RouteTimeoutSeconds)
	assert.Equal(t, int64(60), *resp.RouteSpec.RouteTimeoutSeconds)
}

func TestFromK8s_WithLogSpec(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.LogSpec = cappv1alpha1.LogSpec{Type: "elastic", Host: "es.local", PasswordKey: "password"}
	resp := FromK8s(capp, config.CappSizes{})
	require.NotNil(t, resp.LogSpec)
	assert.Equal(t, "elastic", resp.LogSpec.Type)
	assert.Equal(t, "password", resp.LogSpec.PasswordKey)
}

func TestFromK8s_WithNFSVolumes(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.VolumesSpec.NFSVolumes = []cappv1alpha1.NFSVolume{
		{Name: "vol", Server: "nfs.local", Path: "/export", Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}},
	}
	resp := FromK8s(capp, config.CappSizes{})
	require.Len(t, resp.NFSVolumes, 1)
	assert.Equal(t, "10Gi", resp.NFSVolumes[0].Capacity)
}

func TestFromK8s_WithScaleSpec(t *testing.T) {
	capp := minimalCapp()
	minReplicas, maxReplicas, scaleDelaySeconds := int32(3), int32(8), int32(60)
	capp.Spec.ScaleSpec = cappv1alpha1.ScaleSpec{Metric: "cpu", MinReplicas: &minReplicas, MaxReplicas: &maxReplicas, ScaleDelaySeconds: &scaleDelaySeconds}
	resp := FromK8s(capp, config.CappSizes{})
	assert.Equal(t, "cpu", resp.ScaleSpec.Metric)
	require.NotNil(t, resp.ScaleSpec.MinReplicas)
	assert.Equal(t, int32(3), *resp.ScaleSpec.MinReplicas)
	require.NotNil(t, resp.ScaleSpec.MaxReplicas)
	assert.Equal(t, int32(8), *resp.ScaleSpec.MaxReplicas)
	require.NotNil(t, resp.ScaleSpec.ScaleDelaySeconds)
	assert.Equal(t, int32(60), *resp.ScaleSpec.ScaleDelaySeconds)
}

func TestFromK8s_CreationTimestamp_Formatted(t *testing.T) {
	capp := minimalCapp()
	capp.CreationTimestamp = metav1.Now()
	resp := FromK8s(capp, config.CappSizes{})
	assert.NotEmpty(t, resp.CreatedAt)
	assert.Contains(t, resp.CreatedAt, "T")
}

func TestFromK8s_NoRouteSpec_WhenEmpty(t *testing.T) {
	capp := minimalCapp()
	resp := FromK8s(capp, config.CappSizes{})
	assert.Nil(t, resp.RouteSpec)
}

func TestFromK8s_NoLogSpec_WhenEmpty(t *testing.T) {
	capp := minimalCapp()
	resp := FromK8s(capp, config.CappSizes{})
	assert.Nil(t, resp.LogSpec)
}

func TestToK8s_EnvVarValueFrom_SecretKeyRef(t *testing.T) {
	req := minimalRequest()
	req.Env = []EnvVar{{
		Name:      "DB_PASS",
		ValueFrom: &EnvVarSource{SecretKeyRef: &KeySelector{Name: "db-secret", Key: "password"}},
	}}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	env := capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env
	require.Len(t, env, 1)
	require.NotNil(t, env[0].ValueFrom)
	require.NotNil(t, env[0].ValueFrom.SecretKeyRef)
	assert.Equal(t, "db-secret", env[0].ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, "password", env[0].ValueFrom.SecretKeyRef.Key)
	assert.Nil(t, env[0].ValueFrom.ConfigMapKeyRef)
}

func TestToK8s_EnvVarValueFrom_ConfigMapKeyRef(t *testing.T) {
	req := minimalRequest()
	req.Env = []EnvVar{{
		Name:      "LOG_LEVEL",
		ValueFrom: &EnvVarSource{ConfigMapKeyRef: &KeySelector{Name: "app-config", Key: "log.level"}},
	}}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	env := capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env
	require.Len(t, env, 1)
	require.NotNil(t, env[0].ValueFrom)
	require.NotNil(t, env[0].ValueFrom.ConfigMapKeyRef)
	assert.Equal(t, "app-config", env[0].ValueFrom.ConfigMapKeyRef.Name)
	assert.Equal(t, "log.level", env[0].ValueFrom.ConfigMapKeyRef.Key)
	assert.Nil(t, env[0].ValueFrom.SecretKeyRef)
}

func TestToK8s_EnvVarValueFrom_BothRefs_Error(t *testing.T) {
	req := minimalRequest()
	req.Env = []EnvVar{{
		Name: "AMBIGUOUS",
		ValueFrom: &EnvVarSource{
			SecretKeyRef:    &KeySelector{Name: "s", Key: "k"},
			ConfigMapKeyRef: &KeySelector{Name: "c", Key: "k"},
		},
	}}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "AMBIGUOUS")
	assert.Contains(t, err.Error(), "exactly one")
}

func TestToK8s_EnvVarValueFrom_NeitherRef_Error(t *testing.T) {
	req := minimalRequest()
	req.Env = []EnvVar{{Name: "EMPTY", ValueFrom: &EnvVarSource{}}}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "EMPTY")
	assert.Contains(t, err.Error(), "exactly one")
}

func TestToK8s_SecretVolumes(t *testing.T) {
	req := minimalRequest()
	req.SecretVolumes = []SecretVolume{{Name: "sec-vol", SecretName: "my-secret", MountPath: "/etc/sec"}}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	podSpec := capp.Spec.ConfigurationSpec.Template.Spec
	require.Len(t, podSpec.Volumes, 1)
	require.NotNil(t, podSpec.Volumes[0].Secret)
	assert.Equal(t, "my-secret", podSpec.Volumes[0].Secret.SecretName)
	mounts := podSpec.Containers[0].VolumeMounts
	require.Len(t, mounts, 1)
	assert.Equal(t, "sec-vol", mounts[0].Name)
	assert.Equal(t, "/etc/sec", mounts[0].MountPath)
}

func TestToK8s_ConfigMapVolumes(t *testing.T) {
	req := minimalRequest()
	req.ConfigMapVolumes = []ConfigMapVolume{{Name: "cm-vol", ConfigMapName: "my-config", MountPath: "/etc/cfg"}}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	podSpec := capp.Spec.ConfigurationSpec.Template.Spec
	require.Len(t, podSpec.Volumes, 1)
	require.NotNil(t, podSpec.Volumes[0].ConfigMap)
	assert.Equal(t, "my-config", podSpec.Volumes[0].ConfigMap.Name)
	mounts := podSpec.Containers[0].VolumeMounts
	require.Len(t, mounts, 1)
	assert.Equal(t, "cm-vol", mounts[0].Name)
	assert.Equal(t, "/etc/cfg", mounts[0].MountPath)
}

func TestToK8s_DuplicateVolumeName_SecretVsVolumeMount(t *testing.T) {
	req := minimalRequest()
	req.VolumeMounts = []VolumeMount{{Name: "vol", MountPath: "/a"}}
	req.SecretVolumes = []SecretVolume{{Name: "vol", SecretName: "s", MountPath: "/b"}}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vol")
}

func TestToK8s_DuplicateVolumeName_ConfigMapVsSecret(t *testing.T) {
	req := minimalRequest()
	req.SecretVolumes = []SecretVolume{{Name: "vol", SecretName: "s", MountPath: "/a"}}
	req.ConfigMapVolumes = []ConfigMapVolume{{Name: "vol", ConfigMapName: "c", MountPath: "/b"}}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "vol")
}

func TestFromK8s_SecretVolumes_RoundTrip(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.Volumes = []corev1.Volume{{
		Name:         "sec-vol",
		VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "my-secret"}},
	}}
	capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{
		Name: "sec-vol", MountPath: "/etc/sec",
	}}
	resp := FromK8s(capp, config.CappSizes{})
	require.Len(t, resp.SecretVolumes, 1)
	assert.Equal(t, "sec-vol", resp.SecretVolumes[0].Name)
	assert.Equal(t, "my-secret", resp.SecretVolumes[0].SecretName)
	assert.Equal(t, "/etc/sec", resp.SecretVolumes[0].MountPath)
}

func TestFromK8s_ConfigMapVolumes_RoundTrip(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.Volumes = []corev1.Volume{{
		Name: "cm-vol",
		VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: "my-config"},
		}},
	}}
	capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{
		Name: "cm-vol", MountPath: "/etc/cfg",
	}}
	resp := FromK8s(capp, config.CappSizes{})
	require.Len(t, resp.ConfigMapVolumes, 1)
	assert.Equal(t, "cm-vol", resp.ConfigMapVolumes[0].Name)
	assert.Equal(t, "my-config", resp.ConfigMapVolumes[0].ConfigMapName)
	assert.Equal(t, "/etc/cfg", resp.ConfigMapVolumes[0].MountPath)
}

// -- PUT semantics: full replacement, not partial update --

func TestToK8s_UpdateClearsEnvWhenNotProvided(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env = []corev1.EnvVar{
		{Name: "OLD_VAR", Value: "old"},
	}
	updated, err := ToK8s(minimalRequest(), existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Empty(t, updated.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env)
}

func TestToK8s_UpdateClearsVolumesWhenNotProvided(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Volumes = []corev1.Volume{{
		Name:         "old-vol",
		VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "old-secret"}},
	}}
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{
		Name: "old-vol", MountPath: "/old",
	}}
	updated, err := ToK8s(minimalRequest(), existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Empty(t, updated.Spec.ConfigurationSpec.Template.Spec.Volumes)
	assert.Empty(t, updated.Spec.ConfigurationSpec.Template.Spec.Containers[0].VolumeMounts)
}

func TestToK8s_UpdateReplacesOldPodVolumes(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Volumes = []corev1.Volume{{
		Name:         "old-vol",
		VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "old-secret"}},
	}}
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].VolumeMounts = []corev1.VolumeMount{{
		Name: "old-vol", MountPath: "/old",
	}}
	req := minimalRequest()
	req.SecretVolumes = []SecretVolume{{Name: "new-vol", SecretName: "new-secret", MountPath: "/new"}}
	updated, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	podSpec := updated.Spec.ConfigurationSpec.Template.Spec
	require.Len(t, podSpec.Volumes, 1)
	assert.Equal(t, "new-vol", podSpec.Volumes[0].Name)
	require.Len(t, podSpec.Containers[0].VolumeMounts, 1)
	assert.Equal(t, "new-vol", podSpec.Containers[0].VolumeMounts[0].Name)
}

func TestToK8s_UpdateClearsRouteSpecWhenNil(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.RouteSpec = cappv1alpha1.RouteSpec{Hostname: "app.example.com"}
	updated, err := ToK8s(minimalRequest(), existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, cappv1alpha1.RouteSpec{}, updated.Spec.RouteSpec)
}

func TestToK8s_UpdateClearsLogSpecWhenNil(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.LogSpec = cappv1alpha1.LogSpec{Type: "elastic", Host: "es.local"}
	updated, err := ToK8s(minimalRequest(), existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, cappv1alpha1.LogSpec{}, updated.Spec.LogSpec)
}

func TestToK8s_UpdateClearsNFSVolumesWhenNotProvided(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.VolumesSpec = cappv1alpha1.VolumesSpec{
		NFSVolumes: []cappv1alpha1.NFSVolume{{Name: "old-nfs", Server: "nfs.local", Path: "/export"}},
	}
	updated, err := ToK8s(minimalRequest(), existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Empty(t, updated.Spec.VolumesSpec.NFSVolumes)
}

func TestToK8s_SetResourceBySize(t *testing.T) {
	req := minimalRequest()
	req.Size = "medium"
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	resources := capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources
	assert.Equal(t, resource.MustParse("200m"), resources.Requests["cpu"])
	assert.Equal(t, resource.MustParse("256Mi"), resources.Requests["memory"])
	assert.Equal(t, resource.MustParse("400m"), resources.Limits["cpu"])
	assert.Equal(t, resource.MustParse("512Mi"), resources.Limits["memory"])
}

func TestToK8s_PreserveResourcesIfSizeNotSet(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{"cpu": resource.MustParse("500m")},
		Limits:   corev1.ResourceList{"memory": resource.MustParse("1Gi")},
	}
	req := minimalRequest()
	req.Size = "" // Size not set, should preserve existing resources
	updated, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	resources := updated.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources
	assert.Equal(t, resource.MustParse("500m"), resources.Requests["cpu"])
	assert.Equal(t, resource.MustParse("1Gi"), resources.Limits["memory"])
}

func TestToK8s_InvalidSize(t *testing.T) {
	req := minimalRequest()
	req.Size = "extra-large" // Not defined in sizes config
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid size")
}

func TestFromK8s_UnmountedVolume_Skipped(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.Volumes = []corev1.Volume{{
		Name:         "orphan",
		VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "s"}},
	}}
	// No VolumeMounts entry for "orphan".
	resp := FromK8s(capp, config.CappSizes{})
	assert.Empty(t, resp.SecretVolumes)
}

func TestFromK8s_EnvVarValueFrom_SecretKeyRef(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{
		Name: "DB_PASS",
		ValueFrom: &corev1.EnvVarSource{
			SecretKeyRef: &corev1.SecretKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "db-secret"},
				Key:                  "password",
			},
		},
	}}
	resp := FromK8s(capp, config.CappSizes{})
	require.Len(t, resp.Env, 1)
	require.NotNil(t, resp.Env[0].ValueFrom)
	require.NotNil(t, resp.Env[0].ValueFrom.SecretKeyRef)
	assert.Equal(t, "db-secret", resp.Env[0].ValueFrom.SecretKeyRef.Name)
	assert.Equal(t, "password", resp.Env[0].ValueFrom.SecretKeyRef.Key)
}

func TestFromK8s_EnvVarValueFrom_ConfigMapKeyRef(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Env = []corev1.EnvVar{{
		Name: "LOG_LEVEL",
		ValueFrom: &corev1.EnvVarSource{
			ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
				LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"},
				Key:                  "log.level",
			},
		},
	}}
	resp := FromK8s(capp, config.CappSizes{})
	require.Len(t, resp.Env, 1)
	require.NotNil(t, resp.Env[0].ValueFrom)
	require.NotNil(t, resp.Env[0].ValueFrom.ConfigMapKeyRef)
	assert.Equal(t, "app-config", resp.Env[0].ValueFrom.ConfigMapKeyRef.Name)
	assert.Equal(t, "log.level", resp.Env[0].ValueFrom.ConfigMapKeyRef.Key)
}

// -- filterAnnotations tests --

func TestFilterAnnotations_StripKubectl(t *testing.T) {
	annotations := map[string]string{
		"kubectl.kubernetes.io/last-applied-configuration": "{}",
		"app.example.com/version":                          "1.0",
	}
	result := filterAnnotations(annotations)
	assert.Len(t, result, 1)
	assert.Equal(t, "1.0", result["app.example.com/version"])
}

func TestFilterAnnotations_EmptyInput(t *testing.T) {
	assert.Nil(t, filterAnnotations(nil))
	assert.Nil(t, filterAnnotations(map[string]string{}))
}

func TestFilterAnnotations_AllStripped(t *testing.T) {
	annotations := map[string]string{
		"kubectl.kubernetes.io/last-applied-configuration": "{}",
	}
	assert.Nil(t, filterAnnotations(annotations))
}

// -- Resolved resources in CappResponse --

func TestFromK8s_ResourcesPopulatedFromSize(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("200m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("400m"),
			corev1.ResourceMemory: resource.MustParse("512Mi"),
		},
	}
	resp := FromK8s(capp, minimalSizes())
	assert.Equal(t, CappSize("medium"), resp.Size)
	require.NotNil(t, resp.Resources)
	require.NotNil(t, resp.Resources.Requests)
	assert.Equal(t, "200m", resp.Resources.Requests.CPU)
	assert.Equal(t, "256Mi", resp.Resources.Requests.Memory)
	require.NotNil(t, resp.Resources.Limits)
	assert.Equal(t, "400m", resp.Resources.Limits.CPU)
	assert.Equal(t, "512Mi", resp.Resources.Limits.Memory)
}

func TestFromK8s_ResourcesPopulatedForCustom(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("350m"),
			corev1.ResourceMemory: resource.MustParse("384Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("700m"),
			corev1.ResourceMemory: resource.MustParse("768Mi"),
		},
	}
	resp := FromK8s(capp, minimalSizes())
	assert.Empty(t, resp.Size, "custom resources should not match any t-shirt size")
	require.NotNil(t, resp.Resources)
	assert.Equal(t, "350m", resp.Resources.Requests.CPU)
	assert.Equal(t, "700m", resp.Resources.Limits.CPU)
}

func TestFromK8s_ResourcesNilWhenNoResources(t *testing.T) {
	capp := minimalCapp()
	resp := FromK8s(capp, minimalSizes())
	assert.Nil(t, resp.Resources)
}

// -- Custom resources tests --

func TestToK8s_CustomResources(t *testing.T) {
	req := minimalRequest()
	req.CustomResources = &ResourceSpec{
		Requests: &ResourceQuantities{CPU: "250m", Memory: "256Mi"},
		Limits:   &ResourceQuantities{CPU: "500m", Memory: "512Mi"},
	}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	resources := capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources
	assert.Equal(t, resource.MustParse("250m"), resources.Requests[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("256Mi"), resources.Requests[corev1.ResourceMemory])
	assert.Equal(t, resource.MustParse("500m"), resources.Limits[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("512Mi"), resources.Limits[corev1.ResourceMemory])
}

func TestToK8s_CustomResources_PartialRequestsOnly(t *testing.T) {
	req := minimalRequest()
	req.CustomResources = &ResourceSpec{
		Requests: &ResourceQuantities{CPU: "100m"},
	}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	resources := capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources
	assert.Equal(t, resource.MustParse("100m"), resources.Requests[corev1.ResourceCPU])
	_, hasMemReq := resources.Requests[corev1.ResourceMemory]
	assert.False(t, hasMemReq, "memory request should not be set")
	assert.Empty(t, resources.Limits, "limits should be empty when not specified")
}

func TestToK8s_SizeAndCustomResources_MutualExclusion(t *testing.T) {
	req := minimalRequest()
	req.Size = CappSizeSmall
	req.CustomResources = &ResourceSpec{
		Requests: &ResourceQuantities{CPU: "100m"},
	}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mutually exclusive")
}

func TestToK8s_CustomResources_InvalidQuantity(t *testing.T) {
	req := minimalRequest()
	req.CustomResources = &ResourceSpec{
		Requests: &ResourceQuantities{CPU: "not-a-quantity"},
	}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "requests.cpu")
}

func TestToK8s_CustomResources_PreservedOnUpdateWhenNotSet(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources = corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("300m")},
		Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("768Mi")},
	}
	req := minimalRequest()
	updated, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	resources := updated.Spec.ConfigurationSpec.Template.Spec.Containers[0].Resources
	assert.Equal(t, resource.MustParse("300m"), resources.Requests[corev1.ResourceCPU])
	assert.Equal(t, resource.MustParse("768Mi"), resources.Limits[corev1.ResourceMemory])
}

func TestFromK8s_CustomResources_RoundTrip(t *testing.T) {
	req := minimalRequest()
	req.CustomResources = &ResourceSpec{
		Requests: &ResourceQuantities{CPU: "250m", Memory: "256Mi"},
		Limits:   &ResourceQuantities{CPU: "500m", Memory: "512Mi"},
	}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)

	resp := FromK8s(capp, minimalSizes())
	assert.Empty(t, resp.Size, "custom resources should not match any t-shirt size")
	require.NotNil(t, resp.Resources)
	assert.Equal(t, "250m", resp.Resources.Requests.CPU)
	assert.Equal(t, "256Mi", resp.Resources.Requests.Memory)
	assert.Equal(t, "500m", resp.Resources.Limits.CPU)
	assert.Equal(t, "512Mi", resp.Resources.Limits.Memory)
}

func TestToK8s_ImagePullSecrets(t *testing.T) {
	req := minimalRequest()
	req.ImagePullSecrets = []string{"ghcr-pull-secret", "quay-pull-secret"}
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, []corev1.LocalObjectReference{
		{Name: "ghcr-pull-secret"},
		{Name: "quay-pull-secret"},
	}, capp.Spec.ConfigurationSpec.Template.Spec.ImagePullSecrets)
}

func TestToK8s_ImagePullSecrets_InvalidName(t *testing.T) {
	req := minimalRequest()
	req.ImagePullSecrets = []string{"Not_Valid"}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Not_Valid")
}

func TestToK8s_ImagePullSecrets_Duplicate(t *testing.T) {
	req := minimalRequest()
	req.ImagePullSecrets = []string{"pull", "pull"}
	_, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate")
}

func TestToK8s_UpdateClearsImagePullSecretsWhenNotProvided(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "old"}}
	capp, err := ToK8s(minimalRequest(), existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Empty(t, capp.Spec.ConfigurationSpec.Template.Spec.ImagePullSecrets)
}

func TestToK8s_ReloadOnBoundResourceChange(t *testing.T) {
	existing := minimalCapp()
	req := minimalRequest()
	req.ReloadOnBoundResourceChange = true
	capp, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, "true", capp.Annotations[consts.BoundResourceRolloutAnnotation])
}

func TestToK8s_ReloadOnBoundResourceChange_ClearsWhenFalse(t *testing.T) {
	existing := minimalCapp()
	existing.Annotations = map[string]string{consts.BoundResourceRolloutAnnotation: "true"}
	req := minimalRequest()
	req.ReloadOnBoundResourceChange = false
	capp, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.NotContains(t, capp.Annotations, consts.BoundResourceRolloutAnnotation)
}

func TestFromK8s_ImagePullSecrets(t *testing.T) {
	capp := minimalCapp()
	capp.Spec.ConfigurationSpec.Template.Spec.ImagePullSecrets = []corev1.LocalObjectReference{{Name: "ghcr-pull-secret"}}
	resp := FromK8s(capp, config.CappSizes{})
	assert.Equal(t, []string{"ghcr-pull-secret"}, resp.ImagePullSecrets)
}

func TestToK8s_ContainerPort(t *testing.T) {
	req := minimalRequest()
	req.ContainerPort = ptr.To[int32](3000)
	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, []corev1.ContainerPort{{ContainerPort: 3000}},
		capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports)
}

func TestToK8s_ContainerPort_OmittedOnCreateLeavesKnativeDefault(t *testing.T) {
	capp, err := ToK8s(minimalRequest(), nil, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Empty(t, capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports)
}

func TestToK8s_ContainerPort_UpdateKeepsPortWhenNotProvided(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 3000}}
	capp, err := ToK8s(minimalRequest(), existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, []corev1.ContainerPort{{ContainerPort: 3000}},
		capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports)
}

func TestToK8s_ContainerPort_UpdateKeepsPortName(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{
		{Name: "h2c", ContainerPort: 9000, Protocol: corev1.ProtocolTCP},
	}
	req := minimalRequest()
	req.ContainerPort = ptr.To[int32](50051)
	capp, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Equal(t, []corev1.ContainerPort{{Name: "h2c", ContainerPort: 50051, Protocol: corev1.ProtocolTCP}},
		capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports)
}

func TestToK8s_ContainerPort_Invalid(t *testing.T) {
	for _, port := range []int32{0, -1, 65536, 8012, 9090} {
		t.Run(fmt.Sprint(port), func(t *testing.T) {
			req := minimalRequest()
			req.ContainerPort = ptr.To(port)
			_, err := ToK8s(req, nil, "ns1", minimalSizes())
			require.Error(t, err)
			assert.Contains(t, err.Error(), "containerPort")
		})
	}
}

func TestToK8s_ContainerProtocol(t *testing.T) {
	h2c := []corev1.ContainerPort{{Name: "h2c", ContainerPort: 50051, Protocol: corev1.ProtocolTCP}}
	plain := []corev1.ContainerPort{{ContainerPort: 3000, Protocol: corev1.ProtocolTCP}}
	http1 := []corev1.ContainerPort{{Name: "http1", ContainerPort: 3000}}

	for _, tc := range []struct {
		name     string
		existing []corev1.ContainerPort
		protocol ContainerProtocol
		port     *int32
		want     []corev1.ContainerPort
	}{
		{"h2c with a port", nil, ContainerProtocolH2C, ptr.To[int32](50051), []corev1.ContainerPort{{Name: "h2c", ContainerPort: 50051}}},
		{"h2c without a port uses the default", nil, ContainerProtocolH2C, nil, []corev1.ContainerPort{{Name: "h2c", ContainerPort: 8080}}},
		{"h2c keeps the current port", plain, ContainerProtocolH2C, nil, []corev1.ContainerPort{{Name: "h2c", ContainerPort: 3000, Protocol: corev1.ProtocolTCP}}},
		{"omitted keeps h2c", h2c, "", nil, h2c},
		{"http1 clears h2c", h2c, ContainerProtocolHTTP1, nil, []corev1.ContainerPort{{ContainerPort: 50051, Protocol: corev1.ProtocolTCP}}},
		{"http1 without a port writes none", nil, ContainerProtocolHTTP1, nil, nil},
		{"http1 leaves an unnamed port alone", plain, ContainerProtocolHTTP1, nil, plain},
		{"http1 leaves a port named http1 alone", http1, ContainerProtocolHTTP1, nil, http1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			existing := minimalCapp()
			existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports = tc.existing
			req := minimalRequest()
			req.ContainerPort = tc.port
			req.ContainerProtocol = tc.protocol
			capp, err := ToK8s(req, existing, "ns1", minimalSizes())
			require.NoError(t, err)
			assert.Equal(t, tc.want, capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports)
		})
	}
}

func TestToK8s_ContainerProtocol_DoesNotChangeExisting(t *testing.T) {
	existing := minimalCapp()
	existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 3000}}
	req := minimalRequest()
	req.ContainerProtocol = ContainerProtocolH2C
	_, err := ToK8s(req, existing, "ns1", minimalSizes())
	require.NoError(t, err)
	assert.Empty(t, existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports[0].Name)
}

func TestToK8s_ContainerProtocol_Invalid(t *testing.T) {
	for _, protocol := range []ContainerProtocol{"grpc", "H2C"} {
		req := minimalRequest()
		req.ContainerProtocol = protocol
		_, err := ToK8s(req, nil, "ns1", minimalSizes())
		require.Error(t, err)
		assert.Contains(t, err.Error(), "containerProtocol")
	}
}

func TestFromK8s_ContainerProtocol(t *testing.T) {
	for name, want := range map[string]ContainerProtocol{
		"":      ContainerProtocolHTTP1,
		"http1": ContainerProtocolHTTP1,
		"h2c":   ContainerProtocolH2C,
	} {
		capp := minimalCapp()
		capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{{Name: name, ContainerPort: 3000}}
		assert.Equal(t, want, FromK8s(capp, config.CappSizes{}).ContainerProtocol, "port name %q", name)
	}
	assert.Equal(t, ContainerProtocolHTTP1, FromK8s(minimalCapp(), config.CappSizes{}).ContainerProtocol, "no port")
}

func TestFromK8s_ContainerPort(t *testing.T) {
	capp := minimalCapp()
	assert.Nil(t, FromK8s(capp, config.CappSizes{}).ContainerPort, "no port means Knative's default")

	capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].Ports = []corev1.ContainerPort{{ContainerPort: 3000}}
	assert.Equal(t, ptr.To[int32](3000), FromK8s(capp, config.CappSizes{}).ContainerPort)
}

func TestFromK8s_StatusOnlyCappConditions(t *testing.T) {
	capp := minimalCapp()
	capp.Status.Conditions = []metav1.Condition{
		{Type: "Ready", Status: metav1.ConditionFalse, Reason: "ServingNotReady", Message: "ContainerMissing: image not found"},
		{Type: "ServingReady", Status: metav1.ConditionFalse, Reason: "ContainerMissing", Message: "image not found"},
	}
	// Deprecated sub-statuses are populated to assert FromK8s ignores them.
	capp.Status.KnativeObjectStatus.Conditions = duckv1.Conditions{{Type: kapis.ConditionReady, Status: corev1.ConditionFalse}} //nolint:staticcheck // SA1019: intentionally set to verify it is ignored
	capp.Status.LoggingStatus.Conditions = []metav1.Condition{{Type: "SyslogNGFlowReady", Status: metav1.ConditionTrue}}        //nolint:staticcheck // SA1019: intentionally set to verify it is ignored

	resp := FromK8s(capp, config.CappSizes{})
	require.Len(t, resp.Status.Conditions, 2)
	assert.Equal(t, ConditionResponse{
		Type:               "Ready",
		Status:             "False",
		LastTransitionTime: "0001-01-01T00:00:00Z",
		Reason:             "ServingNotReady",
		Message:            "ContainerMissing: image not found",
	}, resp.Status.Conditions[0])
	assert.Equal(t, "ServingReady", resp.Status.Conditions[1].Type)
}

func TestFromK8s_ImageUpdateStatus(t *testing.T) {
	capp := minimalCapp()
	observed := metav1.NewTime(time.Date(2026, time.December, 3, 10, 0, 0, 0, time.UTC))
	capp.Status.ImageUpdate = &cappv1alpha1.ImageUpdateStatus{
		ObservedSource:                "ghcr.io/example/my-app",
		SelectedTag:                   "v1.2.3",
		ResolvedDigest:                "sha256:0123456789abcdef",
		LastObservedTime:              &observed,
		ObservedSecretResourceVersion: "12345",
		Conditions: []metav1.Condition{{
			Type: "ImageUpdateResolved", Status: metav1.ConditionTrue, Reason: "Resolved",
		}},
	}

	resp := FromK8s(capp, minimalSizes())
	require.NotNil(t, resp.Status.ImageUpdate)
	assert.Equal(t, "v1.2.3", resp.Status.ImageUpdate.SelectedTag)
	assert.Equal(t, "sha256:0123456789abcdef", resp.Status.ImageUpdate.ResolvedDigest)
	assert.Equal(t, "2026-12-03T10:00:00Z", resp.Status.ImageUpdate.LastObservedTime)
	assert.Equal(t, "12345", resp.Status.ImageUpdate.ObservedSecretResourceVersion)
	require.Len(t, resp.Status.ImageUpdate.Conditions, 1)
	assert.Equal(t, "ImageUpdateResolved", resp.Status.ImageUpdate.Conditions[0].Type)
}

// pct returns a pointer to a stage percent, where 0 is a meaningful value.
func pct(v int64) *int64 { return &v }

func TestToK8s_RolloutStrategy(t *testing.T) {
	req := CappRequest{Name: "app", Image: "nginx", RouteSpec: &RouteSpec{
		RolloutStrategy: &RolloutStrategy{
			Stages: []RolloutStage{
				{Percent: pct(10), Duration: "5m"},
				{Percent: pct(50), Duration: "10m"},
				{Percent: pct(100)},
			},
			AutoRollback:     true,
			ProgressDeadline: "10m",
		},
	}}

	capp, err := ToK8s(req, nil, "ns1", minimalSizes())
	require.NoError(t, err)

	got := capp.Spec.RouteSpec.RolloutStrategy
	require.NotNil(t, got)
	require.Len(t, got.Stages, 3)
	assert.Equal(t, int64(10), got.Stages[0].Percent)
	assert.Equal(t, 5*time.Minute, got.Stages[0].Duration.Duration)
	assert.Equal(t, 10*time.Minute, got.Stages[1].Duration.Duration)
	assert.Equal(t, int64(100), got.Stages[2].Percent)
	assert.Nil(t, got.Stages[2].Duration)
	assert.True(t, got.AutoRollback)
	assert.Equal(t, 10*time.Minute, got.ProgressDeadline.Duration)
}

func TestToK8s_RolloutStrategy_InvalidDuration(t *testing.T) {
	tests := []struct {
		name     string
		strategy RolloutStrategy
		wantErr  string
	}{
		{
			name:     "stage duration",
			strategy: RolloutStrategy{Stages: []RolloutStage{{Percent: pct(10), Duration: "soon"}, {Percent: pct(100)}}},
			wantErr:  "stage 0",
		},
		{
			name:     "progress deadline",
			strategy: RolloutStrategy{Stages: []RolloutStage{{Percent: pct(100)}}, ProgressDeadline: "soon"},
			wantErr:  "progressDeadline",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := CappRequest{Name: "app", Image: "nginx", RouteSpec: &RouteSpec{RolloutStrategy: &tt.strategy}}
			_, err := ToK8s(req, nil, "ns1", minimalSizes())
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.wantErr)
		})
	}
}

func TestToK8s_PreservesStrategyWhenOmitted(t *testing.T) {
	existingStrategy := &cappv1alpha1.RolloutStrategy{
		Stages: []cappv1alpha1.RolloutStage{{Percent: 50}},
	}
	existing := &cappv1alpha1.Capp{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "ns1"},
		Spec:       cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{RolloutStrategy: existingStrategy}},
	}

	t.Run("no routeSpec", func(t *testing.T) {
		capp, err := ToK8s(CappRequest{Name: "app", Image: "nginx"}, existing, "ns1", minimalSizes())
		require.NoError(t, err)
		assert.Equal(t, existingStrategy, capp.Spec.RouteSpec.RolloutStrategy)
	})

	t.Run("routeSpec without strategy", func(t *testing.T) {
		req := CappRequest{Name: "app", Image: "nginx", RouteSpec: &RouteSpec{Hostname: "a.example.com"}}
		capp, err := ToK8s(req, existing, "ns1", minimalSizes())
		require.NoError(t, err)
		assert.Equal(t, "a.example.com", capp.Spec.RouteSpec.Hostname)
		assert.Equal(t, existingStrategy, capp.Spec.RouteSpec.RolloutStrategy)
	})

	t.Run("new strategy replaces", func(t *testing.T) {
		req := CappRequest{Name: "app", Image: "nginx", RouteSpec: &RouteSpec{
			RolloutStrategy: &RolloutStrategy{Stages: []RolloutStage{{Percent: pct(0)}}},
		}}
		capp, err := ToK8s(req, existing, "ns1", minimalSizes())
		require.NoError(t, err)
		require.Len(t, capp.Spec.RouteSpec.RolloutStrategy.Stages, 1)
		assert.Equal(t, int64(0), capp.Spec.RouteSpec.RolloutStrategy.Stages[0].Percent)
	})
}

func TestFromK8s_StrategyOnlyRouteSpec(t *testing.T) {
	capp := &cappv1alpha1.Capp{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "ns1"},
		Spec: cappv1alpha1.CappSpec{RouteSpec: cappv1alpha1.RouteSpec{
			RolloutStrategy: &cappv1alpha1.RolloutStrategy{
				Stages: []cappv1alpha1.RolloutStage{{Percent: 0}},
			},
		}},
	}

	resp := FromK8s(capp, minimalSizes())

	require.NotNil(t, resp.RouteSpec)
	require.NotNil(t, resp.RouteSpec.RolloutStrategy)
	require.Len(t, resp.RouteSpec.RolloutStrategy.Stages, 1)
	assert.Equal(t, pct(0), resp.RouteSpec.RolloutStrategy.Stages[0].Percent)
}

func TestFromK8s_RolloutStatus(t *testing.T) {
	stageStart := metav1.NewTime(time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC))
	since := metav1.NewTime(time.Date(2026, 11, 4, 11, 0, 0, 0, time.UTC))
	capp := &cappv1alpha1.Capp{
		ObjectMeta: metav1.ObjectMeta{Name: "app", Namespace: "ns1"},
		Status: cappv1alpha1.CappStatus{Rollout: &cappv1alpha1.RolloutStatus{
			StableRevision:     "app-00001",
			CandidateRevision:  "app-00002",
			PinnedRevision:     "app-00000",
			Phase:              cappv1alpha1.RolloutPhaseHolding,
			StageIndex:         1,
			HeldPercent:        pct(10),
			StageStartTime:     &stageStart,
			CandidateSince:     &since,
			CandidateReadyOnce: true,
			Traffic:            []cappv1alpha1.RevisionTraffic{{RevisionName: "app-00002", Percent: 10, Tag: "candidate"}},
			Message:            "held",
		}},
	}

	got := FromK8s(capp, minimalSizes()).Status.Rollout

	require.NotNil(t, got)
	assert.Equal(t, RolloutStatusResponse{
		StableRevision:     "app-00001",
		CandidateRevision:  "app-00002",
		PinnedRevision:     "app-00000",
		Phase:              "Holding",
		StageIndex:         1,
		HeldPercent:        pct(10),
		StageStartTime:     "2026-11-04T12:00:00Z",
		CandidateSince:     "2026-11-04T11:00:00Z",
		CandidateReadyOnce: true,
		Traffic:            []RevisionTrafficResponse{{RevisionName: "app-00002", Percent: 10, Tag: "candidate"}},
		Message:            "held",
	}, *got)

	capp.Status.Rollout = nil
	assert.Nil(t, FromK8s(capp, minimalSizes()).Status.Rollout)
}

func TestToK8s_UpdateEnvFrom(t *testing.T) {
	optional := true
	current := []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{
		LocalObjectReference: corev1.LocalObjectReference{Name: "app-env"}, Optional: &optional,
	}}}
	tests := []struct {
		name string
		body string
		want []corev1.EnvFromSource
	}{
		{"omitted keeps the current sources", `{"name":"a"}`, current},
		{"empty list clears them", `{"name":"a","envFrom":[]}`, nil},
		{"a source sent back stays optional", `{"name":"a","envFrom":[{"configMapRef":{"name":"app-env"}}]}`, current},
		{"a list replaces them", `{"name":"a","envFrom":[{"configMapRef":{"name":"other"}}]}`, []corev1.EnvFromSource{
			{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "other"}}},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			existing := minimalCapp()
			existing.Spec.ConfigurationSpec.Template.Spec.Containers[0].EnvFrom = current
			var sent CappRequest
			require.NoError(t, json.Unmarshal([]byte(tt.body), &sent))
			req := minimalRequest()
			req.EnvFrom = sent.EnvFrom

			// A Go client must send what it holds, the empty list included.
			body, err := json.Marshal(req)
			require.NoError(t, err)
			var received CappRequest
			require.NoError(t, json.Unmarshal(body, &received))

			capp, err := ToK8s(received, existing, "ns1", minimalSizes())
			require.NoError(t, err)
			assert.Equal(t, tt.want, capp.Spec.ConfigurationSpec.Template.Spec.Containers[0].EnvFrom)
		})
	}
}

func TestFromK8s_DefaultURL(t *testing.T) {
	t.Run("empty until Knative reports a URL", func(t *testing.T) {
		assert.Empty(t, FromK8s(minimalCapp(), config.CappSizes{}).Status.DefaultURL)
	})

	t.Run("returned without a hostname", func(t *testing.T) {
		capp := minimalCapp()
		capp.Status.KnativeObjectStatus.URL = kapis.HTTP("web.team-a.apps.example.com") //nolint:staticcheck // SA1019: the field the default URL is read from

		resp := FromK8s(capp, config.CappSizes{})
		assert.Equal(t, "http://web.team-a.apps.example.com", resp.Status.DefaultURL)
	})

	t.Run("returned alongside a custom hostname", func(t *testing.T) {
		capp := minimalCapp()
		capp.Spec.RouteSpec.Hostname = "web.example.com"
		capp.Status.KnativeObjectStatus.URL = kapis.HTTPS("web.team-a.apps.example.com") //nolint:staticcheck // SA1019: the field the default URL is read from

		resp := FromK8s(capp, config.CappSizes{})
		require.NotNil(t, resp.RouteSpec)
		assert.Equal(t, "web.example.com", resp.RouteSpec.Hostname)
		assert.Equal(t, "https://web.team-a.apps.example.com", resp.Status.DefaultURL)
	})
}
