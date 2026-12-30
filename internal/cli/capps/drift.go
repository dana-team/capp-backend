package capps

import (
	"context"
	"fmt"

	"github.com/dana-team/capp-backend/internal/cli/driftcmd"
	apitypes "github.com/dana-team/capp-backend/pkg/api/capps"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	"github.com/spf13/cobra"
)

const kindCapp = "Capp"

// acceptQuery returns the query of a request that keeps live changes. A revert
// has no query: it is made before the request, see revertDrift.
func acceptQuery(onDrift string) string {
	if onDrift == drift.OnDriftAccept {
		return driftcmd.Query(onDrift)
	}
	return ""
}

// revertDrift reverts current when it has drifted and reads it again. An update
// is seeded from the live Capp, so it must not be read before the revert.
func (h *handler) revertDrift(ctx context.Context, path string, current *apitypes.CappResponse) error {
	if current.Drift == nil || current.Drift.State != drift.StateChanged {
		return nil
	}
	if err := driftcmd.Post(ctx, h.state.Client, path, drift.OnDriftRevert, current.Drift); err != nil {
		return fmt.Errorf("reverting drift: %w", err)
	}
	*current = apitypes.CappResponse{}
	if err := h.state.Client.Get(ctx, path, current); err != nil {
		return fmt.Errorf("fetching reverted state: %w", err)
	}
	return nil
}

func driftState(c apitypes.CappResponse) string { return driftcmd.State(c.Drift) }

// RegisterDriftCommand attaches `drift revert capps` and `drift accept capps`.
func (h *handler) RegisterDriftCommand(revert, accept *cobra.Command) {
	driftcmd.Register(revert, accept, driftcmd.Resource{
		State: h.state, Kind: kindCapp, Collection: h.Name(), Aliases: h.Aliases(), Complete: h.completeCappNames,
	})
}
