package capps

import (
	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/resources/namespaced"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/gin-gonic/gin"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// listMetrics handles GET .../namespaces/:namespace/capps/:name/metrics.
func (h *Handler) listMetrics(c *gin.Context) { h.metrics.List(c, authorizeCapp) }

// queryMetric handles GET .../namespaces/:namespace/capps/:name/metrics/:metric.
func (h *Handler) queryMetric(c *gin.Context) { h.metrics.Query(c, authorizeCapp) }

// authorizeCapp is the metrics.Authorizer for Capps.
func authorizeCapp(c *gin.Context) bool {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return false
	}
	name := c.Param("name")
	var capp cappv1alpha1.Capp
	if err := k8sClient.Get(c.Request.Context(), client.ObjectKey{Namespace: c.Param("namespace"), Name: name}, &capp); err != nil {
		if k8serrors.IsNotFound(err) {
			apierrors.Respond(c, apierrors.NewNotFound("Capp", name))
			return false
		}
		apierrors.Respond(c, err)
		return false
	}
	return true
}
