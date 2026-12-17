// Package server wires together the Gin HTTP engine, middleware stack, and
// resource handler registry into a runnable HTTP server.
package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	cappapi "github.com/dana-team/capp-backend/api"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources"
	"github.com/dana-team/capp-backend/internal/resources/cluster/namespaces"
	imagebuildhandler "github.com/dana-team/capp-backend/internal/resources/namespaced/imagebuilds"
	"github.com/dana-team/capp-backend/internal/resources/namespaced/robots"
	"github.com/dana-team/capp-backend/internal/resources/tracking"
	"github.com/dana-team/capp-backend/internal/server/ui"
	cfuncapi "github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/dana-team/capp-backend/pkg/clientversion"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"go.uber.org/zap"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Server wraps the http.Server and exposes a clean Start/Stop API.
type Server struct {
	httpServer    *http.Server
	logger        *zap.Logger
	authorization *authorizationRuntime
	authManager   auth.AuthManager
}

// Option configures optional parts of the server.
type Option func(*serverOptions)

type serverOptions struct {
	tracker *tracking.Tracker
}

// WithTracker records the desired state of namespaces and reports their drift.
func WithTracker(tracker *tracking.Tracker) Option {
	return func(o *serverOptions) { o.tracker = tracker }
}

// New builds the Gin engine and starts authorization observation when enabled.
// Namespace handlers are assembled here; registry supplies the other resources.
// Call Stop to release workers, even when Start has not been called.
// version is the backend build version; it is compared with the version of each
// known client (see middleware.ClientVersion).
// A nil authMgr constructs the configured provider using the authorization
// runtime's clients. Use StartAuthCleanup for providers with background cleanup.
func New(
	cfg *config.Config,
	version string,
	authMgr auth.AuthManager,
	clusterMgr cluster.ClusterManager,
	registry *resources.Registry,
	logger *zap.Logger,
	opts ...Option,
) (*Server, error) {
	var options serverOptions
	for _, opt := range opts {
		opt(&options)
	}
	return newServer(cfg, version, authMgr, clusterMgr, registry, logger, options, rest.InClusterConfig)
}

