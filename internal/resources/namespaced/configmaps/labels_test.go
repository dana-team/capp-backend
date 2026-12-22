package configmaps

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"

	"github.com/dana-team/capp-backend/internal/resources/consts"
)

const appLabel = "studio.rcs.dana.io/app"

func labelled(name, app string) *corev1.ConfigMap {
	s := managedCM(name, "ns1")
	s.Labels[appLabel] = app
	return s
}

func TestCreate_WithClientLabels(t *testing.T) {
	w := engine(t).PostJSON("/namespaces/ns1/configmaps",
		ConfigMapRequest{Name: "s", Labels: map[string]string{appLabel: "tickets"}})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var resp ConfigMapResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "tickets", resp.Labels[appLabel])
	assert.Equal(t, consts.ManagedLabelValue, resp.Labels[consts.ManagedLabelKey])
}

func TestCreate_RefusesOtherLabels(t *testing.T) {
	w := engine(t).PostJSON("/namespaces/ns1/configmaps",
		ConfigMapRequest{Name: "s", Labels: map[string]string{consts.ManagedLabelKey: "false"}})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUpdate_LabelsKeptWhenNotSent_ReplacedWhenSent(t *testing.T) {
	h := engine(t, labelled("s1", "tickets"))
	w := h.PutJSON("/namespaces/ns1/configmaps/s1", ConfigMapUpdateRequest{Data: map[string]string{"k": "v"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp ConfigMapResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "tickets", resp.Labels[appLabel], "a client that sends no labels keeps them")

	w = h.PutJSON("/namespaces/ns1/configmaps/s1", ConfigMapUpdateRequest{Data: map[string]string{"k": "v"}, Labels: map[string]string{appLabel: "billing"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "billing", resp.Labels[appLabel])
	assert.Equal(t, consts.ManagedLabelValue, resp.Labels[consts.ManagedLabelKey])
}

func TestList_FilterByLabel(t *testing.T) {
	h := engine(t, labelled("a", "tickets"), labelled("b", "billing"), managedCM("c", "ns1"))
	w := h.Get("/namespaces/ns1/configmaps?filter=labels.studio.rcs.dana.io%2Fapp%3Dtickets")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp ConfigMapListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "a", resp.Items[0].Name)
	assert.Empty(t, resp.Missing, "objects the selector leaves out are not missing")

	assert.Equal(t, http.StatusBadRequest, h.Get("/namespaces/ns1/configmaps?filter=labels.app!%3Dx").Code)
}
