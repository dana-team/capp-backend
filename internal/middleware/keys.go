// Package middleware provides the Gin middleware stack for capp-backend.
//
// Middleware is applied in this order (outermost first):
//
//  1. Recovery   — catches panics, logs them with their stack, returns 500
//  2. RequestID  — assigns the X-Request-ID that logs and error envelopes carry
//  3. Logging    — records each request after completion, with error causes
//  4. Metrics    — records Prometheus counters and histograms after completion
//  5. CORS       — sets Access-Control-* headers; short-circuits OPTIONS requests
//  6. ClientVersion — warns known clients (cappctl) at least one minor release behind the backend
//  7. RateLimit  — token-bucket rate limiter per client IP
//  8. Auth       — validates the Authorization header, attaches ClusterCredential
//  9. Cluster    — resolves :cluster path param, builds scoped K8s client
//
// Context keys are defined in keys.go so every middleware and handler can
// reference them without importing the specific middleware package.
package middleware

// Context key type prevents collisions with other packages' string keys.
type contextKey string

const (
	// CredentialKey is the gin.Context key for the auth.ClusterCredential
	// attached by the auth middleware. Handlers must not access credentials
	// directly — they should use the K8s client placed at K8sClientKey.
	CredentialKey contextKey = "credential"

	// K8sClientKey is the gin.Context key for the controller-runtime
	// client.Client attached by the cluster middleware. This is the scoped
	// client that every resource handler uses for cluster API calls.
	K8sClientKey contextKey = "k8sClient"

	// ClusterMetaKey is the gin.Context key for the cluster.ClusterMeta value
	// attached by the cluster middleware. Handlers can use it to include the
	// cluster name in responses.
	ClusterMetaKey contextKey = "clusterMeta"

	// AdminK8sClientKey is the gin.Context key for the admin-scoped controller-runtime
	// client.Client attached by the cluster middleware. It uses the cluster's own
	// service account credentials (no user token override), giving it the cluster-level
	// permissions the backend SA was granted. Use this for administrative listing
	// operations (e.g. namespace discovery) where user-scoped RBAC is too restrictive.
	AdminK8sClientKey contextKey = "adminK8sClient"

	// PodLogsKey is the gin.Context key for the cluster.PodLogs function that
	// reads pod logs with the caller's credential. It is set in Kubernetes
	// authorization mode only.
	PodLogsKey contextKey = "podLogs"

	// PodStreamKey is the gin.Context key for the cluster.PodStream that
	// watches pods and follows their logs with the caller's credential. It is
	// set in Kubernetes authorization mode only.
	PodStreamKey contextKey = "podStream"
)
