// Package middleware provides the Gin middleware stack for capp-backend.
//
// Middleware is applied in this order (outermost first):
//
//  1. Recovery   — catches panics, returns 500
//  2. Logging    — records each request after completion
//  3. Metrics    — records Prometheus counters and histograms after completion
//  4. CORS       — sets Access-Control-* headers; short-circuits OPTIONS requests
//  5. ClientVersion — warns known clients (cappctl) at least one minor release behind the backend
//  6. RateLimit  — token-bucket rate limiter per client IP
//  7. Policy     — verifies identity and authorizes backend resource execution
//
// Context keys are defined in keys.go so every middleware and handler can
// reference them without importing the specific middleware package.
package middleware

// Context key type prevents collisions with other packages' string keys.
type contextKey string

const (
	// CredentialKey is the gin.Context key for the auth.ClusterCredential
	// attached during authentication. Handlers must not access credentials
	// directly — they should use the K8s client placed at K8sClientKey.
	CredentialKey contextKey = "credential"

	// K8sClientKey is the gin.Context key for the controller-runtime
	// client.Client attached by policy middleware. This is the scoped
	// client that every resource handler uses for cluster API calls.
	K8sClientKey contextKey = "k8sClient"

	// ClusterMetaKey is the gin.Context key for the cluster.ClusterMeta value
	// attached by policy middleware. Handlers can use it to include the
	// cluster name in responses.
	ClusterMetaKey contextKey = "clusterMeta"

	// AdminK8sClientKey is the system execution client attached after policy
	// authorization for desired-state reconciliation reads.
	AdminK8sClientKey contextKey = "adminK8sClient"

	// PodLogsKey is the gin.Context key for the cluster.PodLogs function that
	// reads pod logs after policy authorization.
	PodLogsKey contextKey = "podLogs"

	// PodStreamKey is the gin.Context key for the cluster.PodStream that
	// watches pods and follows their logs after policy authorization.
	PodStreamKey contextKey = "podStream"
)
