// Package config loads, parses, and exposes the capp-backend configuration.
//
// Configuration is sourced from three places in priority order (highest first):
//  1. Environment variables prefixed with CAPP_ (e.g. CAPP_AUTH_MODE)
//  2. A YAML config file whose path is passed to Load
//  3. Hard-coded default values embedded in this package
//
// All nested keys are flattened with underscores for env var mapping, e.g.
// auth.mode → CAPP_AUTH_MODE.
package config

import (
	"bytes"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/viper"
)

// ServerConfig holds HTTP server networking settings.
type ServerConfig struct {
	// Port is the TCP port the HTTP server listens on. Default: 8080.
	Port int `mapstructure:"port"`

	// ReadTimeoutSeconds is the maximum duration for reading the full request,
	// including the body. Default: 30.
	ReadTimeoutSeconds int `mapstructure:"readTimeoutSeconds"`

	// WriteTimeoutSeconds is the maximum duration before timing out writes of
	// the response. Default: 30.
	WriteTimeoutSeconds int `mapstructure:"writeTimeoutSeconds"`

	// IdleTimeoutSeconds is the maximum amount of time to wait for the next
	// request when keep-alives are enabled. Default: 60.
	IdleTimeoutSeconds int `mapstructure:"idleTimeoutSeconds"`

	// CORSAllowedOrigins is the list of origins the server will accept
	// cross-origin requests from. Use ["*"] to allow all origins (not
	// recommended in production).
	CORSAllowedOrigins []string `mapstructure:"corsAllowedOrigins"`

	// CLIDownloadBaseURL is the public base URL for versioned CLI artifacts.
	CLIDownloadBaseURL string `mapstructure:"cliDownloadBaseURL"`
}

// OpenShiftConfig holds settings for the OpenShift OAuth auth mode.
// This mode authenticates users via the OpenShift OAuth server of the cluster
// where the backend is deployed and impersonates the user on all managed
// clusters using per-cluster service-account tokens.
type OpenShiftConfig struct {
	// APIServer is the external OpenShift API server URL (e.g.,
	// "https://api.ocp.example.com:6443"). Used for OAuth discovery and
	// building the authorize URL that the user's browser navigates to.
	// This is NOT kubernetes.default.svc — it is the external route.
	APIServer string `mapstructure:"apiServer"`

	// CACert is a base64-encoded PEM CA bundle for TLS to the OAuth server.
	// If empty, the system root CAs are used.
	CACert string `mapstructure:"caCert"`

	// ClientID is the OAuth client ID registered in OpenShift for capp-backend.
	ClientID string `mapstructure:"clientId"`

	// ClientSecret is the OAuth client secret. Inject via CAPP_AUTH_OPENSHIFT_CLIENTSECRET.
	ClientSecret string `mapstructure:"clientSecret"`

	// RedirectURI is the frontend callback URL that OpenShift redirects to
	// after successful authentication.
	RedirectURI string `mapstructure:"redirectUri"`

	// AdditionalRedirectURIs are further callback URLs, besides RedirectURI and
	// the CLI's localhost callback, that a caller of the authorize and callback
	// routes may name, such as capp-mcp's /oauth/callback. Each is matched
	// exactly and must also be registered on the OAuth client.
	AdditionalRedirectURIs []string `mapstructure:"additionalRedirectUris"`

	// Scopes is the list of OAuth scopes to request.
	// Default: ["user:info", "user:check-access"].
	Scopes []string `mapstructure:"scopes"`

	// TokenCacheTTLSeconds is how long a validated token's identity is cached
	// in memory to avoid a TokenReview on every request. Default: 60.
	TokenCacheTTLSeconds int `mapstructure:"tokenCacheTTLSeconds"`
}

// LDAPConfig configures directory search-and-bind and backend-issued access tokens.
// Required fields apply only when auth.mode is ldap.
type LDAPConfig struct {
	// URL is the required directory endpoint. Use ldaps:// with verified TLS.
	URL string `mapstructure:"url"`
	// CACert is an optional base64 PEM CA bundle; empty uses system trust roots.
	CACert string `mapstructure:"caCert"`
	// BindDN is the required DN of the directory search account, not the target user.
	BindDN string `mapstructure:"bindDN"`
	// BindPassword is the required search-account password; supply it through
	// a Secret or CAPP_AUTH_LDAP_BINDPASSWORD.
	BindPassword string `mapstructure:"bindPassword"`

	// UserBaseDN is the required root DN for user searches.
	UserBaseDN string `mapstructure:"userBaseDN"`
	// UserFilter is the required user search filter, containing exactly one
	// {username} placeholder for an escaped value.
	UserFilter string `mapstructure:"userFilter"`
	// UsernameAttribute supplies the canonical username. Default: "sAMAccountName".
	UsernameAttribute string `mapstructure:"usernameAttribute"`
	// GroupBaseDN is the required root DN for group searches.
	GroupBaseDN string `mapstructure:"groupBaseDN"`
	// GroupFilter contains exactly one {userDN} placeholder for an escaped DN.
	// Default: "(&(objectClass=group)(member={userDN}))" (direct membership).
	GroupFilter string `mapstructure:"groupFilter"`
	// GroupNameAttribute supplies group names for authorization. Default: "sAMAccountName".
	GroupNameAttribute string `mapstructure:"groupNameAttribute"`

	// TimeoutSeconds bounds the entire directory login; must be positive. Default: 10.
	TimeoutSeconds int `mapstructure:"timeoutSeconds"`
	// TokenTTLSeconds sets access-token lifetime; must be positive. Default: 900.
	TokenTTLSeconds int `mapstructure:"tokenTTLSeconds"`
	// Issuer is the required token-issuer identifier, consistent across backend instances.
	Issuer string `mapstructure:"issuer"`
	// Audience is the required intended-recipient identifier, consistent across backend instances.
	Audience string `mapstructure:"audience"`

	// SigningKeyID is the required active signing-key identifier used in token headers.
	// Use only lowercase ASCII letters, digits, '-' or '_'.
	SigningKeyID string `mapstructure:"signingKeyID"`
	// SigningPrivateKey is the required PEM Ed25519 private key; supply it through
	// a Secret or CAPP_AUTH_LDAP_SIGNINGPRIVATEKEY.
	SigningPrivateKey string `mapstructure:"signingPrivateKey"`
	// VerificationKeys optionally maps retiring/future key IDs to PEM Ed25519 public keys.
	// The active public key is derived from SigningPrivateKey.
	VerificationKeys map[string]string `mapstructure:"verificationKeys"`
}

