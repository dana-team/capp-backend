// Package auth holds the authentication DTOs of the REST API.
//
// It imports nothing outside pkg/api, so clients (cappctl, capp-mcp, studio)
// can share these types without the server's dependencies.
package auth

// WhoAmIResponse describes the verified caller of GET /api/v1/auth/whoami.
type WhoAmIResponse struct {
	// Username is the verified username, the same name RoleBindings and
	// backend policy bindings match.
	Username string `json:"username"`
	// Groups are the verified groups. Never null: no groups is [].
	Groups []string `json:"groups"`
	// AuthProvider identifies the provider that verified the identity.
	AuthProvider string `json:"authProvider,omitempty"`
}
