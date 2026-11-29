package config

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/util/cert"
)

// writeTempConfig writes content to a temp file and returns its path.
func writeTempConfig(t *testing.T, content string) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "capp-backend-config-*.yaml")
	require.NoError(t, err)
	_, err = f.WriteString(content)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	return f.Name()
}

func loadTempConfig(t *testing.T, yaml string) *Config {
	t.Helper()
	path := writeTempConfig(t, yaml)
	cfg, err := Load(path)
	require.NoError(t, err)
	return cfg
}

func validInlineCredential() CredentialConfig {
	return CredentialConfig{
		Inline: &InlineCredential{APIServer: "https://api.example.com"},
	}
}

func validClusterConfig(name string) ClusterConfig {
	return ClusterConfig{Name: name, Credential: validInlineCredential()}
}

func passthroughConfig(clusters ...ClusterConfig) *Config {
	if len(clusters) == 0 {
		clusters = []ClusterConfig{validClusterConfig("prod")}
	}
	return &Config{
		Auth:     AuthConfig{Mode: "passthrough"},
		Clusters: clusters,
	}
}

func validOpenShiftConfig() OpenShiftConfig {
	return OpenShiftConfig{
		APIServer:    "https://api.ocp.example.com:6443",
		ClientID:     "capp-backend",
		ClientSecret: "secret",
		RedirectURI:  "https://capp.example.com/callback",
	}
}

func validGitOpsConfig() GitOpsConfig {
	return GitOpsConfig{
		Enabled:        true,
		RepoURL:        "https://github.com/org/repo.git",
		AuthMethod:     "token",
		Token:          "tok",
		TimeoutSeconds: 20,
	}
}

func TestLoad_Defaults(t *testing.T) {
	// Load with no file — should apply all built-in defaults.
	cfg, err := Load("")
	require.NoError(t, err)

	assert.Equal(t, 8080, cfg.Server.Port)
	assert.Equal(t, 30, cfg.Server.ReadTimeoutSeconds)
	assert.Equal(t, 30, cfg.Server.WriteTimeoutSeconds)
	assert.Equal(t, 60, cfg.Server.IdleTimeoutSeconds)
	assert.Equal(t, "passthrough", cfg.Auth.Mode)
	assert.True(t, cfg.Auth.RateLimit.Enabled)
	assert.InDelta(t, 20.0, cfg.Auth.RateLimit.RequestsPerSecond, 0.0001)
	assert.Equal(t, 40, cfg.Auth.RateLimit.Burst)
	assert.Equal(t, 10_000, cfg.Auth.RateLimit.MaxIPTracked)
	assert.Equal(t, "info", cfg.Logging.Level)
	assert.Equal(t, "json", cfg.Logging.Format)
	assert.True(t, cfg.Metrics.Enabled)
	assert.Equal(t, "/metrics", cfg.Metrics.Path)
	assert.Equal(t, "capp-backend", cfg.Tracing.ServiceName)
	assert.InDelta(t, 0.1, cfg.Tracing.SampleRate, 0.0001)
	assert.True(t, cfg.Resources.Namespaces.Enabled)
	assert.True(t, cfg.Resources.Capps.Enabled)
	assert.True(t, cfg.Resources.Capprevisions.Enabled)
}

func TestLoad_FromFile(t *testing.T) {
	cfg := loadTempConfig(t, `
server:
  port: 9090
  corsAllowedOrigins:
    - "https://example.com"
auth:
  mode: passthrough
clusters:
  - name: dev
    displayName: "Dev Cluster"
    credential:
      inline:
        apiServer: "https://dev.example.com:6443"
        token: "dev-token"
`)
	assert.Equal(t, 9090, cfg.Server.Port)
	assert.Equal(t, []string{"https://example.com"}, cfg.Server.CORSAllowedOrigins)
	assert.Equal(t, "passthrough", cfg.Auth.Mode)
	require.Len(t, cfg.Clusters, 1)
	assert.Equal(t, "dev", cfg.Clusters[0].Name)
	assert.Equal(t, "Dev Cluster", cfg.Clusters[0].DisplayName)
	assert.Equal(t, "https://dev.example.com:6443", cfg.Clusters[0].Credential.Inline.APIServer)
}

func TestLoad_ClusterTokenEnvOverride(t *testing.T) {
	t.Setenv("CAPP_CLUSTERS_1_CREDENTIAL_INLINE_TOKEN", "injected-token")

	cfg := loadTempConfig(t, `
clusters:
  - name: local
    credential:
      inline:
        apiServer: "https://kubernetes.default.svc"
        token: "local-token"
  - name: remote
    credential:
      inline:
        apiServer: "https://remote.example.com:6443"
        token: ""
`)
	require.Len(t, cfg.Clusters, 2)
	assert.Equal(t, "local-token", cfg.Clusters[0].Credential.Inline.Token)
	assert.Equal(t, "injected-token", cfg.Clusters[1].Credential.Inline.Token)
}

func TestLoad_DisplayNameFallback(t *testing.T) {
	cfg := loadTempConfig(t, `
clusters:
  - name: production
    credential:
      inline:
        apiServer: "https://prod.example.com:6443"
        token: "tok"
`)
	assert.Equal(t, "production", cfg.Clusters[0].DisplayName)
}

func TestLoad_InvalidFile(t *testing.T) {
	_, err := Load("/nonexistent/path/config.yaml")
	assert.Error(t, err)
}

// ── Validate tests ───────────────────────────────────────────────────────────

func TestValidateMetrics(t *testing.T) {
	for _, tc := range []struct {
		name      string
		enabled   bool
		path      string
		wantError string
	}{
		{name: "disabled with empty path"},
		{name: "disabled with unused invalid path", path: "/api/v1/clusters/prod"},
		{name: "enabled with empty path", enabled: true, wantError: "required"},
		{name: "API route overlap", enabled: true, path: "/api/v1/clusters/prod", wantError: "reserved /api"},
		{name: "noncanonical path", enabled: true, path: "/monitor/../metrics", wantError: "canonical"},
		{name: "custom path", enabled: true, path: "/monitor/metrics"},
		{name: "similar prefix outside API", enabled: true, path: "/api-metrics"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := passthroughConfig()
			cfg.Metrics = MetricsConfig{Enabled: tc.enabled, Path: tc.path}
			err := Validate(cfg)
			if tc.wantError != "" {
				require.ErrorContains(t, err, "config: metrics.path:")
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestValidate_Happy(t *testing.T) {
	assert.NoError(t, Validate(passthroughConfig()))
}

func TestLoad_MaxLogStreams(t *testing.T) {
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, 100, cfg.Resources.Capps.MaxLogStreams)

	t.Setenv("CAPP_RESOURCES_CAPPS_MAXLOGSTREAMS", "7")
	cfg, err = Load("")
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.Resources.Capps.MaxLogStreams)
	assert.True(t, cfg.Resources.Capps.Enabled, "the toggle still loads next to it")
}

func TestValidate_MaxLogStreams(t *testing.T) {
	cfg := passthroughConfig()
	cfg.Resources.Capps = CappsConfig{ResourceToggle: ResourceToggle{Enabled: true}, MaxLogStreams: 0}
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "resources.capps.maxLogStreams must be 1 or greater, got 0")

	cfg.Resources.Capps.Enabled = false
	assert.NoError(t, Validate(cfg), "unused when capps is off")
}

func TestValidate_NoClusters(t *testing.T) {
	cfg := &Config{Auth: AuthConfig{Mode: "passthrough"}}
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one cluster")
}

func TestValidate_EmptyClusterName(t *testing.T) {
	cfg := passthroughConfig(ClusterConfig{Name: "", Credential: CredentialConfig{KubeconfigPath: "/etc/kubeconfig"}})
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'name' is required")
}

func TestValidate_DuplicateClusterName(t *testing.T) {
	c := validClusterConfig("dup")
	cfg := passthroughConfig(c, c)
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate cluster name")
}

func TestValidate_NoCredential(t *testing.T) {
	cfg := passthroughConfig(ClusterConfig{Name: "prod", Credential: CredentialConfig{}})
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "either 'kubeconfigPath' or 'inline' must be set")
}