// RateLimitConfig controls per-IP request rate limiting.
type RateLimitConfig struct {
	// Enabled toggles rate limiting globally. Default: true.
	Enabled bool `mapstructure:"enabled"`

	// RequestsPerSecond is the sustained token-bucket refill rate. Default: 20.
	RequestsPerSecond float64 `mapstructure:"requestsPerSecond"`

	// Burst is the maximum number of requests allowed in a burst above the
	// sustained rate. Default: 40.
	Burst int `mapstructure:"burst"`

	// MaxIPTracked is the upper bound on tracked unique client IPs. When the
	// limit is reached, the least-recently-seen entries are evicted.
	// 10 000 entries × ~200 bytes ≈ 2 MB. Default: 10000.
	MaxIPTracked int `mapstructure:"maxIPTracked"`
}

// Accepted values for AuthConfig.Mode.
const (
	AuthModePassthrough = "passthrough"
	AuthModeOpenShift   = "openshift"
	AuthModeLDAP        = "ldap"
)

// AuthConfig holds all authentication-related settings.
type AuthConfig struct {
	// Mode selects the authentication strategy. One of:
	//   passthrough — the client's Kubernetes bearer token is forwarded directly
	//                 to the cluster; no session is created server-side.
	//   openshift   — OpenShift OAuth + K8s impersonation; fully stateless.
	//   ldap        — directory search-and-bind + locally verified access tokens.
	// Default: "passthrough".
	Mode      string          `mapstructure:"mode"`
	OpenShift OpenShiftConfig `mapstructure:"openshift"`
	LDAP      LDAPConfig      `mapstructure:"ldap"`
	RateLimit RateLimitConfig `mapstructure:"rateLimit"`
}

// LoggingConfig controls structured log output.
type LoggingConfig struct {
	// Level sets the minimum log severity. One of: debug, info, warn, error.
	// Default: "info".
	Level string `mapstructure:"level"`

	// Format selects the log encoder. One of: json, console.
	// Default: "json".
	Format string `mapstructure:"format"`

	// AddCallerInfo adds the file:line caller location to each log entry.
	// Default: false.
	AddCallerInfo bool `mapstructure:"addCallerInfo"`
}

// MetricsConfig controls Prometheus metrics exposition.
type MetricsConfig struct {
	// Enabled toggles the /metrics endpoint. Default: true.
	Enabled bool `mapstructure:"enabled"`

	// Path is the HTTP path at which Prometheus can scrape metrics.
	// Default: "/metrics".
	Path string `mapstructure:"path"`
}

// TracingConfig controls OpenTelemetry tracing.
type TracingConfig struct {
	// Enabled toggles OTLP trace export. Default: false.
	Enabled bool `mapstructure:"enabled"`

	// OTLPEndpoint is the gRPC endpoint of the OTLP collector, e.g. "localhost:4317".
	OTLPEndpoint string `mapstructure:"otlpEndpoint"`

	// ServiceName is the service.name resource attribute sent with every span.
	// Default: "capp-backend".
	ServiceName string `mapstructure:"serviceName"`

	// SampleRate is the fraction of traces to sample, in [0,1]. Default: 0.1.
	SampleRate float64 `mapstructure:"sampleRate"`
}

// InlineCredential holds cluster credentials specified directly in the config
// rather than via a kubeconfig file. Sensitive fields should be injected via
// environment variables (e.g. CAPP_CLUSTERS_0_CREDENTIAL_INLINE_TOKEN).
type InlineCredential struct {
	// APIServer is the Kubernetes API server URL, e.g. "https://api.example.com:6443".
	APIServer string `mapstructure:"apiServer"`

	// CACert is a base64-encoded PEM certificate authority bundle.
	// Required unless Insecure is explicitly set to true.
	CACert string `mapstructure:"caCert"`

	// Insecure disables TLS server verification for this cluster. Must be
	// explicitly set to true when CACert is omitted — the backend will not
	// silently skip verification.
	Insecure bool `mapstructure:"insecure"`

	// Token is the service-account or user bearer token. Required for every
	// backend-policy target; it is injected through the existing environment
	// configuration and changes take effect after restart.
	Token string `mapstructure:"token"`
}

