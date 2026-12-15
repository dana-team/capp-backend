// Package robots implements the robot token management API (backend-policy only).
//
// Endpoints (registered only when authorization.robots.enabled):
//
//	GET    /api/v1/clusters/:cluster/namespaces/:namespace/robots              — list, no tokens
//	POST   /api/v1/clusters/:cluster/namespaces/:namespace/robots              — create, token once
//	GET    /api/v1/clusters/:cluster/namespaces/:namespace/robots/:name        — get, no token
//	DELETE /api/v1/clusters/:cluster/namespaces/:namespace/robots/:name        — revoke
//	POST   /api/v1/clusters/:cluster/namespaces/:namespace/robots/:name/rotate — new token once, old one dead
//
// A robot is one Secret in the target's policy namespace on the origin cluster
// (authorization.RobotSecret). Create is that one write, so a partial failure
// cannot leave half a robot. Reads go to the API server rather than the robot
// cache, so a robot created through one replica is listed by every other replica
// at once. Who may call which route is decided by the policy chain
// (policy.Robots rules); a robot credential never reaches these handlers.
package robots

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/robottoken"
	api "github.com/dana-team/capp-backend/pkg/api/robots"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Error reasons in details.reason of a 409.
const (
	ReasonAlreadyExists = "ALREADY_EXISTS"
	ReasonLimitReached  = "ROBOT_LIMIT_REACHED"
	ReasonOrphaned      = "ROBOT_ORPHANED"
)

// Target is where one cluster's robots are stored.
type Target struct {
	// Client reaches the origin cluster with the backend's own identity. It
	// must never be installed on a request.
	Client          client.Client
	PolicyNamespace string
}

// Handler serves the robot routes.
type Handler struct {
	logger   *zap.Logger
	settings config.RobotsConfig
	targets  map[string]Target
	now      func() time.Time
}

// New returns a robot handler for the configured targets.
func New(logger *zap.Logger, settings config.RobotsConfig, targets map[string]Target) *Handler {
	return &Handler{logger: logger, settings: settings, targets: targets, now: time.Now}
}

// Name returns the handler's identifier.
func (h *Handler) Name() string { return "robots" }

// RegisterRoutes attaches the robot routes to the cluster router group.
func (h *Handler) RegisterRoutes(rg *gin.RouterGroup) {
	rg.GET("/namespaces/:namespace/robots", h.list)
	rg.POST("/namespaces/:namespace/robots", h.create)
	rg.GET("/namespaces/:namespace/robots/:name", h.get)
	rg.DELETE("/namespaces/:namespace/robots/:name", h.delete)
	rg.POST("/namespaces/:namespace/robots/:name/rotate", h.rotate)
}

// request is one authorized robot request.
type request struct {
	access    policy.RobotAccess
	target    Target
	cluster   string
	namespace string
}

func (h *Handler) prepare(c *gin.Context) (request, bool) {
	access, ok := policy.RequireRobotAccess(c)
	if !ok {
		return request{}, false
	}
	cluster := c.Param("cluster")
	target, ok := h.targets[cluster]
	if !ok || target.Client == nil {
		apierrors.Respond(c, &apierrors.APIError{Code: apierrors.CodeInternal, Status: http.StatusServiceUnavailable, Message: authorization.ErrUnavailable.Error()})
		return request{}, false
	}
	return request{access: access, target: target, cluster: cluster, namespace: c.Param("namespace")}, true
}

func (h *Handler) list(c *gin.Context) {
	req, ok := h.prepare(c)
	if !ok {
		return
	}
	robots, err := req.listRobots(c.Request.Context())
	if err != nil {
		respondStorageError(c, err, "")
		return
	}
	items := make([]api.Robot, 0, len(robots))
	for _, robot := range robots {
		items = append(items, h.response(req, robot))
	}
	c.JSON(http.StatusOK, api.RobotListResponse{Items: items, Total: len(items)})
}

func (h *Handler) get(c *gin.Context) {
	req, ok := h.prepare(c)
	if !ok {
		return
	}
	robot, _, err := req.read(c.Request.Context(), c.Param("name"))
	if err != nil {
		respondStorageError(c, err, c.Param("name"))
		return
	}
	c.JSON(http.StatusOK, h.response(req, robot))
}