func TestValidate_InlineMissingAPIServer(t *testing.T) {
	cfg := passthroughConfig(ClusterConfig{
		Name:       "prod",
		Credential: CredentialConfig{Inline: &InlineCredential{APIServer: ""}},
	})
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'apiServer' is required")
}

func TestValidate_UnknownAuthMode(t *testing.T) {
	cfg := passthroughConfig(ClusterConfig{Name: "prod", Credential: CredentialConfig{KubeconfigPath: "/etc/kubeconfig"}})
	cfg.Auth.Mode = "magic"
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth.mode")
}

func TestValidate_OpenShift_Valid(t *testing.T) {
	cfg := passthroughConfig(ClusterConfig{
		Name: "home",
		Credential: CredentialConfig{
			Inline: &InlineCredential{
				APIServer: "https://kubernetes.default.svc",
				Token:     "sa-token",
			},
		},
	})
	cfg.Auth = AuthConfig{
		Mode:      "openshift",
		OpenShift: validOpenShiftConfig(),
	}
	assert.NoError(t, Validate(cfg))
}

func TestValidate_OpenShift_MissingRequiredFields(t *testing.T) {
	cfg := passthroughConfig(ClusterConfig{
		Name: "home",
		Credential: CredentialConfig{
			Inline: &InlineCredential{
				APIServer: "https://kubernetes.default.svc",
				Token:     "sa-token",
			},
		},
	})
	cfg.Auth = AuthConfig{Mode: "openshift", OpenShift: OpenShiftConfig{}}
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "auth.openshift.apiServer")
	assert.Contains(t, err.Error(), "auth.openshift.clientId")
	assert.Contains(t, err.Error(), "auth.openshift.clientSecret")
	assert.Contains(t, err.Error(), "auth.openshift.redirectUri")
}

func TestValidate_OpenShift_Defaults(t *testing.T) {
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, []string{"user:info", "user:check-access"}, cfg.Auth.OpenShift.Scopes)
	assert.Equal(t, 60, cfg.Auth.OpenShift.TokenCacheTTLSeconds)
}

func TestValidate_RateLimitMaxIPTrackedZero(t *testing.T) {
	cfg := passthroughConfig()
	cfg.Auth.RateLimit = RateLimitConfig{Enabled: true, RequestsPerSecond: 20, Burst: 40, MaxIPTracked: 0}
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maxIPTracked must be greater than 0")
}

func TestValidate_MultipleErrors(t *testing.T) {
	cfg := passthroughConfig(ClusterConfig{Name: "", Credential: CredentialConfig{KubeconfigPath: "/etc/k"}})
	cfg.Auth.Mode = "bad"
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "'name' is required")
	assert.Contains(t, err.Error(), "auth.mode")
}

// ── GitOpsPath / GitOps config tests ─────────────────────────────────────────

func TestLoad_GitOpsPath(t *testing.T) {
	tests := []struct {
		name           string
		yaml           string
		wantGitOpsPath string
	}{
		{
			name: "fallback to cluster name",
			yaml: `
clusters:
  - name: production
    credential:
      inline:
        apiServer: "https://prod.example.com:6443"
        token: "tok"
`,
			wantGitOpsPath: "production",
		},
		{
			name: "explicit gitOpsPath",
			yaml: `
clusters:
  - name: default
    gitOpsPath: default
    credential:
      inline:
        apiServer: "https://prod.example.com:6443"
        token: "tok"
`,
			wantGitOpsPath: "default",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := loadTempConfig(t, tt.yaml)
			assert.Equal(t, tt.wantGitOpsPath, cfg.Clusters[0].GitOpsPath)
		})
	}
}

func TestLoad_PathPrefixDefault(t *testing.T) {
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, "sites", cfg.GitOps.PathPrefix)
}

func TestLoad_GitOpsTimeoutDefault(t *testing.T) {
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, 20, cfg.GitOps.TimeoutSeconds)
}

