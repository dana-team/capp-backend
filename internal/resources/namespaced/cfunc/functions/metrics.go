package functions

import (
	"github.com/dana-team/capp-backend/internal/resources/namespaced"
	"github.com/gin-gonic/gin"
)

// listMetrics handles GET .../namespaces/:namespace/cfunc/functions/:name/metrics.
func (h *Handler) listMetrics(c *gin.Context) { h.metrics.List(c, h.authorizeFunction) }

// queryMetric handles GET .../namespaces/:namespace/cfunc/functions/:name/metrics/:metric.
func (h *Handler) queryMetric(c *gin.Context) { h.metrics.Query(c, h.authorizeFunction) }

// authorizeFunction is the metrics.Authorizer for functions.
func (h *Handler) authorizeFunction(c *gin.Context) bool {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return false
	}
	_, ok := h.function(c, k8sClient)
	return ok
}
