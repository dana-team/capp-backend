package server

import (
	"net/http"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/dana-team/capp-backend/internal/middleware"
	api "github.com/dana-team/capp-backend/pkg/api/auth"
	"github.com/gin-gonic/gin"
)

// whoamiHandler handles GET /api/v1/auth/whoami. It reports the identity the
// authentication chain verified for this request. Passthrough has no
// verified username (Kubernetes mode) or no identity shared across targets
// (backend-policy mode), so it answers 501 there.
func whoamiHandler(c *gin.Context) {
	value, _ := c.Get(string(middleware.CredentialKey))
	cred, _ := value.(auth.ClusterCredential)
	if cred.ImpersonateUser == "" {
		apierrors.Respond(c, apierrors.NewNotSupported("whoami"))
		return
	}
	groups := cred.ImpersonateGroups
	if groups == nil {
		groups = []string{}
	}
	c.JSON(http.StatusOK, api.WhoAmIResponse{Username: cred.ImpersonateUser, Groups: groups, AuthProvider: cred.AuthProvider})
}