func TestValidate_GitOps(t *testing.T) {
	tests := []struct {
		name       string
		gitops     GitOpsConfig
		wantErr    bool
		errContain string
	}{
		{
			name:   "valid config",
			gitops: validGitOpsConfig(),
		},
		{
			name: "missing repoURL",
			gitops: GitOpsConfig{
				Enabled: true, AuthMethod: "token", Token: "tok", TimeoutSeconds: 20,
			},
			wantErr:    true,
			errContain: "gitops.repoURL is required",
		},
		{
			name: "missing token",
			gitops: GitOpsConfig{
				Enabled: true, RepoURL: "https://github.com/org/repo.git",
				AuthMethod: "token", TimeoutSeconds: 20,
			},
			wantErr:    true,
			errContain: "gitops.token is required",
		},
		{
			name: "non-positive timeout",
			gitops: GitOpsConfig{
				Enabled: true, RepoURL: "https://github.com/org/repo.git",
				AuthMethod: "token", Token: "tok",
			},
			wantErr:    true,
			errContain: "gitops.timeoutSeconds must be greater than 0",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validClusterConfig("prod")
			c.GitOpsPath = "default"
			cfg := passthroughConfig(c)
			cfg.GitOps = tt.gitops
			err := Validate(cfg)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContain)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func TestValidate_GitOpsPath(t *testing.T) {
	tests := []struct {
		name       string
		gitops     GitOpsConfig
		gitOpsPath string
		wantErr    bool
		errContain string
	}{
		{
			name:       "slash rejected",
			gitops:     validGitOpsConfig(),
			gitOpsPath: "bad/name",
			wantErr:    true,
			errContain: "must not contain slashes or spaces",
		},
		{
			name:       "space rejected",
			gitops:     validGitOpsConfig(),
			gitOpsPath: "bad name",
			wantErr:    true,
			errContain: "must not contain slashes or spaces",
		},
		{
			name:       "skipped when gitops disabled",
			gitops:     GitOpsConfig{Enabled: false},
			gitOpsPath: "bad/name",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := validClusterConfig("prod")
			c.GitOpsPath = tt.gitOpsPath
			cfg := passthroughConfig(c)
			cfg.GitOps = tt.gitops
			err := Validate(cfg)
			if tt.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContain)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

const observabilityYAML = `
resources:
  observability:
    enabled: true
    queryURL: "%s"
    metrics:
      - name: "cpu-usage"
        query: "sum(rate(container_cpu_usage_seconds_total{$selector}[5m]))"
        type: "gauge"
        description: "CPU usage of containers"
        clusterLabel: "cluster"
        namespaceLabel: "namespace"
        objectLabel: "capp"
      - name: "latency"
        type: "histogram"
        unit: "seconds"
        series:
          - legend: "p50"
            query: "histogram_quantile(0.5, sum by (le) (rate(lat_bucket{$selector}[5m])))"
          - legend: "p95"
            query: "histogram_quantile(0.95, sum by (le) (rate(lat_bucket{$selector}[5m])))"
        namespaceLabel: "namespace"
        objectLabel: "capp"
    labels:
      environment: "production"
      app_version: "1.2.3"
`

func TestLoad_ObservabilityFromFile(t *testing.T) {
	cfg := loadTempConfig(t, fmt.Sprintf(observabilityYAML, "http://observability.monitoring.svc:8428"))
	o := cfg.Resources.Observability
	assert.True(t, o.Enabled)
	assert.Equal(t, "http://observability.monitoring.svc:8428", o.QueryURL)
	require.Len(t, o.Metrics, 2)
	assert.Equal(t, MetricsQuery{
		Name:           "cpu-usage",
		Query:          "sum(rate(container_cpu_usage_seconds_total{$selector}[5m]))",
		Type:           "gauge",
		Description:    "CPU usage of containers",
		ClusterLabel:   "cluster",
		NamespaceLabel: "namespace",
		ObjectLabel:    "capp",
	}, o.Metrics[0])
	assert.Equal(t, "seconds", o.Metrics[1].Unit)
	assert.Equal(t, []MetricSeries{
		{Legend: "p50", Query: "histogram_quantile(0.5, sum by (le) (rate(lat_bucket{$selector}[5m])))"},
		{Legend: "p95", Query: "histogram_quantile(0.95, sum by (le) (rate(lat_bucket{$selector}[5m])))"},
	}, o.Metrics[1].Series)
	assert.Equal(t, map[string]string{
		"environment": "production",
		"app_version": "1.2.3",
	}, o.Labels)
	assert.Empty(t, validateObservability(&o, 1))
}

// Env overrides must win over file values for existing label keys, while
// the file's key casing is kept.
func TestLoad_ObservabilityLabelsEnvOverride(t *testing.T) {
	t.Setenv("CAPP_RESOURCES_OBSERVABILITY_LABELS_ENV", "prod")
	t.Setenv("CAPP_RESOURCES_OBSERVABILITY_LABELS_CLUSTERNAME", "Prod-B")
	cfg := loadTempConfig(t, `
resources:
  observability:
    labels:
      clusterName: "Prod-A"
      env: "dev"
      region: "eu"
`)
	assert.Equal(t, map[string]string{
		"clusterName": "Prod-B",
		"env":         "prod",
		"region":      "eu",
	}, cfg.Resources.Observability.Labels)
}

func TestLoad_ObservabilityLabelsPreserveCase(t *testing.T) {
	cfg := loadTempConfig(t, `
resources:
  observability:
    enabled: true
    queryURL: "http://observability.monitoring.svc:8428"
    metrics:
      - name: "cpu-usage"
        query: "sum(rate(container_cpu_usage_seconds_total{$selector}[5m]))"
        type: "gauge"
        namespaceLabel: "namespace"
        objectLabel: "capp"
    labels:
      clusterName: "Prod-A"
      Env: "x"
`)
	assert.Equal(t, map[string]string{
		"clusterName": "Prod-A",
		"Env":         "x",
	}, cfg.Resources.Observability.Labels)
}

func TestValidateSeriesQuery_SelectorScoping(t *testing.T) {
	tests := []struct {
		name       string
		query      string
		wantErr    bool
		errContain string
	}{
		{
			name:  "scoped selector",
			query: `sum(rate(a{$selector}[5m]))`,
		},
		{
			name:       "no braces at all",
			query:      `sum(rate(a[5m])) # $selector`,
			wantErr:    true,
			errContain: "inside a vector selector's {}",
		},
		{
			name:       "only one of two braced selectors scoped",
			query:      `sum(rate(a{$selector}[5m])) / sum(rate(a{job="x"}[5m]))`,
			wantErr:    true,
			errContain: "does not contain",
		},
		{
			name:       "selector union with an unscoped braced selector",
			query:      `a{$selector} or b{job="x"}`,
			wantErr:    true,
			errContain: "does not contain",
		},
		{
			name:  "placeholder-looking text inside a quoted label value doesn't fool the brace scan",
			query: `a{$selector,label=~"contains } brace"}`,
		},
		{
			name:       "bare selector with no braces alongside a scoped one",
			query:      `requests_total{$selector} or errors_total`,
			wantErr:    true,
			errContain: "selector (errors_total) that does not contain",
		},
		{
			name:       "bare range selector in a binary expression",
			query:      `sum(rate(a{$selector}[5m])) / sum(rate(b[5m]))`,
			wantErr:    true,
			errContain: "selector (b) that does not contain",
		},
		{
			name:       "placeholder only in a comment",
			query:      "sum(a) # {$selector}",
			wantErr:    true,
			errContain: "inside a vector selector's {}",
		},
		{
			name:  "scoped subquery and offset",
			query: `max_over_time(rate(a{$selector}[1m])[10m:1m] offset 5m)`,
		},
		{
			name:  "scoped selector with extra matchers on both sides",
			query: `sum by (code) (rate(a{code=~"5..",$selector,method="GET"}[5m]))`,
		},
		{
			name:       "invalid PromQL",
			query:      `sum(rate(a{$selector}[5m])`,
			wantErr:    true,
			errContain: "is not valid PromQL",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errs := validateSeriesQuery("field", tt.query)
			if tt.wantErr {
				require.NotEmpty(t, errs)
				assert.Contains(t, errs[0].Error(), tt.errContain)
			} else {
				assert.Empty(t, errs)
			}
		})
	}
}

func TestValidateObservability_ClusterLabelWithMultipleClusters(t *testing.T) {
	metric := MetricsQuery{
		Name:           "cpu-usage",
		Query:          "sum(rate(a{$selector}[5m]))",
		Type:           "gauge",
		NamespaceLabel: "namespace",
		ObjectLabel:    "capp",
	}
	o := ObservabilityConfig{
		Enabled:  true,
		QueryURL: "http://observability.monitoring.svc:8428",
		Metrics:  []MetricsQuery{metric},
	}

	assert.Empty(t, validateObservability(&o, 1), "clusterLabel is optional with one cluster")

	errs := validateObservability(&o, 2)
	require.Len(t, errs, 1)
	assert.Contains(t, errs[0].Error(), "resources.observability.metrics[0].clusterLabel is required when more than one cluster is configured")

	o.Metrics[0].ClusterLabel = "cluster"
	assert.Empty(t, validateObservability(&o, 2))
}

func TestMetricsWithoutClusterLabel(t *testing.T) {
	o := ObservabilityConfig{
		Enabled: true,
		Metrics: []MetricsQuery{
			{Name: "cpu-usage"},
			{Name: "latency", ClusterLabel: "cluster"},
			{Name: "memory"},
		},
	}
	assert.Equal(t, []string{"cpu-usage", "memory"}, o.MetricsWithoutClusterLabel())

	o.Enabled = false
	assert.Empty(t, o.MetricsWithoutClusterLabel(), "disabled observability reports nothing")
}

func TestValidateObservability_LabelCollidesWithMetricLabel(t *testing.T) {
	o := ObservabilityConfig{
		Enabled:  true,
		QueryURL: "http://observability.monitoring.svc:8428",
		Labels:   map[string]string{"namespace": "prod"},
		Metrics: []MetricsQuery{
			{
				Name:           "cpu-usage",
				Query:          "sum(rate(a{$selector}[5m]))",
				Type:           "gauge",
				NamespaceLabel: "namespace",
				ObjectLabel:    "capp",
			},
		},
	}
	errs := validateObservability(&o, 1)
	require.NotEmpty(t, errs)
	found := false
	for _, err := range errs {
		if strings.Contains(err.Error(), "also appears in resources.observability.labels") {
			found = true
		}
	}
	assert.True(t, found, "expected a label-collision error, got: %v", errs)
}

func TestLoad_ObservabilityQueryURLFromEnv(t *testing.T) {
	t.Setenv("CAPP_RESOURCES_OBSERVABILITY_QUERYURL", " http://vm.monitoring.svc:8428?apikey=abc ")
	cfg := loadTempConfig(t, fmt.Sprintf(observabilityYAML, "http://from-file:8428"))
	assert.Equal(t, "http://vm.monitoring.svc:8428?apikey=abc", cfg.Resources.Observability.QueryURL)
}

func TestLoad_ObservabilityQueryURLFromEnvWithoutFileValue(t *testing.T) {
	t.Setenv("CAPP_RESOURCES_OBSERVABILITY_QUERYURL", "http://vm.monitoring.svc:8428")
	cfg, err := Load("")
	require.NoError(t, err)
	assert.Equal(t, "http://vm.monitoring.svc:8428", cfg.Resources.Observability.QueryURL)
}

func TestLoad_ObservabilityDefaults(t *testing.T) {
	cfg, err := Load("")
	require.NoError(t, err)
	assert.False(t, cfg.Resources.Observability.Enabled)
	assert.Empty(t, cfg.Resources.Observability.QueryURL)
}

func TestMetricsQuery_AllSeries(t *testing.T) {
	single := MetricsQuery{Name: "cpu", Query: "q{$selector}"}
	assert.Equal(t, []MetricSeries{{Legend: "cpu", Query: "q{$selector}"}}, single.AllSeries())

	multi := MetricsQuery{Name: "lat", Series: []MetricSeries{{Legend: "p50", Query: "a"}, {Legend: "p95", Query: "b"}}}
	assert.Equal(t, multi.Series, multi.AllSeries())
}

func TestValidate_Observability(t *testing.T) {
	const queryURL = "http://observability.monitoring.svc:8428"
	valid := func() MetricsQuery {
		return MetricsQuery{
			Name:           "cpu-usage",
			Query:          "sum(rate(container_cpu_usage_seconds_total{$selector}[5m]))",
			Type:           "gauge",
			NamespaceLabel: "namespace",
			ObjectLabel:    "capp",
		}
	}
	with := func(edit func(*MetricsQuery)) []MetricsQuery {
		m := valid()
		edit(&m)
		return []MetricsQuery{m}
	}

	tests := []struct {
		name          string
		observability ObservabilityConfig
		errContain    string // empty means valid
	}{
		{
			name:          "disabled — not validated",
			observability: ObservabilityConfig{Enabled: false},
		},
		{
			name:          "valid",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: []MetricsQuery{valid()}},
		},
		{
			name:          "valid with cluster label and extra labels",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Labels: map[string]string{"env": "prod"}, Metrics: with(func(m *MetricsQuery) { m.ClusterLabel = "cluster" })},
		},
		{
			name:          "missing queryURL",
			observability: ObservabilityConfig{Enabled: true, Metrics: []MetricsQuery{valid()}},
			errContain:    "resources.observability.queryURL is required",
		},
		{
			name:          "relative queryURL",
			observability: ObservabilityConfig{Enabled: true, QueryURL: "/vm", Metrics: []MetricsQuery{valid()}},
			errContain:    "resources.observability.queryURL must be an absolute http or https URL",
		},
		{
			name:          "no metrics",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL},
			errContain:    "resources.observability.metrics is required",
		},
		{
			name:          "missing name",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.Name = "" })},
			errContain:    "resources.observability.metrics[0].name is required",
		},
		{
			name:          "name not a DNS label",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.Name = "cpu_usage" })},
			errContain:    "resources.observability.metrics[0].name \"cpu_usage\" must be a DNS-1123 label",
		},
		{
			name:          "duplicate name",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: []MetricsQuery{valid(), valid()}},
			errContain:    "resources.observability.metrics[1].name \"cpu-usage\" is a duplicate",
		},
		{
			name:          "missing query",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.Query = "" })},
			errContain:    "resources.observability.metrics[0].query or series is required",
		},
		{
			name: "valid series",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) {
				m.Query = ""
				m.Series = []MetricSeries{{Legend: "p50", Query: "q{$selector}"}, {Legend: "p95", Query: "q{$selector}"}}
			})},
		},
		{
			name: "both query and series",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) {
				m.Series = []MetricSeries{{Legend: "p50", Query: "q{$selector}"}}
			})},
			errContain: "resources.observability.metrics[0] sets both query and series; set one",
		},
		{
			name: "series missing legend",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) {
				m.Query = ""
				m.Series = []MetricSeries{{Query: "q{$selector}"}}
			})},
			errContain: "resources.observability.metrics[0].series[0].legend is required",
		},
		{
			name: "series duplicate legend",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) {
				m.Query = ""
				m.Series = []MetricSeries{{Legend: "p50", Query: "q{$selector}"}, {Legend: "p50", Query: "q{$selector}"}}
			})},
			errContain: "resources.observability.metrics[0].series[1].legend \"p50\" is a duplicate",
		},
		{
			name: "series missing query",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) {
				m.Query = ""
				m.Series = []MetricSeries{{Legend: "p50"}}
			})},
			errContain: "resources.observability.metrics[0].series[0].query is required",
		},
		{
			name: "series query without selector",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) {
				m.Query = ""
				m.Series = []MetricSeries{{Legend: "p50", Query: "sum(up)"}}
			})},
			errContain: "resources.observability.metrics[0].series[0].query must contain $selector",
		},
		{
			name: "too many series",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) {
				m.Query = ""
				for i := 0; i <= MaxMetricSeries; i++ {
					m.Series = append(m.Series, MetricSeries{Legend: fmt.Sprint(i), Query: "q{$selector}"})
				}
			})},
			errContain: "resources.observability.metrics[0].series has 11 entries; at most 10 are allowed",
		},
		{
			name:          "query without selector",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.Query = "sum(up)" })},
			errContain:    "resources.observability.metrics[0].query must contain $selector",
		},
		{
			name:          "missing type",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.Type = "" })},
			errContain:    "resources.observability.metrics[0].type is required",
		},
		{
			name:          "invalid type",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.Type = "invalid" })},
			errContain:    "resources.observability.metrics[0].type must be one of 'gauge', 'counter', or 'histogram'",
		},
		{
			name:          "missing namespace label",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.NamespaceLabel = "" })},
			errContain:    "resources.observability.metrics[0].namespaceLabel is required",
		},
		{
			name:          "missing object label",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.ObjectLabel = "" })},
			errContain:    "resources.observability.metrics[0].objectLabel is required",
		},
		{
			name:          "invalid label name",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Metrics: with(func(m *MetricsQuery) { m.ClusterLabel = "k8s.cluster" })},
			errContain:    "resources.observability.metrics[0].clusterLabel \"k8s.cluster\" is not a valid Prometheus label name",
		},
		{
			name:          "invalid extra label name",
			observability: ObservabilityConfig{Enabled: true, QueryURL: queryURL, Labels: map[string]string{"bad-name": "x"}, Metrics: []MetricsQuery{valid()}},
			errContain:    "resources.observability.labels key \"bad-name\" is not a valid Prometheus label name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := passthroughConfig()
			cfg.Resources.Observability = tt.observability
			err := Validate(cfg)
			if tt.errContain == "" {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.errContain)
		})
	}
}

