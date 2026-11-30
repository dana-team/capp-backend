// Package namespaces holds the namespace request/response DTOs of the REST API.
//
// It imports only other DTO packages, so clients (cappctl, capp-mcp) can share these types
// without pulling in the server handler and its Kubernetes/Gin dependencies.
// The handler package internal/resources/cluster/namespaces aliases them.
package namespaces

import (
	"github.com/dana-team/capp-backend/pkg/api/common"
	"github.com/dana-team/capp-backend/pkg/api/drift"
)

// NamespaceListResponse is the response envelope for the list endpoint.
type NamespaceListResponse struct {
	Items     []NamespaceItem `json:"items"`
	Total     int             `json:"total"`
	CanCreate bool            `json:"canCreate"`

	// Missing lists namespaces that have a recorded desired state but no longer
	// exist. Only callers who can create namespaces receive it.
	Missing []drift.Missing `json:"missing,omitempty"`
}

// UsedQuotaInfo holds current resource usage within a namespace's quota.
type UsedQuotaInfo struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
	Pods   *int   `json:"pods,omitempty"`
}

// QuotaInfo holds the hard values and current usage from a namespace's
// ResourceQuota. CPU and Memory are its requests.cpu and requests.memory.
type QuotaInfo struct {
	CPU    string         `json:"cpu,omitempty"`
	Memory string         `json:"memory,omitempty"`
	Pods   *int           `json:"pods,omitempty"`
	Used   *UsedQuotaInfo `json:"used,omitempty"`
}

// NamespaceItem is the simplified namespace representation returned to the frontend.
type NamespaceItem struct {
	// Name is the Kubernetes namespace name.
	Name string `json:"name"`

	// Status is the namespace phase: "Active" or "Terminating".
	Status string `json:"status"`

	// Quota holds the resource quota hard limits and current usage.
	// Nil when no ResourceQuota exists for the namespace.
	Quota *QuotaInfo `json:"quota,omitempty"`

	// Users contains Kubernetes-mode RoleBinding users or direct backend-policy editors.
	// Nil when membership is unavailable, including an invalid policy.
	Users *[]string `json:"users,omitempty"`

	// Bindings and policy metadata are present only in backend-policy mode.
	Bindings              *[]Binding `json:"bindings,omitempty"`
	PolicyResourceVersion string     `json:"policyResourceVersion,omitempty"`
	PolicyState           string     `json:"policyState,omitempty"`

	// CanEdit is true when the authenticated user has admin-level permission
	// to modify the namespace's quota and full user list (via PUT).
	CanEdit bool `json:"canEdit"`

	// Warnings reports side effects that failed although the request succeeded.
	Warnings []common.Warning `json:"warnings,omitempty"`

	// Drift compares the namespace with its recorded desired state. Only
	// requests for one namespace set it.
	Drift *drift.Drift `json:"drift,omitempty"`
}

// ResourceQuota is the requested quota for a namespace: CPU and Memory cap the
// sum of the pods' requests (requests.cpu, requests.memory), Pods their number.
type ResourceQuota struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
	Pods   int    `json:"pods,omitempty"`
}

// CreateNamespaceRequest specifies a new namespace's membership and quota.
type CreateNamespaceRequest struct {
	Bindings *[]Binding     `json:"bindings,omitempty"`
	Name     string         `json:"name" binding:"required"`
	Users    *[]string      `json:"users,omitempty"`
	Quota    *ResourceQuota `json:"quota,omitempty"`
}

// UpdateNamespaceRequest replaces the supplied namespace membership and quota.
type UpdateNamespaceRequest struct {
	Bindings              *[]Binding     `json:"bindings,omitempty"`
	PolicyResourceVersion *string        `json:"policyResourceVersion,omitempty"`
	Users                 *[]string      `json:"users,omitempty"`
	Quota                 *ResourceQuota `json:"quota,omitempty"`
}

// PatchNamespaceRequest adds namespace membership without removing existing grants.
type PatchNamespaceRequest struct {
	Bindings              *[]Binding `json:"bindings,omitempty"`
	PolicyResourceVersion *string    `json:"policyResourceVersion,omitempty"`
	Users                 *[]string  `json:"users,omitempty"`
}

// Binding assigns an application role to a named user or group.
// Names must be nonblank, without surrounding whitespace or control characters.
type Binding struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Role string `json:"role"`
}