// CredentialConfig specifies how to authenticate to a cluster.
// Exactly one of KubeconfigPath or Inline must be set.
type CredentialConfig struct {
	// KubeconfigPath is the path to a kubeconfig file on disk.
	// If set, Inline is ignored. Backend-policy passthrough requires Inline
	// without KubeconfigPath so reviewer trust and credentials are explicit.
	KubeconfigPath string `mapstructure:"kubeconfigPath"`

	// Inline holds credentials embedded directly in this config file.
	Inline *InlineCredential `mapstructure:"inline"`
}

// Authorization modes select backend API policy or Kubernetes permissions.
const (
	AuthorizationModeKubernetes    = "kubernetes"
	AuthorizationModeBackendPolicy = "backend-policy"
)

// AuthorizationConfig selects the process-wide authorization boundary.
type AuthorizationConfig struct {
	Mode string `mapstructure:"mode"`
	// RestrictedBindingNamePrefixes must be explicit in backend-policy mode; [] permits all prefixes.
	RestrictedBindingNamePrefixes []string `mapstructure:"restrictedBindingNamePrefixes"`
	// Robots configures long-lived, namespace-scoped CI tokens (backend-policy only).
	Robots RobotsConfig `mapstructure:"robots"`
}

// RobotsConfig configures robot tokens: named non-human principals with one role
// in one namespace. Off by default; requires backend-policy authorization.
type RobotsConfig struct {
	Enabled         bool `mapstructure:"enabled"`
	DefaultTTLDays  int  `mapstructure:"defaultTTLDays"`
	MaxTTLDays      int  `mapstructure:"maxTTLDays"`
	MaxPerNamespace int  `mapstructure:"maxPerNamespace"`
}

// ClusterAuthorizationConfig defines policy storage and administration settings.
// Operator identities authorize namespace administration, not resource access.
type ClusterAuthorizationConfig struct {
	PolicyNamespace     string   `mapstructure:"policyNamespace"`
	ProtectedNamespaces []string `mapstructure:"protectedNamespaces"`
	OperatorUsers       []string `mapstructure:"operatorUsers"`
	OperatorGroups      []string `mapstructure:"operatorGroups"`
}

// ClusterConfig defines one managed Kubernetes/OpenShift cluster.
type ClusterConfig struct {
	Authorization ClusterAuthorizationConfig `mapstructure:"authorization"`
	// Name is the unique identifier used in API paths: /api/v1/clusters/{name}/...
	// Must be a valid URL path segment (no slashes or spaces).
	Name string `mapstructure:"name"`

	// DisplayName is a human-readable label returned to the frontend.
	// Defaults to Name if unset.
	DisplayName string `mapstructure:"displayName"`

	// Credential specifies how the backend authenticates to this cluster.
	Credential CredentialConfig `mapstructure:"credential"`

	// AllowedNamespaces restricts which namespaces are accessible via this
	// cluster entry. An empty list permits all namespaces.
	AllowedNamespaces []string `mapstructure:"allowedNamespaces"`

	// CfuncRouterURL is the base URL of this cluster's Fission router. The
	// cfunc function test route calls it, and a function response shows the
	// full URL of each http trigger with it. Empty turns both off.
	CfuncRouterURL string `mapstructure:"cfuncRouterURL"`

	// CfuncQueueKinds lists the broker types whose KEDA connector is
	// installed on this cluster, for example ["kafka"]. Functions can have
	// queue triggers of these types only. Default: none.
	CfuncQueueKinds []string `mapstructure:"cfuncQueueKinds"`
}

// ResourceToggle is a simple feature flag for a resource handler.
type ResourceToggle struct {
	// Enabled controls whether this resource's routes are registered.
	// Default: true.
	Enabled bool `mapstructure:"enabled"`
}

// CappsConfig is the capps handler's toggle plus the settings of its log
// stream.
type CappsConfig struct {
	ResourceToggle `mapstructure:",squash"`
	// MaxLogStreams caps the Capp log streams one backend instance serves
	// at a time; a stream opens up to 20 pod log requests to the cluster.
	// A stream over the cap is refused with 503. Default: 100.
	MaxLogStreams int `mapstructure:"maxLogStreams"`
}

// ResourcesConfig is a collection of per-resource feature flags.
// Disabling a resource removes its routes entirely at startup — no 404s,
// no handler overhead.
type ResourcesConfig struct {
	Namespaces    ResourceToggle    `mapstructure:"namespaces"`
	Capps         CappsConfig       `mapstructure:"capps"`
	Capprevisions ResourceToggle    `mapstructure:"capprevisions"`
	Configmaps    ResourceToggle    `mapstructure:"configmaps"`
	Secrets       ResourceToggle    `mapstructure:"secrets"`
	Imagebuilds   ImageBuildsConfig `mapstructure:"imagebuilds"`

	// Observability configures the Capp metrics endpoints served by the
	// capps handler. It is not a handler toggle of its own.
	Observability ObservabilityConfig `mapstructure:"observability"`

	// Cfunc configures function as a service on Fission.
	Cfunc CfuncConfig `mapstructure:"cfunc"`
}

// ImageBuildsConfig holds settings for ImageBuild routes.
type ImageBuildsConfig struct {
	ResourceToggle `mapstructure:",squash"`
}