func TestLoad(t *testing.T) {
	t.Run("LDAP defaults", func(t *testing.T) {
		cfg, err := Load("")
		require.NoError(t, err)
		assert.Equal(t, LDAPConfig{
			UsernameAttribute:  "sAMAccountName",
			GroupFilter:        "(&(objectClass=group)(member={userDN}))",
			GroupNameAttribute: "sAMAccountName",
			TimeoutSeconds:     10,
			TokenTTLSeconds:    900,
			VerificationKeys:   map[string]string{},
		}, cfg.Auth.LDAP)
	})

	t.Run("LDAP environment configuration", func(t *testing.T) {
		want := validLDAPConfig(t)
		want.CACert = "ca-from-environment"
		want.UsernameAttribute = "uid"
		want.GroupNameAttribute = "cn"
		want.TimeoutSeconds = 20
		want.TokenTTLSeconds = 600
		want.VerificationKeys = map[string]string{}
		t.Setenv("CAPP_AUTH_MODE", AuthModeLDAP)
		for key, value := range map[string]string{
			"URL": want.URL, "CACERT": want.CACert,
			"BINDDN": want.BindDN, "BINDPASSWORD": want.BindPassword,
			"USERBASEDN": want.UserBaseDN, "USERFILTER": want.UserFilter,
			"USERNAMEATTRIBUTE": want.UsernameAttribute,
			"GROUPBASEDN":       want.GroupBaseDN, "GROUPFILTER": want.GroupFilter,
			"GROUPNAMEATTRIBUTE": want.GroupNameAttribute,
			"TIMEOUTSECONDS":     "20", "TOKENTTLSECONDS": "600",
			"ISSUER": want.Issuer, "AUDIENCE": want.Audience,
			"SIGNINGKEYID": want.SigningKeyID, "SIGNINGPRIVATEKEY": want.SigningPrivateKey,
		} {
			t.Setenv("CAPP_AUTH_LDAP_"+key, value)
		}
		cfg, err := Load("")
		require.NoError(t, err)
		assert.Equal(t, AuthModeLDAP, cfg.Auth.Mode)
		assert.Equal(t, want, cfg.Auth.LDAP)
	})

	t.Run("LDAP environment overrides file configuration", func(t *testing.T) {
		want := validLDAPConfig(t)
		want.CACert = "ca-from-file"
		want.UsernameAttribute = "uid"
		want.GroupNameAttribute = "cn"
		want.TimeoutSeconds = 25
		want.TokenTTLSeconds = 1200
		// Surrounding password whitespace is significant, including via environment overrides.
		want.BindPassword = " injected password "
		t.Setenv("CAPP_AUTH_LDAP_BINDPASSWORD", want.BindPassword)
		t.Setenv("CAPP_AUTH_LDAP_SIGNINGPRIVATEKEY", want.SigningPrivateKey)
		cfg := loadTempConfig(t, fmt.Sprintf(`
auth:
  mode: ldap
  ldap:
    url: %q
    caCert: %q
    bindDN: %q
    bindPassword: ""
    userBaseDN: %q
    userFilter: %q
    usernameAttribute: %q
    groupBaseDN: %q
    groupFilter: %q
    groupNameAttribute: %q
    timeoutSeconds: 25
    tokenTTLSeconds: 1200
    issuer: %q
    audience: %q
    signingKeyID: %q
    signingPrivateKey: ""
    verificationKeys:
      key-1: %q
`, want.URL, want.CACert, want.BindDN, want.UserBaseDN, want.UserFilter, want.UsernameAttribute,
			want.GroupBaseDN, want.GroupFilter, want.GroupNameAttribute, want.Issuer, want.Audience,
			want.SigningKeyID, want.VerificationKeys[want.SigningKeyID]))
		assert.Equal(t, want, cfg.Auth.LDAP)
	})

	t.Run("LDAP verification keys", func(t *testing.T) {
		_, publicPEM := ldapSigningKeys(t)
		_, otherPublicPEM := ldapSigningKeys(t)
		cases := []struct {
			name      string
			mode      string
			envMode   string
			settings  string
			wantError bool
		}{
			{name: "accepts lowercase IDs", mode: AuthModeLDAP, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  key-2: %q\n", publicPEM)},
			{name: "rejects uppercase ID", mode: AuthModeLDAP, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  KEY-2: %q\n", publicPEM), wantError: true},
			{name: "rejects case-colliding IDs", mode: AuthModeLDAP, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  KEY-2: %q\n  key-2: %q\n", publicPEM, otherPublicPEM), wantError: true},
			{name: "rejects uppercase ID alongside numeric YAML ID", mode: AuthModeLDAP, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  123: %q\n  KEY-2: %q\n", publicPEM, otherPublicPEM), wantError: true},
			{name: "rejects numeric IDs that normalize identically", mode: AuthModeLDAP, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  123: %q\n  123.0: %q\n", publicPEM, otherPublicPEM), wantError: true},
			{name: "rejects uppercase ID with mixed-case parents", mode: AuthModeLDAP, settings: fmt.Sprintf("AUTH:\n  LDAP:\n    VerificationKeys:\n      KEY-2: %q\n", publicPEM), wantError: true},
			{name: "rejects uppercase dotted ID", mode: AuthModeLDAP, settings: fmt.Sprintf("auth.ldap.verificationKeys.KEY-2: %q\n", publicPEM), wantError: true},
			{name: "environment selects LDAP", mode: AuthModePassthrough, envMode: AuthModeLDAP, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  KEY-2: %q\n", publicPEM), wantError: true},
			{name: "environment selects passthrough", mode: AuthModeLDAP, envMode: AuthModePassthrough, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  KEY-2: %q\n", publicPEM)},
			{name: "OpenShift ignores inactive LDAP keys", mode: AuthModeOpenShift, settings: fmt.Sprintf("auth.ldap.verificationKeys:\n  KEY-2: %q\n", publicPEM)},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if tc.envMode != "" {
					t.Setenv("CAPP_AUTH_MODE", tc.envMode)
				}
				path := writeTempConfig(t, fmt.Sprintf("auth.mode: %s\n%s", tc.mode, tc.settings))
				cfg, err := Load(path)
				if tc.wantError {
					require.Error(t, err)
					assert.Contains(t, err.Error(), "auth.ldap.verificationKeys")
					assert.NotContains(t, err.Error(), publicPEM)
					return
				}
				require.NoError(t, err)
				wantMode := tc.mode
				if tc.envMode != "" {
					wantMode = tc.envMode
				}
				require.Equal(t, wantMode, cfg.Auth.Mode)
				if cfg.Auth.Mode == AuthModeLDAP {
					assert.Equal(t, map[string]string{"key-2": publicPEM}, cfg.Auth.LDAP.VerificationKeys)
				}
			})
		}
	})
}

func TestValidateLDAP(t *testing.T) {
	privatePEM, publicPEM := ldapSigningKeys(t)
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	certificate := &x509.Certificate{SerialNumber: big.NewInt(1), IsCA: true, BasicConstraintsValid: true}
	certificateDER, err := x509.CreateCertificate(rand.Reader, certificate, certificate, publicKey, privateKey)
	require.NoError(t, err)
	caCert := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certificateDER}))
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	otherPrivateDER, err := x509.MarshalPKCS8PrivateKey(otherKey)
	require.NoError(t, err)
	otherPrivatePEM := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: otherPrivateDER}))
	otherPublicDER, err := x509.MarshalPKIXPublicKey(&otherKey.PublicKey)
	require.NoError(t, err)
	otherPublicPEM := string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: otherPublicDER}))
	cases := []struct {
		name      string
		change    func(*LDAPConfig)
		wantError string
	}{
		{name: "accepts matching active public key", change: func(*LDAPConfig) {}},
		{name: "accepts derived active public key", change: func(c *LDAPConfig) { c.VerificationKeys = nil }},
		{name: "accepts rotation key", change: func(c *LDAPConfig) { c.VerificationKeys["key-2"] = publicPEM }},
		{name: "accepts default port", change: func(c *LDAPConfig) { c.URL = "ldaps://ad.example.com" }},
		{name: "accepts custom port", change: func(c *LDAPConfig) { c.URL = "ldaps://ad.example.com:1636" }},
		{name: "accepts IPv6 endpoint", change: func(c *LDAPConfig) { c.URL = "ldaps://[::1]:636" }},
		{name: "accepts custom CA", change: func(c *LDAPConfig) { c.CACert = caCert }},
		{name: "rejects empty URL", change: func(c *LDAPConfig) { c.URL = "" }, wantError: "auth.ldap.url"},
		{name: "rejects StartTLS URL", change: func(c *LDAPConfig) { c.URL = "ldap://ad.example.com:389" }, wantError: "auth.ldap.url must be an ldaps://"},
		{name: "rejects HTTPS endpoint", change: func(c *LDAPConfig) { c.URL = "https://ad.example.com" }, wantError: "auth.ldap.url"},
		{name: "rejects missing host", change: func(c *LDAPConfig) { c.URL = "ldaps:///" }, wantError: "auth.ldap.url"},
		{name: "rejects URL credentials", change: func(c *LDAPConfig) { c.URL = "ldaps://user:secret@ad.example.com" }, wantError: "auth.ldap.url"},
		{name: "rejects URL path", change: func(c *LDAPConfig) { c.URL += "/dc=example" }, wantError: "auth.ldap.url"},
		{name: "rejects URL query", change: func(c *LDAPConfig) { c.URL += "?query" }, wantError: "auth.ldap.url"},
		{name: "rejects empty query", change: func(c *LDAPConfig) { c.URL += "?" }, wantError: "auth.ldap.url"},
		{name: "rejects URL fragment", change: func(c *LDAPConfig) { c.URL += "#fragment" }, wantError: "auth.ldap.url"},
		{name: "rejects empty fragment", change: func(c *LDAPConfig) { c.URL += "#" }, wantError: "auth.ldap.url"},
		{name: "rejects zero port", change: func(c *LDAPConfig) { c.URL = "ldaps://ad.example.com:0" }, wantError: "auth.ldap.url"},
		{name: "rejects oversized port", change: func(c *LDAPConfig) { c.URL = "ldaps://ad.example.com:65536" }, wantError: "auth.ldap.url"},
		{name: "rejects malformed port", change: func(c *LDAPConfig) { c.URL = "ldaps://ad.example.com:abc" }, wantError: "auth.ldap.url"},
		{name: "rejects invalid CA encoding", change: func(c *LDAPConfig) { c.CACert = "not base64" }, wantError: "auth.ldap.caCert"},
		{name: "rejects invalid CA PEM", change: func(c *LDAPConfig) { c.CACert = base64.StdEncoding.EncodeToString([]byte("not PEM")) }, wantError: "auth.ldap.caCert"},
		{name: "rejects missing bind DN", change: func(c *LDAPConfig) { c.BindDN = "" }, wantError: "auth.ldap.bindDN"},
		{name: "rejects malformed bind DN", change: func(c *LDAPConfig) { c.BindDN = "invalid" }, wantError: "auth.ldap.bindDN"},
		{name: "rejects missing search password", change: func(c *LDAPConfig) { c.BindPassword = "" }, wantError: "auth.ldap.bindPassword"},
		{name: "rejects missing user base", change: func(c *LDAPConfig) { c.UserBaseDN = "" }, wantError: "auth.ldap.userBaseDN"},
		{name: "rejects malformed user base", change: func(c *LDAPConfig) { c.UserBaseDN = "invalid" }, wantError: "auth.ldap.userBaseDN"},
		{name: "rejects missing group base", change: func(c *LDAPConfig) { c.GroupBaseDN = "" }, wantError: "auth.ldap.groupBaseDN"},
		{name: "rejects malformed group base", change: func(c *LDAPConfig) { c.GroupBaseDN = "invalid" }, wantError: "auth.ldap.groupBaseDN"},
		{name: "rejects missing username placeholder", change: func(c *LDAPConfig) { c.UserFilter = "(cn=alice)" }, wantError: "auth.ldap.userFilter"},
		{name: "rejects repeated username placeholder", change: func(c *LDAPConfig) { c.UserFilter = "(cn={username}{username})" }, wantError: "auth.ldap.userFilter"},
		{name: "rejects malformed user filter", change: func(c *LDAPConfig) { c.UserFilter = "(cn={username}" }, wantError: "auth.ldap.userFilter"},
		{name: "rejects missing group placeholder", change: func(c *LDAPConfig) { c.GroupFilter = "(cn=team)" }, wantError: "auth.ldap.groupFilter"},
		{name: "rejects repeated group placeholder", change: func(c *LDAPConfig) { c.GroupFilter = "(member={userDN}{userDN})" }, wantError: "auth.ldap.groupFilter"},
		{name: "rejects malformed group filter", change: func(c *LDAPConfig) { c.GroupFilter = "(member={userDN}" }, wantError: "auth.ldap.groupFilter"},
		{name: "rejects empty username attribute", change: func(c *LDAPConfig) { c.UsernameAttribute = "" }, wantError: "auth.ldap.usernameAttribute"},
		{name: "rejects malformed username attribute", change: func(c *LDAPConfig) { c.UsernameAttribute = "cn)(uid=*" }, wantError: "auth.ldap.usernameAttribute"},
		{name: "rejects malformed group attribute", change: func(c *LDAPConfig) { c.GroupNameAttribute = "cn;" }, wantError: "auth.ldap.groupNameAttribute"},
		{name: "accepts numeric attribute OID", change: func(c *LDAPConfig) { c.UsernameAttribute = "0.9.2342.19200300.100.1.1" }},
		{name: "accepts attribute option", change: func(c *LDAPConfig) { c.GroupNameAttribute = "cn;lang-en" }},
		{name: "rejects zero login timeout", change: func(c *LDAPConfig) { c.TimeoutSeconds = 0 }, wantError: "auth.ldap.timeoutSeconds"},
		{name: "rejects negative token TTL", change: func(c *LDAPConfig) { c.TokenTTLSeconds = -1 }, wantError: "auth.ldap.tokenTTLSeconds"},
		{name: "rejects blank issuer", change: func(c *LDAPConfig) { c.Issuer = " " }, wantError: "auth.ldap.issuer"},
		{name: "rejects missing audience", change: func(c *LDAPConfig) { c.Audience = "" }, wantError: "auth.ldap.audience"},
		{name: "rejects missing signing key ID", change: func(c *LDAPConfig) { c.SigningKeyID = "" }, wantError: "auth.ldap.signingKeyID"},
		{name: "rejects uppercase signing key ID", change: func(c *LDAPConfig) { c.SigningKeyID = "KEY-1" }, wantError: "auth.ldap.signingKeyID"},
		{name: "rejects missing private key", change: func(c *LDAPConfig) { c.SigningPrivateKey = "" }, wantError: "auth.ldap.signingPrivateKey"},
		{name: "rejects public key used for signing", change: func(c *LDAPConfig) { c.SigningPrivateKey = publicPEM }, wantError: "auth.ldap.signingPrivateKey"},
		{name: "rejects malformed private key", change: func(c *LDAPConfig) { c.SigningPrivateKey = "invalid" }, wantError: "auth.ldap.signingPrivateKey"},
		{name: "rejects non-Ed25519 signing key", change: func(c *LDAPConfig) { c.SigningPrivateKey = otherPrivatePEM }, wantError: "auth.ldap.signingPrivateKey"},
		{name: "rejects mismatched active key", change: func(c *LDAPConfig) { c.VerificationKeys[c.SigningKeyID] = publicPEM }, wantError: "conflicts with the active signing key ID"},
		{name: "rejects uppercase verification key ID", change: func(c *LDAPConfig) { c.VerificationKeys["KEY-2"] = publicPEM }, wantError: "verificationKeys IDs"},
		{name: "rejects malformed verification key", change: func(c *LDAPConfig) { c.VerificationKeys["key-2"] = "invalid" }, wantError: "verificationKeys must contain"},
		{name: "rejects private verification key", change: func(c *LDAPConfig) { c.VerificationKeys["key-2"] = privatePEM }, wantError: "verificationKeys must contain"},
		{name: "rejects non-Ed25519 verification key", change: func(c *LDAPConfig) { c.VerificationKeys["key-2"] = otherPublicPEM }, wantError: "verificationKeys must contain"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := passthroughConfig()
			cfg.Clusters[0].Credential.Inline.Token = "sa-token"
			cfg.Auth.Mode = AuthModeLDAP
			cfg.Auth.LDAP = validLDAPConfig(t)
			tc.change(&cfg.Auth.LDAP)
			err := Validate(cfg)
			if tc.wantError == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantError)
		})
	}
}

