package server

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/authorization"
	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/config"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources/cluster/namespaces"
	"github.com/dana-team/capp-backend/internal/resources/namespaced/robots"
	"github.com/dana-team/capp-backend/pkg/k8s"
	"github.com/go-logr/zapr"
	"go.uber.org/zap"
	"k8s.io/client-go/rest"
	"k8s.io/klog/v2"
)

// authorizationRuntime owns observation independently of HTTP request lifetimes.
// Server.Stop cancels observation after HTTP shutdown returns, then waits within
// the remaining deadline.
type authorizationRuntime struct {
	reviewers      map[string]auth.TokenReviewer
	targets        map[string]policy.Target
	administration map[string]*namespaces.Administration
	workers        []func(context.Context) error
	cancel         context.CancelFunc
	done           chan struct{}
	reconcilers    []*authorization.Reconciler
	// robots is nil unless authorization.robots.enabled. One store watches the
	// robot Secrets of every policy namespace; each replica runs its own.
	robots *authorization.RobotStore
	// robotTargets stores each cluster's robots through the origin system client.
	robotTargets map[string]robots.Target
}

func newAuthorization(cfg *config.Config, mgr cluster.ClusterManager, originConfig *rest.Config) (_ *authorizationRuntime, err error) {
	scheme, err := k8s.BuildScheme()
	if err != nil {
		return nil, err
	}
	origin, err := cluster.NewSystemClients(&cluster.ClusterClient{RestConfig: originConfig, Scheme: scheme})
	if err != nil {
		return nil, fmt.Errorf("origin policy client: %w", err)
	}
	a := &authorizationRuntime{
		reviewers:      make(map[string]auth.TokenReviewer),
		targets:        make(map[string]policy.Target),
		administration: make(map[string]*namespaces.Administration),
	}
	// Queue construction starts client-go background work even before Run.
	defer func() {
		if err != nil {
			for _, reconciler := range a.reconcilers {
				reconciler.Close()
			}
		}
	}()
	policyNamespaces := make([]string, 0, len(cfg.Clusters))
	for _, target := range cfg.Clusters {
		policyNamespaces = append(policyNamespaces, target.Authorization.PolicyNamespace)
	}
	for _, target := range cfg.Clusters {
		cc, err := mgr.Get(target.Name)
		if err != nil {
			return nil, err
		}
		system, err := cluster.NewSystemClients(cc)
		if err != nil {
			return nil, fmt.Errorf("cluster %q system clients: %w", target.Name, err)
		}
		a.reviewers[target.Name] = auth.TokenReviewer{Client: system.Reviewer, Authority: cc.RestConfig.Host}
		protected := slices.Clone(target.Authorization.ProtectedNamespaces)
		for _, namespace := range policyNamespaces {
			if !slices.Contains(protected, namespace) {
				protected = append(protected, namespace)
			}
		}
		opts := authorization.StoreOptions{
			ClusterName:                   target.Name,
			PolicyNamespace:               target.Authorization.PolicyNamespace,
			ProtectedNamespaces:           protected,
			RestrictedBindingNamePrefixes: cfg.Authorization.RestrictedBindingNamePrefixes,
		}
		store, err := authorization.NewStore(system.Kubernetes, origin.Kubernetes, opts)
		if err != nil {
			return nil, fmt.Errorf("cluster %q observation: %w", target.Name, err)
		}
		reconciler, err := authorization.NewReconciler(system.Kubernetes, origin.Kubernetes, store)
		if err != nil {
			return nil, err
		}
		a.reconcilers = append(a.reconcilers, reconciler)
		administration, err := namespaces.NewAdministration(system.Resources, origin.Resources, target.Name, opts.PolicyNamespace, opts.ProtectedNamespaces, opts.RestrictedBindingNamePrefixes)
		if err != nil {
			return nil, err
		}
		a.administration[target.Name] = administration
		a.targets[target.Name] = policy.Target{Store: store, ExecutionClient: system.Resources, Pods: system.Kubernetes, OperatorUsers: target.Authorization.OperatorUsers, OperatorGroups: target.Authorization.OperatorGroups}
		a.workers = append(a.workers, store.Run, reconciler.Run)
	}
	if cfg.Authorization.Robots.Enabled {
		policyNamespaceOf := make(map[string]string, len(cfg.Clusters))
		for _, target := range cfg.Clusters {
			policyNamespaceOf[target.Name] = target.Authorization.PolicyNamespace
		}
		a.robots, err = authorization.NewRobotStore(origin.Kubernetes, policyNamespaceOf)
		if err != nil {
			return nil, fmt.Errorf("robot observation: %w", err)
		}
		a.workers = append(a.workers, a.robots.Run)
		a.robotTargets = make(map[string]robots.Target, len(cfg.Clusters))
		for _, administration := range a.administration {
			administration.EnableRobotCleanup()
		}
		for _, target := range cfg.Clusters {
			a.robotTargets[target.Name] = robots.Target{Client: origin.Resources, PolicyNamespace: target.Authorization.PolicyNamespace}
		}
	}
	return a, nil
}

func (a *authorizationRuntime) start(logger *zap.Logger) {
	ctx, cancel := context.WithCancel(context.Background())
	ctx = klog.NewContext(ctx, zapr.NewLogger(logger))
	a.cancel, a.done = cancel, make(chan struct{})
	var workers sync.WaitGroup
	for _, run := range a.workers {
		workers.Go(func() {
			if err := run(ctx); err != nil {
				logger.Error("authorization worker stopped")
				cancel()
			}
		})
	}
	workers.Go(func() { a.observeHealth(ctx, logger) })
	go func() { workers.Wait(); close(a.done) }()
}

func (a *authorizationRuntime) stop(ctx context.Context) error {
	a.cancel()
	select {
	case <-a.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (a *authorizationRuntime) ready(mgr cluster.ClusterManager) bool {
	// Robots enabled but never synchronized (for example enabled through
	// CAPP_AUTHORIZATION_ROBOTS_ENABLED without the chart's Secrets rule) keep
	// the replica unready instead of answering every robot call with 503. Once
	// synchronized it stays ready while a watch fails, so a robot watch problem
	// never takes user traffic down.
	if a.robots != nil && !a.robots.Synced() {
		return false
	}
	for _, meta := range mgr.List() {
		if target, ok := a.targets[meta.Name]; ok && meta.Healthy && target.Store.Health().Synced {
			return true
		}
	}
	return false
}

func (a *authorizationRuntime) observeHealth(ctx context.Context, logger *zap.Logger) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	previous := make(map[string][]string)
	var previousRobots []string
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if a.robots != nil {
				_, degraded := a.robots.Health()
				if !slices.Equal(previousRobots, degraded) {
					if len(degraded) != 0 {
						logger.Warn("robot observation degraded", zap.Strings("policyNamespaces", degraded))
					} else {
						logger.Info("robot observation recovered")
					}
					previousRobots = degraded
				}
			}
			for name, target := range a.targets {
				degraded := target.Store.Health().Degraded
				if slices.Equal(previous[name], degraded) {
					continue
				}
				if len(degraded) != 0 {
					logger.Warn("authorization observation degraded", zap.String("cluster", name), zap.Strings("collections", degraded))
				} else {
					logger.Info("authorization observation recovered", zap.String("cluster", name))
				}
				previous[name] = degraded
			}
		}
	}
}