func webhookCluster(mgr cluster.ClusterManager, targets map[string]policy.Target) gin.HandlerFunc {
	return func(c *gin.Context) {
		name, namespace := c.Param("cluster"), c.Param("namespace")
		cc, err := mgr.Get(name)
		if err != nil {
			_ = c.Error(fmt.Errorf("webhook cluster lookup: %w", err))
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if !cc.IsHealthy() {
			_ = c.Error(fmt.Errorf("webhook cluster %q is unhealthy", name))
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if !mgr.IsNamespaceAllowed(cc, namespace) {
			_ = c.Error(fmt.Errorf("webhook namespace %q is not allowed in cluster %q", namespace, name))
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		var k8sClient client.Client
		if targets == nil {
			k8sClient, err = mgr.ClientFor(cc, auth.ClusterCredential{})
		} else if target, ok := targets[name]; ok {
			k8sClient = target.ExecutionClient
		}
		if err != nil || k8sClient == nil {
			if err == nil {
				err = errors.New("webhook target unavailable")
			}
			_ = c.Error(fmt.Errorf("webhook client: %w", err))
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		c.Set(string(middleware.K8sClientKey), k8sClient)
		c.Next()
	}
}

func newServer(
	cfg *config.Config,
	version string,
	authMgr auth.AuthManager,
	clusterMgr cluster.ClusterManager,
	registry *resources.Registry,
	logger *zap.Logger,
	options serverOptions,
	originConfig func() (*rest.Config, error),
) (*Server, error) {
	var authorization *authorizationRuntime
	var rules *policy.Routes
	if cfg.Authorization.Mode == config.AuthorizationModeBackendPolicy {
		metricsPath := ""
		if cfg.Metrics.Enabled {
			metricsPath = cfg.Metrics.Path
		}
		var err error
		rules, err = policy.NewRoutes(metricsPath)
		if err != nil {
			return nil, err
		}
		origin, err := originConfig()
		if err != nil {
			return nil, fmt.Errorf("origin policy configuration: %w", err)
		}
		authorization, err = newAuthorization(cfg, clusterMgr, origin)
		if err != nil {
			return nil, err
		}
	}
	if authMgr == nil {
		var reviewers map[string]auth.TokenReviewer
		if authorization != nil {
			reviewers = authorization.reviewers
		}
		var err error
		authMgr, err = auth.New(cfg, auth.Dependencies{TargetReviewers: reviewers})
		if err != nil {
			if authorization != nil {
				for _, reconciler := range authorization.reconcilers {
					reconciler.Close()
				}
			}
			return nil, err
		}
	}

	// In production, suppress Gin's default debug output — our logging
	// middleware handles structured request logging.
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()

	// ── Global middleware (applied to every route) ────────────────────────────
	engine.Use(middleware.Recovery(logger))
	engine.Use(middleware.RequestID())
	engine.Use(middleware.Logging(logger))
	engine.Use(middleware.Metrics())
	engine.Use(middleware.CORS(cfg.Server.CORSAllowedOrigins))
	engine.Use(middleware.ClientVersion(version, clientversion.Known, logger))

	if cfg.Auth.RateLimit.Enabled {
		engine.Use(middleware.RateLimit(
			cfg.Auth.RateLimit.RequestsPerSecond,
			cfg.Auth.RateLimit.Burst,
			cfg.Auth.RateLimit.MaxIPTracked,
		))
	}

	if authorization != nil {
		var opts []policy.Option
		if authorization.robots != nil {
			opts = append(opts, policy.WithRobots(authorization.robots))
		}
		engine.Use(policy.New(authMgr, cfg.Auth.Mode, clusterMgr, rules, authorization.targets, logger, opts...))
	}

	// ── Observability endpoints (no auth required) ────────────────────────────
	engine.GET("/healthz", healthz)
	engine.GET("/readyz", readyz(clusterMgr, authorization))

	if cfg.Metrics.Enabled {
		engine.GET(cfg.Metrics.Path, gin.WrapH(promhttp.Handler()))
	}

	// ── API documentation (no auth required) ─────────────────────────────────
	// All three endpoints are served from assets embedded in the binary so
	// that the docs work in disconnected / air-gapped environments.
	engine.GET("/docs", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", ui.DocsHTML)
	})
	engine.GET("/ui/scalar.js", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/javascript; charset=utf-8", ui.ScalarJS)
	})
	engine.GET("/openapi.yaml", func(c *gin.Context) {
		c.Data(http.StatusOK, "application/yaml; charset=utf-8", cappapi.Spec)
	})

	// ── Capp size definitions (no auth required) ────────────────────────────
	engine.GET("/api/v1/sizes", cappSizes(cfg.Sizes))

	// ── cfunc flavor and size names (no auth required) ──────────────────────
	if cfg.Resources.Cfunc.Enabled {
		engine.GET("/api/v1/cfunc/flavors", cfuncFlavors(cfg.Resources.Cfunc))
		engine.GET("/api/v1/cfunc/sizes", cfuncSizes(cfg.Resources.Cfunc))
	}

	// ── Auth endpoints ────────────────────────────────────────────────────────
	authGroup := engine.Group("/api/v1/auth")
	registerAuthRoutes(authGroup, authMgr, cfg.Auth.Mode)
	// Backend-policy mode authenticates through the global chain instead.
	if authorization == nil {
		authGroup.GET("/whoami", middleware.Auth(authMgr), whoamiHandler)
	} else {
		authGroup.GET("/whoami", whoamiHandler)
	}

	// ── Cluster endpoints (listing only — no cluster middleware needed) ────────
	clusterListGroup := engine.Group("/api/v1/clusters")
	if authorization == nil {
		clusterListGroup.Use(middleware.Auth(authMgr))
	}
	clusterListGroup.GET("", listClusters(clusterMgr))
	clusterListGroup.GET("/:cluster", getCluster(clusterMgr))

	// ── Resource endpoints ───────────────────────────────────────────────────
	// All resource routes live under /api/v1/clusters/:cluster and require
	// both authentication and cluster resolution. Kubernetes mode uses the group
	// middleware below; backend-policy mode uses the global policy chain.
	resourceGroup := engine.Group("/api/v1/clusters/:cluster")
	if authorization == nil {
		resourceGroup.Use(middleware.Auth(authMgr))
		resourceGroup.Use(middleware.Cluster(clusterMgr))
	}
	if cfg.Resources.Imagebuilds.Enabled {
		webhookGroup := engine.Group("/api/v1/clusters/:cluster")
		var targets map[string]policy.Target
		if authorization != nil {
			targets = authorization.targets
		}
		webhookGroup.Use(webhookCluster(clusterMgr, targets))
		imagebuildhandler.New().RegisterWebhookRoute(webhookGroup)
	}
	if cfg.Resources.Namespaces.Enabled {
		if authorization != nil {
			registry.Register(namespaces.NewWithAdministration(logger, authorization.administration).WithTracker(options.tracker))
		} else {
			registry.Register(namespaces.New(logger).WithTracker(options.tracker))
		}
	}
	if authorization != nil && authorization.robots != nil {
		registry.Register(robots.New(logger, cfg.Authorization.Robots, authorization.robotTargets))
	}
	registry.Mount(resourceGroup)

	if authorization != nil {
		authorization.start(logger)
	}

	return &Server{
		httpServer: &http.Server{
			Addr:         fmt.Sprintf(":%d", cfg.Server.Port),
			Handler:      engine,
			ReadTimeout:  time.Duration(cfg.Server.ReadTimeoutSeconds) * time.Second,
			WriteTimeout: time.Duration(cfg.Server.WriteTimeoutSeconds) * time.Second,
			IdleTimeout:  time.Duration(cfg.Server.IdleTimeoutSeconds) * time.Second,
		},
		logger:        logger,
		authorization: authorization,
		authManager:   authMgr,
	}, nil
}

// StartAuthCleanup runs optional provider maintenance until ctx is cancelled.
// The caller owns its lifetime alongside the cluster health checks.
func (s *Server) StartAuthCleanup(ctx context.Context) {
	if cleanup, ok := s.authManager.(interface{ StartCleanup(context.Context) }); ok {
		cleanup.StartCleanup(ctx)
	}
}

// Start begins listening for HTTP requests. It blocks until the server is
// stopped by a call to Stop or until a listener error occurs.
// http.ErrServerClosed is suppressed (it is the expected error on graceful shutdown).
func (s *Server) Start() error {
	s.logger.Info("starting HTTP server", zap.String("addr", s.httpServer.Addr))
	if err := s.httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		if s.authorization != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			err = errors.Join(err, s.authorization.stop(ctx))
		}
		return fmt.Errorf("server: listen: %w", err)
	}
	return nil
}