func TestValidateLDAPModeIsolation(t *testing.T) {
	for _, mode := range []string{AuthModePassthrough, AuthModeOpenShift} {
		t.Run(mode, func(t *testing.T) {
			cfg := passthroughConfig()
			cfg.Clusters[0].Credential.Inline.Token = "sa-token"
			cfg.Auth.Mode = mode
			cfg.Auth.OpenShift = validOpenShiftConfig()
			cfg.Auth.LDAP = LDAPConfig{URL: "invalid", SigningPrivateKey: "invalid"}
			require.NoError(t, Validate(cfg))
		})
	}
}

func TestValidateLDAPClusterCredentials(t *testing.T) {
	cfg := passthroughConfig()
	cfg.Auth.Mode = AuthModeLDAP
	cfg.Auth.LDAP = validLDAPConfig(t)
	cfg.Clusters[0].Credential = CredentialConfig{KubeconfigPath: "/etc/kubeconfig"}
	err := Validate(cfg)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "credential.inline.token is required when auth.mode is 'ldap'")
}

func TestValidateLDAPRedactsSecrets(t *testing.T) {
	cfg := passthroughConfig()
	cfg.Clusters[0].Credential.Inline.Token = "sa-token"
	cfg.Auth.Mode = AuthModeLDAP
	cfg.Auth.LDAP = validLDAPConfig(t)
	cfg.Auth.LDAP.URL = "ldaps://search:secret-url-password@ad.example.com"
	cfg.Auth.LDAP.SigningPrivateKey = "secret-invalid-private-key"
	cfg.Auth.LDAP.VerificationKeys["key-2"] = "secret-invalid-verification-key"
	err := Validate(cfg)
	require.Error(t, err)
	for _, secret := range []string{
		"secret-url-password", cfg.Auth.LDAP.SigningPrivateKey, cfg.Auth.LDAP.BindPassword,
		"secret-invalid-verification-key",
	} {
		assert.NotContains(t, err.Error(), secret)
	}
}