func (h *Handler) create(c *gin.Context) {
	req, ok := h.prepare(c)
	if !ok {
		return
	}
	var body api.RobotRequest
	if err := c.ShouldBindJSON(&body); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest("invalid request body"))
		return
	}
	ttl, err := h.validate(body)
	if err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest(err.Error()))
		return
	}
	ctx := c.Request.Context()
	existing, err := req.listRobots(ctx)
	if err != nil {
		respondStorageError(c, err, "")
		return
	}
	// Counted from a list, so two creates at once may overshoot by one; the
	// limit is a guard against runaway automation, not a quota.
	if len(existing) >= h.settings.MaxPerNamespace {
		respondConflict(c, ReasonLimitReached, fmt.Sprintf("namespace already has %d robots, the maximum; delete one first", len(existing)))
		return
	}
	now := h.now().UTC()
	robot := authorization.Robot{
		Cluster: req.cluster, Namespace: req.namespace, NamespaceUID: string(req.access.State.Namespace.UID),
		Name: body.Name, Role: body.Role, CreatedBy: req.access.Caller.ImpersonateUser, Description: body.Description,
		ExpiresAt: now.Add(time.Duration(ttl) * 24 * time.Hour), TTLDays: ttl,
	}
	robot.ID = robottoken.ID(robot.Cluster, robot.Namespace, robot.Name)
	token, hash, err := robottoken.New(robot.ID)
	if err != nil {
		apierrors.Respond(c, apierrors.NewInternal(err))
		return
	}
	secret := authorization.RobotSecret(robot, req.target.PolicyNamespace, hash)
	// The ID is deterministic, so a second create of the same robot (a retry
	// after a lost response, or two creates in the same second) collides here.
	err = req.target.Client.Create(ctx, secret)
	h.audit(c, req, "create", robot, err)
	if err != nil {
		if k8serrors.IsAlreadyExists(err) {
			respondConflict(c, ReasonAlreadyExists, fmt.Sprintf("robot %q already exists; tokens cannot be shown again, rotate it to get a new one", body.Name))
			return
		}
		respondStorageError(c, err, body.Name)
		return
	}
	robot.CreatedAt = secret.CreationTimestamp.UTC()
	if robot.CreatedAt.IsZero() {
		robot.CreatedAt = now
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, api.RobotWithToken{Robot: h.response(req, robot), Token: token})
}

func (h *Handler) rotate(c *gin.Context) {
	req, ok := h.prepare(c)
	if !ok {
		return
	}
	var body api.RotateRequest
	if c.Request.ContentLength != 0 {
		if err := c.ShouldBindJSON(&body); err != nil {
			apierrors.Respond(c, apierrors.NewBadRequest("invalid request body"))
			return
		}
	}
	ctx := c.Request.Context()
	name := c.Param("name")
	robot, secret, err := req.read(ctx, name)
	if err != nil {
		respondStorageError(c, err, name)
		return
	}
	if robot.NamespaceUID != string(req.access.State.Namespace.UID) {
		respondConflict(c, ReasonOrphaned, fmt.Sprintf("robot %q belongs to a namespace that was deleted; delete the robot and create it again", name))
		return
	}
	ttl := h.rotateTTL(robot.TTLDays)
	if body.TTLDays != nil {
		if *body.TTLDays < 1 || *body.TTLDays > h.settings.MaxTTLDays {
			apierrors.Respond(c, apierrors.NewBadRequest(fmt.Sprintf("ttlDays must be between 1 and %d", h.settings.MaxTTLDays)))
			return
		}
		ttl = *body.TTLDays
	}
	token, hash, err := robottoken.New(robot.ID)
	if err != nil {
		apierrors.Respond(c, apierrors.NewInternal(err))
		return
	}
	robot.ExpiresAt, robot.TTLDays = h.now().UTC().Add(time.Duration(ttl)*24*time.Hour), ttl
	updated := authorization.RobotSecret(robot, req.target.PolicyNamespace, hash)
	secret.Annotations, secret.Data = updated.Annotations, updated.Data
	// Update carries the read resourceVersion: two rotates at once, or a rotate
	// racing a delete, answer 409 (or 404) instead of overwriting each other.
	err = req.target.Client.Update(ctx, secret)
	h.audit(c, req, "rotate", robot, err)
	if err != nil {
		respondStorageError(c, err, name)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, api.RobotWithToken{Robot: h.response(req, robot), Token: token})
}

func (h *Handler) delete(c *gin.Context) {
	req, ok := h.prepare(c)
	if !ok {
		return
	}
	name := c.Param("name")
	robot, secret, err := req.read(c.Request.Context(), name)
	if err != nil {
		respondStorageError(c, err, name)
		return
	}
	err = req.target.Client.Delete(c.Request.Context(), secret, client.Preconditions{UID: &secret.UID})
	h.audit(c, req, "delete", robot, err)
	if err != nil {
		respondStorageError(c, err, name)
		return
	}
	c.Status(http.StatusNoContent)
}

// validate checks a create body and returns the token lifetime in days.
func (h *Handler) validate(body api.RobotRequest) (int, error) {
	if errs := validation.IsDNS1123Label(body.Name); len(errs) != 0 {
		return 0, errors.New("name must be a DNS-1123 label (lowercase letters, digits and '-', at most 63 characters)")
	}
	if body.Role != api.RoleViewer && body.Role != api.RoleEditor {
		return 0, errors.New(`role must be "viewer" or "editor"`)
	}
	if utf8.RuneCountInString(body.Description) > api.MaxDescriptionLength || strings.ContainsFunc(body.Description, unicode.IsControl) {
		return 0, fmt.Errorf("description must be at most %d characters with no control characters", api.MaxDescriptionLength)
	}
	ttl := h.settings.DefaultTTLDays
	if body.TTLDays != nil {
		ttl = *body.TTLDays
	}
	if ttl < 1 || ttl > h.settings.MaxTTLDays {
		return 0, fmt.Errorf("ttlDays must be between 1 and %d", h.settings.MaxTTLDays)
	}
	return ttl, nil
}