// Stop gracefully drains in-flight requests and shuts down the listener.
// The provided context controls the maximum drain timeout.
func (s *Server) Stop(ctx context.Context) error {
	s.logger.Info("shutting down HTTP server")
	err := s.httpServer.Shutdown(ctx)
	if s.authorization != nil {
		err = errors.Join(err, s.authorization.stop(ctx))
	}
	return err
}

// ── Built-in handlers ─────────────────────────────────────────────────────────

// healthz is the liveness probe. Always returns 200 if the process is alive.
func healthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// readyz requires a healthy target and, in backend-policy mode, completed
// initial observations on that same target. Transient watch failures do not
// discard previously synchronized state.
func readyz(clusterMgr cluster.ClusterManager, authorization *authorizationRuntime) gin.HandlerFunc {
	return func(c *gin.Context) {
		var ready bool
		var reason string
		if authorization != nil {
			ready = authorization.ready(clusterMgr)
			reason = "no healthy synchronized clusters available"
		} else {
			ready = clusterMgr.IsAnyHealthy()
			reason = "no healthy clusters available"
		}
		if ready {
			c.JSON(http.StatusOK, gin.H{"status": "ready"})
			return
		}
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"status": "not ready",
			"reason": reason,
		})
	}
}

// cfuncFlavors returns the configured flavor names. The images behind
// them are deliberately left out.
func cfuncFlavors(cfg config.CfuncConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		names := cfg.FlavorNames()
		c.JSON(http.StatusOK, cfuncapi.FlavorListResponse{Items: names, Total: len(names)})
	}
}

// cfuncSizes returns the configured size names without their resources.
func cfuncSizes(cfg config.CfuncConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		names := cfg.SizeNames()
		c.JSON(http.StatusOK, cfuncapi.SizeListResponse{Items: names, Total: len(names)})
	}
}

// cappSizes returns the configured t-shirt size definitions.
func cappSizes(sizes config.CappSizes) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, sizes)
	}
}
