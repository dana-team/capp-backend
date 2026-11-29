package namespaced

import (
	"errors"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/middleware"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/dana-team/capp-backend/internal/resources/utils"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// ListAll lists resources using the active authorization mode. Backend policy
// collects only permitted namespaces; Kubernetes-mode mode retains the caller's client.
// It writes an error response and returns false if the collection fails.
func ListAll(c *gin.Context, list client.ObjectList, options ...client.ListOption) bool {
	if policy.Enabled(c) {
		return policy.ListAggregate(c, list, options...)
	}
	k8sClient := ExtractClient(c)
	if k8sClient == nil {
		return false
	}
	if err := k8sClient.List(c.Request.Context(), list, options...); err != nil {
		apierrors.Respond(c, err)
		return false
	}
	return true
}

// ClusterReader returns the caller's client for reads across namespaces, or
// nil in backend-policy mode, where such reads go through ListAll only.
func ClusterReader(c *gin.Context) client.Client {
	if policy.Enabled(c) {
		return nil
	}
	value, _ := c.Get(string(middleware.K8sClientKey))
	k8sClient, _ := value.(client.Client)
	return k8sClient
}

// ListAllTogether fills several lists at the same time, using the active
// authorization mode like ListAll. A handler that needs more than one kind
// would otherwise pay one pass over every namespace for each. It writes one
// error response and returns false if any list fails.
func ListAllTogether(c *gin.Context, lists ...client.ObjectList) bool {
	if policy.Enabled(c) {
		return policy.ListAggregates(c, lists...)
	}
	k8sClient := ExtractClient(c)
	if k8sClient == nil {
		return false
	}
	group, ctx := errgroup.WithContext(c.Request.Context())
	for _, list := range lists {
		group.Go(func() error { return k8sClient.List(ctx, list) })
	}
	if err := group.Wait(); err != nil {
		apierrors.Respond(c, err)
		return false
	}
	return true
}

// ExtractClient retrieves the scoped K8s client from the Gin context.
// Backend-policy requests must carry a matching operation/target decision.
// It responds with an internal error and returns nil if the client is absent
// (which indicates a middleware configuration error).
func ExtractClient(c *gin.Context) client.Client {
	if !policy.RequireExecution(c) {
		return nil
	}
	val, exists := c.Get(string(middleware.K8sClientKey))
	if !exists {
		apierrors.Respond(c, apierrors.NewInternal(utils.ErrContextMissing("K8sClientKey")))
		return nil
	}
	k, ok := val.(client.Client)
	if !ok {
		apierrors.Respond(c, apierrors.NewInternal(
			errors.New("K8sClientKey has unexpected type in context"),
		))
		return nil
	}
	return k
}