// CfuncConfig controls cfunc (function as a service), which runs on Fission.
// Clients name a flavor and a size for a pool; the images and resources
// behind them live here.
type CfuncConfig struct {
	// Enabled toggles the cfunc endpoints. Default: false.
	Enabled bool `mapstructure:"enabled"`

	// RegistryPrefix is prepended to every flavor image as "<prefix>/<image>".
	// Empty uses the flavor images as written. Default: "ghcr.io/fission".
	RegistryPrefix string `mapstructure:"registryPrefix"`

	// ImagePullSecret is the Secret name written to every pool. The
	// Secret must exist in the pool's namespace.
	ImagePullSecret string `mapstructure:"imagePullSecret"`

	// AllowCustomBuild lets a request override the flavor's build image and
	// build command through its advanced block. It is off by default because
	// a caller who can create a pool could then make the Fission builder run
	// any image and command.
	AllowCustomBuild bool `mapstructure:"allowCustomBuild"`

	// MaxPoolSize is the highest poolSize a request may ask for. Each warm
	// pod reserves the resources of its size, so this bounds what one pool
	// can hold. Default: 10.
	MaxPoolSize int `mapstructure:"maxPoolSize"`

	// TerminationGracePeriodSeconds is the default grace period of a pool's
	// pods; 0 kills them at once. Default: 0.
	TerminationGracePeriodSeconds int64 `mapstructure:"terminationGracePeriodSeconds"`

	// MaxTerminationGracePeriodSeconds caps a request's value. Default: 360.
	MaxTerminationGracePeriodSeconds int64 `mapstructure:"maxTerminationGracePeriodSeconds"`

	// DefaultSize is the size used when a request names none.
	DefaultSize string `mapstructure:"defaultSize"`

	// Sizes maps a size name to the resources of each pool pod. A name must
	// not contain a dot: Viper would read it as a nested key.
	Sizes map[string]ResourceSize `mapstructure:"sizes"`

	// Flavors maps a flavor name to its images. Viper lowercases the names,
	// and a name must not contain a dot.
	Flavors map[string]CfuncFlavor `mapstructure:"flavors"`

	// FetcherResources are set on Fission's fetcher container in pool and
	// builder pods; Fission's chart gives it no limits.
	FetcherResources ResourceSize `mapstructure:"fetcherResources"`

	// BuilderResources are set on the builder container; Fission sets none.
	BuilderResources ResourceSize `mapstructure:"builderResources"`

	// TrustedCA mounts a CA bundle into the runtime container of every pool
	// and the builder container of every pool with a build image.
	TrustedCA CfuncTrustedCA `mapstructure:"trustedCA"`

	// OnboardNamespaces makes the first pool of a namespace set the
	// fission.io/enabled=true label on that namespace. It has an effect only
	// when Fission runs with tenancy.mode=dynamic. Default: false.
	OnboardNamespaces bool `mapstructure:"onboardNamespaces"`

	// Functions configures the cfunc function endpoints.
	Functions CfuncFunctionsConfig `mapstructure:"functions"`
}

// CfuncFunctionsConfig controls cfunc functions. A function takes its code
// from a git repository that the backend clones.
type CfuncFunctionsConfig struct {
	// Enabled toggles the function endpoints. Default: false.
	Enabled bool `mapstructure:"enabled"`

	// Git is the one git server that function code is cloned from.
	Git CfuncGitConfig `mapstructure:"git"`

	// MaxTriggers is the highest number of triggers of one function.
	// Default: 10.
	MaxTriggers int `mapstructure:"maxTriggers"`

	// MaxTimeoutSeconds is the highest timeoutSeconds a request may ask for.
	// Default: 300.
	MaxTimeoutSeconds int `mapstructure:"maxTimeoutSeconds"`

	// DefaultConcurrency is written when a request names no concurrency. It
	// is Fission's own default, 500. A low value looks safer but is a trap:
	// where Fission does not reuse a function's pod, every request takes a
	// new one, and a low limit answers 429 after a few requests. Default: 500.
	DefaultConcurrency int `mapstructure:"defaultConcurrency"`

	// MaxConcurrency is the highest concurrency a request may ask for. Each
	// pod reserves the resources of the pool's size. Default: 500.
	MaxConcurrency int `mapstructure:"maxConcurrency"`

	// MinCronIntervalSeconds is the shortest interval between two runs of a
	// cron trigger. Default: 60.
	MinCronIntervalSeconds int `mapstructure:"minCronIntervalSeconds"`

	// Queue bounds the queue triggers of every cluster that enables a kind.
	Queue CfuncQueueConfig `mapstructure:"queue"`
}

// CfuncQueueConfig bounds queue triggers. The connector pods of a trigger run
// in the function's namespace and share its quota with the function's pods.
type CfuncQueueConfig struct {
	// MaxReplicas is the highest number of connector pods of one trigger, and
	// the value of a trigger that names none. Default: 10.
	MaxReplicas int `mapstructure:"maxReplicas"`

	// MaxRetries is the highest maxRetries a request may ask for. Default: 10.
	MaxRetries int `mapstructure:"maxRetries"`

	// ConnectorResources are the resources of each connector pod of a trigger
	// that names none.
	ConnectorResources ResourceSize `mapstructure:"connectorResources"`
}

// CfuncGitConfig names the git server of function code and its credential.
type CfuncGitConfig struct {
	// BaseURL is an https URL that every function repository URL must start
	// with, for example "https://gitlab.example.com". The token is sent to
	// this host only.
	BaseURL string `mapstructure:"baseURL"`

	// Token is the access token for BaseURL. Inject via
	// CAPP_RESOURCES_CFUNC_FUNCTIONS_GIT_TOKEN.
	Token string `mapstructure:"token"`

	// Username is sent with the token. GitLab and GitHub accept any
	// non-empty value. Default: "oauth2".
	Username string `mapstructure:"username"`
}

