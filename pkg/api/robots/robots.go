// Package robots holds the robot token request/response DTOs of the REST API.
//
// A robot is a named, non-human principal with one role (viewer or editor) in
// one namespace on one cluster. Its token is returned only by create and
// rotate, once. The package imports nothing outside pkg/api, so clients
// (cappctl, capp-mcp, the UI's generated types) can share it.
package robots

// RobotRequest creates a robot.
type RobotRequest struct {
	// Name is a DNS-1123 label, unique in the namespace.
	Name string `json:"name"`
	// Role is "viewer" or "editor".
	Role string `json:"role"`
	// TTLDays is the token lifetime in days, 1 to the configured maximum.
	// Omitted means the configured default.
	TTLDays *int `json:"ttlDays,omitempty"`
	// Description is free text up to 256 characters, no control characters.
	Description string `json:"description,omitempty"`
}

// RotateRequest rotates a robot's token. The body is optional; without
// ttlDays the robot's stored lifetime is reused, capped at the current maximum.
type RotateRequest struct {
	TTLDays *int `json:"ttlDays,omitempty"`
}

// Robot is a robot without its token.
type Robot struct {
	Name        string `json:"name"`
	Namespace   string `json:"namespace"`
	Cluster     string `json:"cluster"`
	Role        string `json:"role"`
	CreatedBy   string `json:"createdBy"`
	CreatedAt   string `json:"createdAt"`
	ExpiresAt   string `json:"expiresAt"`
	Description string `json:"description,omitempty"`
	// Expired is true once ExpiresAt has passed. Expired robots are kept until
	// deleted or rotated.
	Expired bool `json:"expired"`
	// Orphaned is true when the namespace was deleted and recreated after the
	// robot was made. Such a robot grants nothing; delete it.
	Orphaned bool `json:"orphaned"`
}

// RobotWithToken is the response of create and rotate. Token is shown only
// here; the backend keeps nothing it can be recovered from.
type RobotWithToken struct {
	Robot
	Token string `json:"token"`
}

// RobotListResponse lists the robots of a namespace.
type RobotListResponse struct {
	Items []Robot `json:"items"`
	Total int     `json:"total"`
}

// Roles a robot may have.
const (
	RoleViewer = "viewer"
	RoleEditor = "editor"
)

// MaxDescriptionLength bounds Robot.Description.
const MaxDescriptionLength = 256
