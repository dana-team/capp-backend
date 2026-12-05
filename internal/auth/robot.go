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

// RequestRobotToken reports whether a request claims to carry a robot token and
// returns the token. Any Authorization header that contains the robot prefix
// claims one, whatever its scheme, case or spacing, so such a header is never
// sent to an AuthManager (LDAP, an OpenShift reviewer or a TokenReview), valid
// or not. token is empty when the header is not a well-formed bearer token; it
// then fails verification.
func RequestRobotToken(r *http.Request) (token string, claimed bool) {
	header := r.Header.Get("Authorization")
	if !strings.Contains(header, robottoken.Prefix) {
		return "", false
	}
	scheme, rest, found := strings.Cut(strings.TrimSpace(header), " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return "", true
	}
	token = strings.TrimSpace(rest)
	if !robottoken.Is(token) {
		return "", true
	}
	return token, true
}