// CfuncFlavor is the set of images and build settings behind one flavor.
type CfuncFlavor struct {
	// Image is the runtime image, relative to RegistryPrefix.
	Image string `mapstructure:"image"`

	// BuildImage is the default build image, relative to RegistryPrefix.
	// Empty means the flavor does not build source packages.
	BuildImage string `mapstructure:"buildImage"`

	// BuildCommand is the default build command. Empty uses "build", the
	// script name of the official Fission build images.
	BuildCommand string `mapstructure:"buildCommand"`

	// BuilderEnv is set on the builder container. It is a list because Viper
	// lowercases map keys, which would rename the variables.
	BuilderEnv []CfuncEnvVar `mapstructure:"builderEnv"`

	// RuntimeEnv is set on the runtime container of every pool of the
	// flavor, for example the variables that point a language at the trusted
	// CA bundle. A variable of the same name in the pool's own env wins.
	RuntimeEnv []CfuncEnvVar `mapstructure:"runtimeEnv"`

	// KeepArchive hands the runtime the package as one archive (JVM .jar).
	KeepArchive bool `mapstructure:"keepArchive"`
}

// CfuncTrustedCA names the ConfigMap that holds the CA bundle pools trust.
type CfuncTrustedCA struct {
	// ConfigMap is the name of a ConfigMap that must exist in every namespace
	// that holds a pool; the backend does not create it. It is mounted whole,
	// read-only, at /etc/cfunc/trusted-ca, so each key is a file there. A
	// mounted file is not trusted by itself: a flavor's runtimeEnv and
	// builderEnv point the language at it. Empty mounts nothing.
	ConfigMap string `mapstructure:"configMap"`
}

// CfuncEnvVar is one name/value pair of a builder or runtime container.
type CfuncEnvVar struct {
	Name  string `mapstructure:"name"`
	Value string `mapstructure:"value"`
}

// ImageRef joins RegistryPrefix and a flavor image into a full reference.
func (e CfuncConfig) ImageRef(image string) string {
	if image == "" || e.RegistryPrefix == "" {
		return image
	}
	return e.RegistryPrefix + "/" + image
}

// FlavorNames returns the configured flavor names in alphabetical order.
func (e CfuncConfig) FlavorNames() []string {
	return slices.Sorted(maps.Keys(e.Flavors))
}

// SizeNames returns the configured size names in alphabetical order.
func (e CfuncConfig) SizeNames() []string {
	return slices.Sorted(maps.Keys(e.Sizes))
}

// MetricsSelectorPlaceholder is replaced in every MetricsQuery.Query with the
// label matchers that scope the query to one Capp, for example
// `namespace="team-a",capp="web"`. It goes inside a vector selector's braces:
// `rate(http_requests_total{$selector}[5m])`.
const MetricsSelectorPlaceholder = "$selector"

// ObservabilityConfig configures the per-Capp metrics endpoints. Callers
// pick a metric by name; they never send PromQL.
type ObservabilityConfig struct {
	// Enabled toggles the metrics endpoints. Default: false.
	Enabled bool `mapstructure:"enabled"`

	// QueryURL is the Prometheus-compatible base URL that PromQL queries read
	// from. Any query parameters, such as an optional ?apikey=..., are kept on
	// every request, which is how a token reaches the server.
	// Required when enabled. Inject via CAPP_RESOURCES_OBSERVABILITY_QUERYURL.
	QueryURL string `mapstructure:"queryURL"`

	// Metrics are the queries served at
	// .../namespaces/{namespace}/capps/{name}/metrics/{metric}. At least one
	// is required when enabled.
	Metrics []MetricsQuery `mapstructure:"metrics"`

	// Labels are extra label matchers added to every query's selector, for
	// example to pin a Prometheus shared by several environments.
	Labels map[string]string `mapstructure:"labels"`
}

// MaxMetricSeries caps MetricsQuery.Series, because each entry is a separate
// Prometheus query run for one request.
const MaxMetricSeries = 10

// MetricsQuery is one named chart. It holds either a single Query or a list
// of Series drawn together, such as p50 and p95 latency.
type MetricsQuery struct {
	// Name identifies the metric in the API path. Must be a DNS-1123 label
	// and unique.
	Name string `mapstructure:"name"`

	// Description explains what the metric measures. Returned to clients.
	Description string `mapstructure:"description"`

	// Type is "gauge", "counter" or "histogram". Returned to clients as a
	// display hint.
	Type string `mapstructure:"type"`

	// Unit is the y-axis unit returned to clients, such as "seconds" or
	// "requests/s". Optional.
	Unit string `mapstructure:"unit"`

	// Query is a single PromQL expression, shorthand for one series whose
	// legend is Name. Set either Query or Series.
	Query string `mapstructure:"query"`

	// Series are several PromQL expressions shown as separate lines on the
	// same chart. Set either Query or Series. At most MaxMetricSeries.
	Series []MetricSeries `mapstructure:"series"`

	// ClusterLabel is the Prometheus label holding the cluster name. The
	// value matched is the cluster name from the request path. Required when
	// more than one cluster is configured, because QueryURL is shared by all
	// of them. With a single cluster it may be left empty; pin a shared
	// Prometheus with ObservabilityConfig.Labels instead.
	ClusterLabel string `mapstructure:"clusterLabel"`

	// NamespaceLabel is the Prometheus label holding the namespace. Required.
	NamespaceLabel string `mapstructure:"namespaceLabel"`

	// ObjectLabel is the Prometheus label holding the Capp name. Required.
	ObjectLabel string `mapstructure:"objectLabel"`
}

