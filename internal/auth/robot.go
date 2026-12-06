package auth

import (
	"errors"
	"net/http"
	"strings"

	"github.com/dana-team/capp-backend/internal/robottoken"
)

// AuthProviderRobot is ClusterCredential.AuthProvider for a robot token.
const AuthProviderRobot = "robot"

// ErrRobotUnavailable means robot observations have not synchronized yet. It is
// answered as 503 POLICY_UNAVAILABLE, so a CI job retries instead of treating
// its token as invalid.
var ErrRobotUnavailable = errors.New("authorization policy is unavailable")

// RobotIdentity is the principal behind a verified robot token. Authorization
// decides from this field only, never from the username, so a User or Group
// named like a robot matches nothing a robot owns and the reverse.
type RobotIdentity struct {
	ID           string
	Cluster      string
	Namespace    string
	NamespaceUID string
	Name         string
	Role         string
}

// RobotUsername is the display and audit name of a robot.
func RobotUsername(namespace, name string) string {
	return "robot:" + namespace + "/" + name
}

// RobotVerifier verifies robot tokens. Only the backend-policy request chain
// implements it; every other AuthManager leaves robot tokens unauthenticated.
type RobotVerifier interface {
	VerifyRobot(token string) (ClusterCredential, error)
}

// IsRobotToken reports whether a bearer token claims to be a robot token. Such
// a token is never sent to an AuthManager, valid or not.
func IsRobotToken(token string) bool { return robottoken.Is(token) }

// RequestBearerToken returns the bearer token of a request, if any.
func RequestBearerToken(r *http.Request) (string, bool) {
	token, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token, found && token != ""
}