func validLDAPConfig(t *testing.T) LDAPConfig {
	t.Helper()
	privatePEM, publicPEM := ldapSigningKeys(t)
	return LDAPConfig{
		URL: "ldaps://ad.example.com:636", BindDN: "CN=search,DC=example,DC=com", BindPassword: "search-password",
		UserBaseDN: "OU=users,DC=example,DC=com", UserFilter: "(sAMAccountName={username})", UsernameAttribute: "sAMAccountName",
		GroupBaseDN: "OU=groups,DC=example,DC=com", GroupFilter: "(&(objectClass=group)(member={userDN}))", GroupNameAttribute: "sAMAccountName",
		TimeoutSeconds: 10, TokenTTLSeconds: 900, Issuer: "capp-backend", Audience: "capp-api",
		SigningKeyID: "key-1", SigningPrivateKey: privatePEM, VerificationKeys: map[string]string{"key-1": publicPEM},
	}
}

func ldapSigningKeys(t *testing.T) (privatePEM, publicPEM string) {
	t.Helper()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	privateDER, err := x509.MarshalPKCS8PrivateKey(privateKey)
	require.NoError(t, err)
	publicDER, err := x509.MarshalPKIXPublicKey(publicKey)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privateDER})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: publicDER}))
}

func TestLoadAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name, mode, prefixes string
		wantNil, wantError   bool
	}{
		{name: "omitted", wantNil: true, wantError: true},
		{name: "null", prefixes: "restrictedBindingNamePrefixes: null", wantNil: true, wantError: true},
		{name: "unrestricted", prefixes: "restrictedBindingNamePrefixes: []"},
		{name: "custom", prefixes: "restrictedBindingNamePrefixes: [custom:]"},
		{name: "empty prefix", prefixes: "restrictedBindingNamePrefixes: ['']", wantError: true},
		{name: "inactive", mode: "kubernetes", wantNil: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mode := tc.mode
			if mode == "" {
				mode = AuthorizationModeBackendPolicy
			}
			path := filepath.Join(t.TempDir(), "config.yaml")
			data := "authorization:\n  mode: " + mode + "\n  " + tc.prefixes + "\nauth:\n  mode: ldap\nclusters:\n- name: one\n  authorization:\n    policyNamespace: policies\n"
			if err := os.WriteFile(path, []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Authorization.RestrictedBindingNamePrefixes == nil; got != tc.wantNil {
				t.Fatalf("nil prefixes = %t, want %t", got, tc.wantNil)
			}
			if errs := validateAuthorization(cfg); (len(errs) != 0) != tc.wantError {
				t.Fatalf("validation = %v, want error %t", errs, tc.wantError)
			}
		})
	}
}