// MetricSeries is one line of a MetricsQuery.
type MetricSeries struct {
	// Legend labels the line. Required and unique within the metric.
	Legend string `mapstructure:"legend"`

	// Query is the PromQL expression. It must contain
	// MetricsSelectorPlaceholder in every vector selector.
	Query string `mapstructure:"query"`
}

// AllSeries returns the metric's lines, turning a single Query into one
// series whose legend is the metric name.
func (m MetricsQuery) AllSeries() []MetricSeries {
	if len(m.Series) > 0 {
		return m.Series
	}
	return []MetricSeries{{Legend: m.Name, Query: m.Query}}
}

// DesiredStateConfig controls the desired state store and drift detection.
type DesiredStateConfig struct {
	// Enabled records the desired state of Capps, ConfigMaps, Secrets and
	// namespaces, and reports drift when they are read. Default: false.
	Enabled bool `mapstructure:"enabled"`

	Mongo DesiredStateMongoConfig `mapstructure:"mongo"`

	Encryption DesiredStateEncryptionConfig `mapstructure:"encryption"`
}

// DesiredStateMongoConfig is the connection to MongoDB.
type DesiredStateMongoConfig struct {
	// URI is the connection string. Required when enabled.
	// Inject via CAPP_DESIREDSTATE_MONGO_URI.
	URI string `mapstructure:"uri"`

	// Database holds the "objects" collection. Default: "capp".
	Database string `mapstructure:"database"`

	// TimeoutSeconds bounds every operation. Default: 3.
	TimeoutSeconds int `mapstructure:"timeoutSeconds"`
}

// DesiredStateEncryptionConfig holds the keys that encrypt Secret values.
type DesiredStateEncryptionConfig struct {
	// ActiveKeyID names the key that encrypts new values. Required when enabled.
	ActiveKeyID string `mapstructure:"activeKeyID"`

	// Keys lists "<id>=<base64 of 32 bytes>" pairs separated by commas. Keep a
	// retired key here until every Secret it encrypted was written again.
	// Inject via CAPP_DESIREDSTATE_ENCRYPTION_KEYS.
	Keys string `mapstructure:"keys"`

	// VersionKey is the base64 of 32 bytes that keys the liveVersion tokens.
	// Required when enabled. It is not an encryption key and is never
	// rotated with them; changing it makes every drift a client holds stale
	// (one 409, then the client reads the drift again). All replicas need the
	// same one. Inject via CAPP_DESIREDSTATE_ENCRYPTION_VERSIONKEY.
	VersionKey string `mapstructure:"versionKey"`
}

type ResourceQuantities struct {
	CPU    string `mapstructure:"cpu"    json:"cpu"`
	Memory string `mapstructure:"memory" json:"memory"`
}

type ResourceSize struct {
	Requests ResourceQuantities `mapstructure:"requests" json:"requests"`
	Limits   ResourceQuantities `mapstructure:"limits"   json:"limits"`
}

type CappSizes struct {
	Small  ResourceSize `mapstructure:"small"  json:"small"`
	Medium ResourceSize `mapstructure:"medium" json:"medium"`
	Large  ResourceSize `mapstructure:"large"  json:"large"`
}

// ResourceConfig holds configuration for all resource handlers,
type ResourceConfig struct {
	CappSizes CappSizes `mapstructure:"cappSizes"`
}

// Config is the root configuration object for the capp-backend server.
// It is populated once at startup by Load and then treated as read-only.
type Config struct {
	Authorization AuthorizationConfig `mapstructure:"authorization"`
	Server        ServerConfig        `mapstructure:"server"`
	Auth          AuthConfig          `mapstructure:"auth"`
	Logging       LoggingConfig       `mapstructure:"logging"`
	Metrics       MetricsConfig       `mapstructure:"metrics"`
	Tracing       TracingConfig       `mapstructure:"tracing"`
	Clusters      []ClusterConfig     `mapstructure:"clusters"`
	Resources     ResourcesConfig     `mapstructure:"resources"`
	DesiredState  DesiredStateConfig  `mapstructure:"desiredState"`
	Sizes         CappSizes           `mapstructure:"cappSizes"`

	// GitSyncConfigured is true when the configuration still turns on the
	// removed Git sync. It has no effect except for a warning at startup.
	GitSyncConfigured bool `mapstructure:"-"`
}

// Load reads configuration from the file at path (if non-empty) and from
// CAPP_* environment variables, applies defaults, and returns a validated
// Config. It does NOT call Validate — callers should do that separately so
// they can decide how to handle validation errors.
func Load(path string) (*Config, error) {
	v := viper.New()
	setDefaults(v)

	// Bind environment variables. CAPP_SERVER_PORT → server.port, etc.
	v.SetEnvPrefix("CAPP")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	var raw map[string]any
	if path != "" {
		var err error
		raw, err = readConfigFile(v, path)
		if err != nil {
			return nil, err
		}
	}

	var cfg Config
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, err
	}

	// Viper lowercases every map key it unmarshals, but Prometheus label
	// names are case-sensitive. Recover the original key casing from the raw
	// decoded file, but take each value from the unmarshalled map so that
	// CAPP_RESOURCES_OBSERVABILITY_LABELS_<KEY> overrides still apply.
	if labels := rawStringMap(raw, "resources.observability.labels"); labels != nil {
		merged := cfg.Resources.Observability.Labels
		for key := range labels {
			if value, ok := merged[strings.ToLower(key)]; ok {
				labels[key] = value
			}
		}
		cfg.Resources.Observability.Labels = labels
	}

	for i := range cfg.Clusters {
		if cfg.Clusters[i].DisplayName == "" {
			cfg.Clusters[i].DisplayName = cfg.Clusters[i].Name
		}

		// Viper's AutomaticEnv does not apply env var overrides to elements
		// inside a slice when using Unmarshal (only to top-level/mapped keys),
		// so CAPP_CLUSTERS_<i>_CREDENTIAL_INLINE_TOKEN must be read explicitly.
		if cfg.Clusters[i].Credential.Inline != nil {
			envKey := fmt.Sprintf("CAPP_CLUSTERS_%d_CREDENTIAL_INLINE_TOKEN", i)
			if token := os.Getenv(envKey); token != "" {
				cfg.Clusters[i].Credential.Inline.Token = token
			}
		}
	}

	cfg.Resources.Observability.QueryURL = strings.TrimSpace(cfg.Resources.Observability.QueryURL)
	cfg.GitSyncConfigured = v.GetBool("gitops.enabled")

	return &cfg, nil
}

