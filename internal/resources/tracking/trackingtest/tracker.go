// Package trackingtest builds trackers for handler tests.
package trackingtest

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/dana-team/capp-backend/internal/cluster"
	"github.com/dana-team/capp-backend/internal/desiredstate"
	"github.com/dana-team/capp-backend/internal/desiredstate/desiredstatetest"
	"github.com/dana-team/capp-backend/internal/resources/tracking"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/dana-team/capp-backend/pkg/api/drift"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// New returns a tracker on an empty in-memory store.
func New(t testing.TB) (*tracking.Tracker, *desiredstatetest.MemoryStore) {
	t.Helper()
	sealer, err := desiredstate.NewSealer("k1", map[string][]byte{"k1": bytes.Repeat([]byte{1}, 32)}, bytes.Repeat([]byte{2}, 32))
	require.NoError(t, err)
	store := desiredstatetest.NewMemoryStore()
	return tracking.New(store, sealer, time.Second), store
}

type routeRegistrars []testutil.RouteRegistrar

func (registrars routeRegistrars) RegisterRoutes(group *gin.RouterGroup) {
	for _, registrar := range registrars {
		registrar.RegisterRoutes(group)
	}
}

// Engine serves the handlers through backend-policy authorization.
func Engine(t *testing.T, k8sClient client.Client, handlers ...testutil.RouteRegistrar) *testutil.EngineHelper {
	t.Helper()
	engine := testutil.EngineWithMetadata(
		t,
		k8sClient,
		cluster.ClusterMeta{Name: "c1"},
		routeRegistrars(handlers),
		"team-a",
		"team-b",
	)
	return testutil.NewEngineHelperFrom(t, engine)
}

// Drift decodes the drift of a resource response or of an error's details.
func Drift(t testing.TB, w *httptest.ResponseRecorder) *drift.Drift {
	t.Helper()
	var body struct {
		Drift *drift.Drift `json:"drift"`
		Error *struct {
			Details struct {
				Drift *drift.Drift `json:"drift"`
			} `json:"details"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	if body.Error != nil {
		return body.Error.Details.Drift
	}
	return body.Drift
}

// Action builds the body of a revert or accept for an observed drift.
func Action(d *drift.Drift) drift.ActionRequest {
	return drift.ActionRequest{Generation: d.Generation, LiveVersion: d.LiveVersion}
}
