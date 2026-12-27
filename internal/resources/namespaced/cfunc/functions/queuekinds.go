package functions

import (
	"net/http"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/middleware/policy"
	"github.com/gin-gonic/gin"
)

// queueKinds handles GET /api/v1/clusters/:cluster/cfunc/queuekinds
//
// It lists the broker types the configuration enables on the cluster, so a
// client knows whether to offer queue triggers. In backend-policy mode it
// follows GET /clusters/:cluster: a caller with no role on the cluster is told
// that the cluster does not exist.
func (h *Handler) queueKinds(c *gin.Context) {
	cluster := c.Param("cluster")
	if policy.Enabled(c) {
		states, operator, ok := policy.RequireDiscovery(c, cluster)
		if !ok {
			return
		}
		if !operator && len(states) == 0 {
			apierrors.Respond(c, apierrors.NewClusterNotFound(cluster))
			return
		}
	}

	items := append([]string{}, h.kinds[cluster]...)
	c.JSON(http.StatusOK, QueueKindListResponse{Items: items, Total: len(items)})
}
