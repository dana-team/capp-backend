// Package imagebuilds contains the shared ImageBuild API DTOs.
package imagebuilds

import (
	"github.com/dana-team/capp-backend/pkg/api/common"
	"github.com/dana-team/capp-backend/pkg/api/drift"
)

// Request describes ImageBuild intent. Secret fields contain reference names only.
type Request struct {
	Name string `json:"name"`
	Spec Spec   `json:"spec"`
}

// Spec is the durable ImageBuild configuration accepted by the backend.
type Spec struct {
	Source     Source      `json:"source"`
	BuildFile  BuildFile   `json:"buildFile"`
	Rebuild    *Rebuild    `json:"rebuild,omitempty"`
	Output     Output      `json:"output"`
	OnPush     *OnPush     `json:"onPush,omitempty"`
	GitWebhook *GitWebhook `json:"gitWebhook,omitempty"`
}

type Source struct {
	Type       string    `json:"type"`
	Git        GitSource `json:"git"`
	ContextDir string    `json:"contextDir,omitempty"`
}

type GitSource struct {
	URL         string `json:"url"`
	Revision    string `json:"revision,omitempty"`
	CloneSecret string `json:"cloneSecret,omitempty"`
}

type BuildFile struct {
	Mode string `json:"mode"`
}

type Rebuild struct {
	Mode string `json:"mode"`
}

type Output struct {
	Image      string `json:"image"`
	PushSecret string `json:"pushSecret,omitempty"`
}

type OnPush struct {
	WebhookSecretName string `json:"webhookSecretName"`
	WebhookSecretKey  string `json:"webhookSecretKey"`
}

// GitWebhook selects the namespace Secret used to authenticate Capp webhook deliveries.
type GitWebhook struct {
	SecretName string `json:"secretName"`
	SecretKey  string `json:"secretKey"`
}

// Response includes non-sensitive configuration and operator observations.
type Response struct {
	Name      string           `json:"name"`
	Namespace string           `json:"namespace"`
	Spec      map[string]any   `json:"spec"`
	Status    map[string]any   `json:"status,omitempty"`
	Drift     *drift.Drift     `json:"drift,omitempty"`
	Warnings  []common.Warning `json:"warnings,omitempty"`
}

// ListResponse is the response to an ImageBuild list request.
type ListResponse struct {
	Items   []Response      `json:"items"`
	Total   int             `json:"total"`
	Missing []drift.Missing `json:"missing,omitempty"`
}

// MigrateRequest moves an ImageBuild to an explicitly selected cluster and namespace.
type MigrateRequest struct {
	TargetCluster   string `json:"targetCluster" binding:"required"`
	TargetNamespace string `json:"targetNamespace" binding:"required"`
	DeleteSource    bool   `json:"deleteSource"`
}

// MigrateResponse describes the destination created by an ImageBuild migration.
type MigrateResponse struct {
	Name            string           `json:"name"`
	SourceCluster   string           `json:"sourceCluster"`
	SourceNamespace string           `json:"sourceNamespace"`
	TargetCluster   string           `json:"targetCluster"`
	TargetNamespace string           `json:"targetNamespace"`
	SourceDeleted   bool             `json:"sourceDeleted"`
	Warnings        []common.Warning `json:"warnings,omitempty"`
}