// rotateTTL reuses a robot's stored lifetime, capped at the current maximum.
// Lowering maxTTLDays does not shorten existing tokens until their next rotate.
func (h *Handler) rotateTTL(stored int) int {
	switch {
	case stored < 1:
		return h.settings.DefaultTTLDays
	case stored > h.settings.MaxTTLDays:
		return h.settings.MaxTTLDays
	}
	return stored
}

// listRobots reads the namespace's robots from the API server.
func (r request) listRobots(ctx context.Context) ([]authorization.Robot, error) {
	var secrets corev1.SecretList
	if err := r.target.Client.List(ctx, &secrets, client.InNamespace(r.target.PolicyNamespace), client.MatchingLabelsSelector{Selector: authorization.RobotSelector()}); err != nil {
		return nil, err
	}
	robots := make([]authorization.Robot, 0, len(secrets.Items))
	for i := range secrets.Items {
		robot, _, ok := authorization.ParseRobot(&secrets.Items[i])
		if ok && robot.Cluster == r.cluster && robot.Namespace == r.namespace {
			robots = append(robots, robot)
		}
	}
	return robots, nil
}

// read gets one robot by name. A Secret that does not parse as exactly this
// robot is reported as not found.
func (r request) read(ctx context.Context, name string) (authorization.Robot, *corev1.Secret, error) {
	if len(validation.IsDNS1123Label(name)) != 0 {
		return authorization.Robot{}, nil, errNotFound
	}
	id := robottoken.ID(r.cluster, r.namespace, name)
	secret := &corev1.Secret{}
	if err := r.target.Client.Get(ctx, client.ObjectKey{Namespace: r.target.PolicyNamespace, Name: authorization.RobotSecretName(id)}, secret); err != nil {
		return authorization.Robot{}, nil, err
	}
	robot, _, ok := authorization.ParseRobot(secret)
	if !ok || robot.Cluster != r.cluster || robot.Namespace != r.namespace || robot.Name != name {
		return authorization.Robot{}, nil, errNotFound
	}
	return robot, secret, nil
}

func (h *Handler) response(req request, robot authorization.Robot) api.Robot {
	return api.Robot{
		Name: robot.Name, Namespace: robot.Namespace, Cluster: robot.Cluster, Role: robot.Role,
		CreatedBy: robot.CreatedBy, Description: robot.Description,
		CreatedAt: robot.CreatedAt.UTC().Format(time.RFC3339), ExpiresAt: robot.ExpiresAt.UTC().Format(time.RFC3339),
		Expired:  robot.Expired(h.now()),
		Orphaned: robot.NamespaceUID != string(req.access.State.Namespace.UID),
	}
}

// audit records a robot mutation. It never logs the token or its hash.
func (h *Handler) audit(c *gin.Context, req request, action string, robot authorization.Robot, err error) {
	outcome := "succeeded"
	if err != nil {
		outcome = "failed"
	}
	h.logger.Info("robot mutation",
		zap.String("action", action), zap.String("outcome", outcome),
		zap.String("caller", req.access.Caller.ImpersonateUser), zap.String("authProvider", req.access.Caller.AuthProvider),
		zap.Bool("operator", req.access.Operator),
		zap.String("cluster", req.cluster), zap.String("namespace", req.namespace),
		zap.String("robot", robot.Name), zap.String("robotID", robottoken.ID(req.cluster, req.namespace, robot.Name)),
		zap.String("role", robot.Role), zap.Time("expiresAt", robot.ExpiresAt),
		zap.String("route", c.FullPath()),
	)
}

var errNotFound = errors.New("robot not found")

func respondConflict(c *gin.Context, reason, message string) {
	apierrors.Respond(c, &apierrors.APIError{Code: apierrors.CodeConflict, Status: http.StatusConflict, Message: message, Details: map[string]any{"reason": reason}})
}

// respondStorageError maps an origin-cluster error. The origin answers with the
// backend's identity, so its 401/403 is a deployment problem (missing RBAC),
// not the caller's, and is reported as an internal error.
func respondStorageError(c *gin.Context, err error, name string) {
	switch {
	case errors.Is(err, errNotFound) || k8serrors.IsNotFound(err):
		apierrors.Respond(c, apierrors.NewNotFound("robot", name))
	case k8serrors.IsConflict(err):
		respondConflict(c, "CONFLICT", fmt.Sprintf("robot %q was changed or deleted concurrently; read it again and retry", name))
	default:
		apierrors.Respond(c, apierrors.NewInternal(err))
	}
}