func TestValidateAuthorization(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
	}{
		{"unsupported mode", func(c *Config) { c.Authorization.Mode = "unknown" }},
		{"missing namespace", func(c *Config) { c.Clusters[0].Authorization.PolicyNamespace = "" }},
		{"invalid protected namespace", func(c *Config) { c.Clusters[0].Authorization.ProtectedNamespaces = []string{"bad/name"} }},
		{"blank user", func(c *Config) { c.Clusters[0].Authorization.OperatorUsers = []string{" "} }},
		{"blank group", func(c *Config) { c.Clusters[0].Authorization.OperatorGroups = []string{"\t"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{Authorization: AuthorizationConfig{Mode: AuthorizationModeBackendPolicy, RestrictedBindingNamePrefixes: []string{}}, Auth: AuthConfig{Mode: AuthModeLDAP}, Clusters: []ClusterConfig{{Authorization: ClusterAuthorizationConfig{PolicyNamespace: "policies"}}}}
			tc.change(cfg)
			if errs := validateAuthorization(cfg); len(errs) == 0 {
				t.Fatal("expected invalid authorization settings to fail")
			}
			cfg.Authorization.Mode = AuthorizationModeKubernetes
			if errs := validateAuthorization(cfg); len(errs) != 0 {
				t.Fatalf("inactive settings: %v", errs)
			}
		})
	}
}

func TestLoadAuthorizationModeEnvironment(t *testing.T) {
	t.Setenv("CAPP_AUTHORIZATION_MODE", AuthorizationModeBackendPolicy)
	cfg, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Authorization.Mode != AuthorizationModeBackendPolicy {
		t.Fatalf("mode = %q", cfg.Authorization.Mode)
	}
	if cfg.Authorization.RestrictedBindingNamePrefixes != nil {
		t.Fatal("prefix restrictions must not have a compiled default")
	}
}