// readConfigFile loads path into v and returns the file decoded into a plain
// map, with its original key casing intact (viper's own ReadConfig/Unmarshal
// path lowercases every map key, which loses information for values such as
// LDAP key IDs or Prometheus label names that are case-sensitive).
func readConfigFile(v *viper.Viper, path string) (map[string]any, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	v.SetConfigFile(path)
	if err := v.ReadConfig(bytes.NewReader(data)); err != nil {
		return nil, err
	}

	decoder, err := viper.NewCodecRegistry().Decoder(strings.TrimPrefix(filepath.Ext(path), "."))
	if err != nil {
		return nil, err
	}
	raw := make(map[string]any)
	if err := decoder.Decode(data, raw); err != nil {
		return nil, err
	}

	if v.GetString("auth.mode") == AuthModeLDAP {
		if err := validateLDAPFileKeyIDs(raw, "auth.ldap.verificationkeys"); err != nil {
			return nil, err
		}
	}
	if err := validateCfuncFileNames(raw); err != nil {
		return nil, err
	}
	return raw, nil
}

// rawStringMap navigates raw (as decoded by readConfigFile) through the
// dot-separated path, matching each segment case-insensitively, and returns
// the map found at that path with its original key casing. Returns nil if
// the path does not lead to a map.
func rawStringMap(raw map[string]any, path string) map[string]string {
	var cur any = raw
	for segment := range strings.SplitSeq(path, ".") {
		m, ok := asStringKeyedMap(cur)
		if !ok {
			return nil
		}
		found := false
		for key, value := range m {
			if strings.EqualFold(key, segment) {
				cur = value
				found = true
				break
			}
		}
		if !found {
			return nil
		}
	}

	m, ok := asStringKeyedMap(cur)
	if !ok {
		return nil
	}
	result := make(map[string]string, len(m))
	for key, value := range m {
		result[key] = fmt.Sprint(value)
	}
	return result
}

// asStringKeyedMap normalizes the two map shapes a YAML/JSON decoder can
// produce (map[string]any, and map[any]any for some YAML decoders) into a
// single map[string]any view.
func asStringKeyedMap(v any) (map[string]any, bool) {
	switch m := v.(type) {
	case map[string]any:
		return m, true
	case map[any]any:
		out := make(map[string]any, len(m))
		for key, value := range m {
			out[fmt.Sprint(key)] = value
		}
		return out, true
	default:
		return nil, false
	}
}

