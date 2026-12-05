package policy

import (
	"errors"
	"slices"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"k8s.io/apimachinery/pkg/api/validation"
)

// robotAuthTotal counts robot token verifications by result. There is no robot
// label: the set of robots is unbounded.
var robotAuthTotal = promauto.NewCounterVec(prometheus.CounterOpts{
	Name: "capp_backend_robot_auth_total",
	Help: "Robot token verifications by result (ok, invalid, expired, unavailable).",
}, []string{"result"})

// Option configures optional parts of the policy chain.
type Option func(*options)

type options struct {
	robots *authorization.RobotStore
}

func applyOptions(opts []Option) options {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// WithRobots verifies robot tokens against store. Without it every robot token
// is a 401, which makes authorization.robots.enabled=false a kill switch.
func WithRobots(store *authorization.RobotStore) Option {
	return func(o *options) { o.robots = store }
}

// VerifyRobot verifies a robot token for this request. The credential is bound
// to the robot's own cluster: global discovery sees only that cluster, and
// every other lookup in this request returns the same robot credential, which
// authorization then denies anywhere outside the robot's namespace.
func (a *requestAuthentication) VerifyRobot(token string) (auth.ClusterCredential, error) {
	if a.robots == nil {
		return auth.ClusterCredential{}, auth.ErrUnauthenticated
	}
	robot, err := a.robots.Verify(token)
	switch {
	case errors.Is(err, authorization.ErrUnavailable):
		robotAuthTotal.WithLabelValues("unavailable").Inc()
		return auth.ClusterCredential{}, auth.ErrRobotUnavailable
	case errors.Is(err, authorization.ErrRobotExpired):
		robotAuthTotal.WithLabelValues("expired").Inc()
		return auth.ClusterCredential{}, auth.ErrTokenExpired
	case err != nil:
		robotAuthTotal.WithLabelValues("invalid").Inc()
		return auth.ClusterCredential{}, auth.ErrUnauthenticated
	}
	robotAuthTotal.WithLabelValues("ok").Inc()
	credential := auth.ClusterCredential{
		ImpersonateUser:   auth.RobotUsername(robot.Namespace, robot.Name),
		AuthProvider:      auth.AuthProviderRobot,
		IdentityAuthority: "robot:" + robot.Cluster,
		Robot: &auth.RobotIdentity{
			ID: robot.ID, Cluster: robot.Cluster, Namespace: robot.Namespace,
			NamespaceUID: robot.NamespaceUID, Name: robot.Name, Role: robot.Role,
		},
	}
	a.robot = &credential
	a.credentials = map[string]auth.ClusterCredential{robot.Cluster: credential}
	return credential, nil
}

// authorizeRobot is the only rule that grants a robot anything: its own
// namespace on its own cluster, still the namespace instance it was created in,
// eligible like a user's namespace, with a role the route allows.
func authorizeRobot(target Target, robot *auth.RobotIdentity, cluster, namespace string, roles []string) (authorization.NamespaceState, error) {
	if target.Store == nil {
		return authorization.NamespaceState{}, authorization.ErrUnavailable
	}
	if robot.Cluster != cluster || robot.Namespace != namespace || !slices.Contains(roles, robot.Role) {
		return authorization.NamespaceState{}, authorization.ErrDenied
	}
	if err := target.Store.CheckTarget(namespace); err != nil {
		return authorization.NamespaceState{}, err
	}
	state := target.Store.Lookup(namespace)
	switch state.Reason {
	case authorization.Ready:
	case authorization.CacheNotReady, authorization.AssociationPending:
		return state, authorization.ErrUnavailable
	default:
		return state, authorization.ErrDenied
	}
	if state.Namespace == nil || string(state.Namespace.UID) != robot.NamespaceUID {
		return state, authorization.ErrDenied
	}
	return state, nil
}

// eligible returns the ready namespaces a credential may use with roles. A
// robot has at most one; the bool is false while observations are incomplete.
func (t Target) eligible(cluster string, cred auth.ClusterCredential, roles []string) ([]authorization.NamespaceState, bool) {
	if cred.Robot == nil {
		return t.Store.Eligible(cred.ImpersonateUser, cred.ImpersonateGroups, roles)
	}
	if t.Store.Lookup(cred.Robot.Namespace).Reason == authorization.CacheNotReady {
		return nil, false
	}
	state, err := authorizeRobot(t, cred.Robot, cluster, cred.Robot.Namespace, roles)
	if err != nil {
		return []authorization.NamespaceState{}, true
	}
	return []authorization.NamespaceState{state}, true
}

// authorize checks one namespace for a credential with roles.
func (t Target) authorize(cluster, namespace string, cred auth.ClusterCredential, roles []string) (authorization.NamespaceState, error) {
	if cred.Robot != nil {
		return authorizeRobot(t, cred.Robot, cluster, namespace, roles)
	}
	return t.Store.Authorize(namespace, cred.ImpersonateUser, cred.ImpersonateGroups, roles)
}

// RobotAccess is the prepared decision of a robot management route.
type RobotAccess struct {
	// Operator is true when cluster operator authority, not a namespace role,
	// allowed the request.
	Operator bool
	// State is the live namespace observation the decision used.
	State authorization.NamespaceState
	// Caller is the verified user; never a robot.
	Caller auth.ClusterCredential
}

// RequireRobotAccess returns the prepared decision of a robot management route.
// A missing decision denies; it never falls back to another authorization path.
func RequireRobotAccess(c *gin.Context) (RobotAccess, bool) {
	decision, ok := requestPolicyDecision(c)
	if !Enabled(c) || !ok || decision.category != Robots || decision.identity.Robot != nil || decision.state.Namespace == nil {
		respondPolicyError(c, authorization.ErrDenied)
		return RobotAccess{}, false
	}
	return RobotAccess{Operator: decision.operator, State: decision.state, Caller: decision.identity}, true
}

// prepareRobots authorizes a robot management route: a namespace role from the
// rule, or operator authority where the rule accepts it. Robots never pass.
func prepareRobots(c *gin.Context, decision *policyDecision, target Target, rule Rule, cred auth.ClusterCredential) bool {
	decision.namespace = c.Param("namespace")
	if cred.Robot != nil || len(validation.ValidateNamespaceName(decision.namespace, false)) != 0 {
		respondPolicyError(c, authorization.ErrDenied)
		return false
	}
	if target.Store == nil {
		respondPolicyError(c, authorization.ErrUnavailable)
		return false
	}
	var state authorization.NamespaceState
	var err error
	decision.operator = decision.operator && rule.Operator
	if decision.operator {
		state, err = target.Store.AuthorizeOperator(decision.namespace, cred.ImpersonateUser)
	} else {
		state, err = target.Store.Authorize(decision.namespace, cred.ImpersonateUser, cred.ImpersonateGroups, rule.AllowedRoles)
	}
	decision.state = state
	if err != nil {
		respondPolicyError(c, err)
		return false
	}
	delete(c.Keys, string(middleware.K8sClientKey))
	return true
}