func TestValidateBackendPolicyProviders(t *testing.T) {
	upstream := httptest.NewTLSServer(http.NotFoundHandler())
	defer upstream.Close()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: cert.CertificateBlockType, Bytes: upstream.Certificate().Raw}))
	for _, provider := range []string{AuthModeLDAP, AuthModeOpenShift, AuthModePassthrough} {
		for _, mode := range []string{"", AuthorizationModeKubernetes, AuthorizationModeBackendPolicy} {
			t.Run(provider+"/"+mode, func(t *testing.T) {
				cfg := passthroughConfig()
				cfg.Auth = AuthConfig{Mode: provider, OpenShift: validOpenShiftConfig(), LDAP: validLDAPConfig(t)}
				cfg.Authorization = AuthorizationConfig{Mode: mode, RestrictedBindingNamePrefixes: []string{}}
				cfg.Clusters[0].Authorization.PolicyNamespace = "policies"
				cfg.Clusters[0].Credential.Inline = &InlineCredential{APIServer: upstream.URL, CACert: ca, Token: "backend"}
				if err := Validate(cfg); err != nil {
					t.Fatalf("Validate(%s, %s) = %v, want success", provider, mode, err)
				}
				cfg.Clusters[0].Credential.Inline.Token = ""
				err := Validate(cfg)
				wantError := mode == AuthorizationModeBackendPolicy || provider != AuthModePassthrough
				if (err != nil) != wantError || (err != nil && !strings.Contains(err.Error(), "credential.inline.token")) {
					t.Fatalf("Validate(missing token, %s, %s) = %v, want token error %t", provider, mode, err, wantError)
				}
			})
		}
	}
}

func TestValidatePassthroughReviewerTrust(t *testing.T) {
	upstream := httptest.NewTLSServer(http.NotFoundHandler())
	defer upstream.Close()
	ca := base64.StdEncoding.EncodeToString(pem.EncodeToMemory(&pem.Block{Type: cert.CertificateBlockType, Bytes: upstream.Certificate().Raw}))
	for _, tc := range []struct {
		name   string
		change func(*CredentialConfig)
		want   string
	}{
		{"missing inline", func(c *CredentialConfig) { c.Inline = nil }, "credential.inline.token"},
		{"HTTP", func(c *CredentialConfig) { c.Inline.APIServer = "http://reviewer" }, "inline.apiServer"},
		{"relative URL", func(c *CredentialConfig) { c.Inline.APIServer = "reviewer" }, "inline.apiServer"},
		{"missing host", func(c *CredentialConfig) { c.Inline.APIServer = "https:///reviewer" }, "inline.apiServer"},
		{"empty CA", func(c *CredentialConfig) { c.Inline.CACert = "" }, "inline.caCert"},
		{"invalid base64", func(c *CredentialConfig) { c.Inline.CACert = "private-secret" }, "inline.caCert"},
		{"invalid PEM", func(c *CredentialConfig) {
			c.Inline.CACert = base64.StdEncoding.EncodeToString([]byte("private-secret"))
		}, "inline.caCert"},
		{"insecure with CA", func(c *CredentialConfig) { c.Inline.Insecure = true }, "inline.insecure"},
		{"kubeconfig overrides safe inline", func(c *CredentialConfig) { c.KubeconfigPath = "private-secret" }, "credential.kubeconfigPath"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := passthroughConfig()
			cfg.Authorization = AuthorizationConfig{Mode: AuthorizationModeBackendPolicy, RestrictedBindingNamePrefixes: []string{}}
			cfg.Clusters[0].Authorization.PolicyNamespace = "policies"
			cfg.Clusters[0].Credential.Inline = &InlineCredential{APIServer: upstream.URL, CACert: ca, Token: "backend"}
			tc.change(&cfg.Clusters[0].Credential)
			err := Validate(cfg)
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private-secret") {
				t.Fatalf("Validate(%s) = %v, want sanitized %s error", tc.name, err, tc.want)
			}
			if cfg.Clusters[0].Credential.Inline != nil {
				cfg.Authorization.Mode = AuthorizationModeKubernetes
				if err := Validate(cfg); err != nil {
					t.Fatalf("Validate(legacy %s) = %v, want unchanged acceptance", tc.name, err)
				}
			}
		})
	}
}

func TestLoad_NamespaceServiceMonitor(t *testing.T) {
	cfg, err := Load("")
	require.NoError(t, err)
	sm := cfg.Resources.Namespaces.ServiceMonitor
	assert.False(t, sm.Enabled, "off by default")
	assert.Equal(t, "http-usermetric", sm.Port)
	assert.Equal(t, "/metrics", sm.Path)
	assert.Empty(t, sm.Interval)
	assert.True(t, cfg.Resources.Namespaces.Enabled, "the toggle still loads next to it")

	path := filepath.Join(t.TempDir(), "config.yaml")
	data := "resources:\n  namespaces:\n    serviceMonitor:\n      enabled: true\n      labels:\n        Release: prometheus\n        app.kubernetes.io/part-of: monitoring\n"
	require.NoError(t, os.WriteFile(path, []byte(data), 0600))
	cfg, err = Load(path)
	require.NoError(t, err)
	assert.True(t, cfg.Resources.Namespaces.ServiceMonitor.Enabled)
	assert.Equal(t, map[string]string{"Release": "prometheus", "app.kubernetes.io/part-of": "monitoring"},
		cfg.Resources.Namespaces.ServiceMonitor.Labels, "label keys keep their case and dots")
}

func TestValidate_NamespaceServiceMonitor(t *testing.T) {
	valid := NamespaceServiceMonitorConfig{Enabled: true, Port: "http-usermetric", Path: "/metrics", Interval: "30s", Labels: map[string]string{"release": "prometheus"}}
	for _, tc := range []struct {
		name   string
		mutate func(*NamespaceServiceMonitorConfig)
		want   string
	}{
		{"valid", func(*NamespaceServiceMonitorConfig) {}, ""},
		{"empty port", func(c *NamespaceServiceMonitorConfig) { c.Port = "" }, "serviceMonitor.port"},
		{"numeric port", func(c *NamespaceServiceMonitorConfig) { c.Port = "9091" }, "serviceMonitor.port"},
		{"relative path", func(c *NamespaceServiceMonitorConfig) { c.Path = "metrics" }, "serviceMonitor.path"},
		{"bad interval", func(c *NamespaceServiceMonitorConfig) { c.Interval = "soon" }, "serviceMonitor.interval"},
		{"zero interval", func(c *NamespaceServiceMonitorConfig) { c.Interval = "0s" }, "serviceMonitor.interval"},
		{"bad label", func(c *NamespaceServiceMonitorConfig) { c.Labels = map[string]string{"bad key!": "x"} }, "serviceMonitor.labels"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := passthroughConfig()
			cfg.Resources.Namespaces = NamespacesConfig{ResourceToggle: ResourceToggle{Enabled: true}, ServiceMonitor: valid}
			cfg.Resources.Namespaces.ServiceMonitor.Labels = maps.Clone(valid.Labels)
			tc.mutate(&cfg.Resources.Namespaces.ServiceMonitor)
			err := Validate(cfg)
			if tc.want == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.want)

			cfg.Resources.Namespaces.ServiceMonitor.Enabled = false
			assert.NoError(t, Validate(cfg), "unused when the ServiceMonitor is off")
		})
	}
}