// setDefaults registers Viper default values for every config key.
// These are the lowest-priority values: they are overridden by the config
// file and by environment variables.
func setDefaults(v *viper.Viper) {
	// Server
	v.SetDefault("server.port", 8080)
	v.SetDefault("server.readTimeoutSeconds", 30)
	v.SetDefault("server.writeTimeoutSeconds", 30)
	v.SetDefault("server.idleTimeoutSeconds", 60)
	v.SetDefault("server.corsAllowedOrigins", []string{})
	v.SetDefault("server.cliDownloadBaseURL", "")

	// Authorization
	v.SetDefault("authorization.mode", AuthorizationModeKubernetes)
	v.SetDefault("authorization.robots.enabled", false)
	v.SetDefault("authorization.robots.defaultTTLDays", 90)
	v.SetDefault("authorization.robots.maxTTLDays", 365)
	v.SetDefault("authorization.robots.maxPerNamespace", 20)

	// Auth
	v.SetDefault("auth.mode", AuthModePassthrough)
	v.SetDefault("auth.openshift.scopes", []string{"user:info", "user:check-access"})
	v.SetDefault("auth.openshift.tokenCacheTTLSeconds", 60)
	// Register required scalar keys even when LDAP is absent from YAML so
	// AutomaticEnv includes environment-only values during Unmarshal.
	for _, key := range []string{
		"url", "caCert", "bindDN", "bindPassword", "userBaseDN", "userFilter",
		"groupBaseDN", "issuer", "audience", "signingKeyID", "signingPrivateKey",
	} {
		v.SetDefault("auth.ldap."+key, "")
	}
	v.SetDefault("auth.ldap.usernameAttribute", "sAMAccountName")
	v.SetDefault("auth.ldap.groupFilter", "(&(objectClass=group)(member={userDN}))")
	v.SetDefault("auth.ldap.groupNameAttribute", "sAMAccountName")
	v.SetDefault("auth.ldap.timeoutSeconds", 10)
	v.SetDefault("auth.ldap.tokenTTLSeconds", 900)
	v.SetDefault("auth.ldap.verificationKeys", map[string]string{})
	v.SetDefault("auth.rateLimit.enabled", true)
	v.SetDefault("auth.rateLimit.requestsPerSecond", 20.0)
	v.SetDefault("auth.rateLimit.burst", 40)
	v.SetDefault("auth.rateLimit.maxIPTracked", 10_000)

	// Logging
	v.SetDefault("logging.level", "info")
	v.SetDefault("logging.format", "json")
	v.SetDefault("logging.addCallerInfo", false)

	// Metrics
	v.SetDefault("metrics.enabled", true)
	v.SetDefault("metrics.path", "/metrics")

	// Tracing
	v.SetDefault("tracing.enabled", false)
	v.SetDefault("tracing.serviceName", "capp-backend")
	v.SetDefault("tracing.sampleRate", 0.1)

	// Resources — all enabled by default
	v.SetDefault("resources.namespaces.enabled", true)
	v.SetDefault("resources.capps.enabled", true)
	v.SetDefault("resources.capps.maxLogStreams", 100)
	v.SetDefault("resources.capprevisions.enabled", true)
	v.SetDefault("resources.configmaps.enabled", true)
	v.SetDefault("resources.secrets.enabled", true)
	v.SetDefault("resources.imagebuilds.enabled", true)

	// Desired state — disabled by default
	v.SetDefault("desiredState.enabled", false)
	v.SetDefault("desiredState.mongo.uri", "")
	v.SetDefault("desiredState.mongo.database", "capp")
	v.SetDefault("desiredState.mongo.timeoutSeconds", 3)
	v.SetDefault("desiredState.encryption.activeKeyID", "")
	v.SetDefault("desiredState.encryption.keys", "")
	v.SetDefault("desiredState.encryption.versionKey", "")

	// Observability — disabled by default
	v.SetDefault("resources.observability.enabled", false)
	v.SetDefault("resources.observability.queryURL", "")

	// cfunc — disabled by default
	v.SetDefault("resources.cfunc.enabled", false)
	v.SetDefault("resources.cfunc.registryPrefix", "ghcr.io/fission")
	v.SetDefault("resources.cfunc.allowCustomBuild", false)
	v.SetDefault("resources.cfunc.maxPoolSize", 10)
	v.SetDefault("resources.cfunc.terminationGracePeriodSeconds", 0)
	v.SetDefault("resources.cfunc.maxTerminationGracePeriodSeconds", 360)
	v.SetDefault("resources.cfunc.fetcherResources.requests.cpu", "10m")
	v.SetDefault("resources.cfunc.fetcherResources.requests.memory", "16Mi")
	v.SetDefault("resources.cfunc.fetcherResources.limits.cpu", "200m")
	v.SetDefault("resources.cfunc.fetcherResources.limits.memory", "128Mi")
	v.SetDefault("resources.cfunc.builderResources.requests.cpu", "100m")
	v.SetDefault("resources.cfunc.builderResources.requests.memory", "256Mi")
	v.SetDefault("resources.cfunc.builderResources.limits.cpu", "1")
	v.SetDefault("resources.cfunc.builderResources.limits.memory", "1Gi")
	v.SetDefault("resources.cfunc.trustedCA.configMap", "")
	v.SetDefault("resources.cfunc.onboardNamespaces", false)
	v.SetDefault("resources.cfunc.functions.enabled", false)
	v.SetDefault("resources.cfunc.functions.git.baseURL", "")
	v.SetDefault("resources.cfunc.functions.git.token", "")
	v.SetDefault("resources.cfunc.functions.git.username", "oauth2")
	v.SetDefault("resources.cfunc.functions.maxTriggers", 10)
	v.SetDefault("resources.cfunc.functions.maxTimeoutSeconds", 300)
	v.SetDefault("resources.cfunc.functions.defaultConcurrency", 500)
	v.SetDefault("resources.cfunc.functions.maxConcurrency", 500)
	v.SetDefault("resources.cfunc.functions.minCronIntervalSeconds", 60)
	v.SetDefault("resources.cfunc.functions.queue.maxReplicas", 10)
	v.SetDefault("resources.cfunc.functions.queue.maxRetries", 10)
	v.SetDefault("resources.cfunc.functions.queue.connectorResources.requests.cpu", "50m")
	v.SetDefault("resources.cfunc.functions.queue.connectorResources.requests.memory", "64Mi")
	v.SetDefault("resources.cfunc.functions.queue.connectorResources.limits.cpu", "200m")
	v.SetDefault("resources.cfunc.functions.queue.connectorResources.limits.memory", "128Mi")

	// Capp t-shirt sizes
	v.SetDefault("cappSizes.small.requests.cpu", "250m")
	v.SetDefault("cappSizes.small.requests.memory", "256Mi")
	v.SetDefault("cappSizes.small.limits.cpu", "500m")
	v.SetDefault("cappSizes.small.limits.memory", "512Mi")
	v.SetDefault("cappSizes.medium.requests.cpu", "500m")
	v.SetDefault("cappSizes.medium.requests.memory", "512Mi")
	v.SetDefault("cappSizes.medium.limits.cpu", "1")
	v.SetDefault("cappSizes.medium.limits.memory", "1Gi")
	v.SetDefault("cappSizes.large.requests.cpu", "1")
	v.SetDefault("cappSizes.large.requests.memory", "1Gi")
	v.SetDefault("cappSizes.large.limits.cpu", "2")
	v.SetDefault("cappSizes.large.limits.memory", "2Gi")
}
