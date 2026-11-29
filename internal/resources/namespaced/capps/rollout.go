package capps

import (
	"fmt"
	"net/http"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/resources/namespaced"
	"github.com/dana-team/capp-backend/pkg/k8s"
	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/gin-gonic/gin"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	rolloutActionPromote = "promote"
	rolloutActionAbort   = "abort"
	rolloutActionRetry   = "retry"
)

// rolloutAction handles POST /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/rollout
// It sets the rollout annotation, which the operator consumes asynchronously,
// so a success means the action was submitted rather than applied.
func (h *Handler) rolloutAction(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	namespace := c.Param("namespace")
	name := c.Param("name")
	ctx := c.Request.Context()

	var req RolloutActionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		apierrors.Respond(c, apierrors.NewBadRequest(fmt.Sprintf("invalid request body: %s", err)))
		return
	}

	var capp cappv1alpha1.Capp
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &capp); err != nil {
		if k8serrors.IsNotFound(err) {
			apierrors.Respond(c, apierrors.NewNotFound("Capp", name))
			return
		}
		apierrors.Respond(c, err)
		return
	}

	if err := validateRolloutAction(&capp, req.Action, req.Revision); err != nil {
		apierrors.Respond(c, err)
		return
	}

	// The optimistic lock makes the checks above hold for the version being
	// written.
	patched := capp.DeepCopy()
	if patched.Annotations == nil {
		patched.Annotations = map[string]string{}
	}
	patched.Annotations[k8s.AnnotationRollout] = req.Action + ":" + req.Revision
	patch := client.MergeFromWithOptions(&capp, client.MergeFromWithOptimisticLock{})
	if err := k8sClient.Patch(ctx, patched, patch); err != nil {
		apierrors.Respond(c, err)
		return
	}

	c.JSON(http.StatusAccepted, FromK8s(patched, h.sizes))
}

// removeRolloutStrategy handles DELETE /api/v1/clusters/:cluster/namespaces/:namespace/capps/:name/rollout/strategy
// The operator then promotes a Ready candidate that is rolling out, and
// otherwise pins traffic to the stable revision.
func (h *Handler) removeRolloutStrategy(c *gin.Context) {
	k8sClient := namespaced.ExtractClient(c)
	if k8sClient == nil {
		return
	}
	namespace := c.Param("namespace")
	name := c.Param("name")
	ctx := c.Request.Context()

	var existing cappv1alpha1.Capp
	if err := k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, &existing); err != nil {
		if k8serrors.IsNotFound(err) {
			apierrors.Respond(c, apierrors.NewNotFound("Capp", name))
			return
		}
		apierrors.Respond(c, err)
		return
	}

	// Drift is resolved before the short circuit below: a strategy removed
	// with kubectl is drift, and onDrift=revert must still apply to it.
	write := h.tracker.Begin(c, cappRef(c))
	reverted, ok := write.ResolveDrift(c, &existing)
	if !ok {
		return
	}

	if existing.Spec.RouteSpec.RolloutStrategy == nil && !reverted {
		// The live Capp already is what was asked for. Recording it settles a
		// drift the caller accepted; an unchanged record is not written again.
		resp := FromK8s(&existing, h.sizes)
		resp.Warnings = append(resp.Warnings, write.Save(c, k8sClient, &existing)...)
		c.JSON(http.StatusOK, resp)
		return
	}

	updated := existing.DeepCopy()
	updated.Spec.RouteSpec.RolloutStrategy = nil
	if err := k8sClient.Update(ctx, updated); err != nil {
		apierrors.Respond(c, err)
		return
	}

	resp := FromK8s(updated, h.sizes)
	resp.Warnings = append(resp.Warnings, write.Save(c, k8sClient, updated)...)
	c.JSON(http.StatusOK, resp)
}

// validateRolloutAction rejects actions the Capp's status already shows the
// operator would refuse, because the operator reports a refusal only as a
// Warning event. The phase rules mirror isActive and retryable in the
// operator's internal/kinds/capp/rollout/rollout.go. Whether the candidate is
// Ready is not visible here, so the operator still decides that for promote.
func validateRolloutAction(capp *cappv1alpha1.Capp, action, revision string) error {
	if capp.Spec.RouteSpec.RolloutStrategy == nil {
		return apierrors.NewConflict(fmt.Sprintf("Capp %q has no rollout strategy", capp.Name))
	}
	status := capp.Status.Rollout
	if status == nil || status.CandidateRevision == "" {
		return apierrors.NewConflict(fmt.Sprintf("Capp %q has no candidate revision", capp.Name))
	}
	if pending, ok := capp.Annotations[k8s.AnnotationRollout]; ok {
		return apierrors.NewConflict(fmt.Sprintf("rollout action %q is still pending", pending))
	}
	if revision != status.CandidateRevision {
		return apierrors.NewConflict(fmt.Sprintf("revision %q is not the current candidate %q", revision, status.CandidateRevision))
	}

	var allowed bool
	switch action {
	case rolloutActionPromote, rolloutActionAbort:
		switch status.Phase {
		case cappv1alpha1.RolloutPhaseProgressing, cappv1alpha1.RolloutPhaseHolding,
			cappv1alpha1.RolloutPhasePromoting, cappv1alpha1.RolloutPhaseFailed:
			allowed = true
		}
	case rolloutActionRetry:
		switch status.Phase {
		case cappv1alpha1.RolloutPhaseFailed, cappv1alpha1.RolloutPhaseRolledBack, cappv1alpha1.RolloutPhaseAborted:
			allowed = true
		case cappv1alpha1.RolloutPhaseHolding:
			allowed = status.HeldPercent != nil
		}
	}
	if !allowed {
		return apierrors.NewConflict(fmt.Sprintf("cannot %s a rollout in phase %q", action, status.Phase))
	}
	return nil
}
