package capps

import (
	"encoding/json"
	"net/http"
	"testing"

	cappv1alpha1 "github.com/dana-team/container-app-operator/api/v1alpha1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const appLabel = "studio.rcs.dana.io/app"

func labelledCapp(name, app string) *cappv1alpha1.Capp {
	c := makeCapp(name, "ns1")
	c.Labels = map[string]string{appLabel: app, "team": "kept"}
	return c
}

func TestCreate_WithClientLabels(t *testing.T) {
	w := engine(t).PostJSON("/namespaces/ns1/capps",
		CappRequest{Name: "new-app", Image: "nginx", Labels: map[string]string{appLabel: "tickets"}})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var resp CappResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "tickets", resp.Labels[appLabel])

	w = engine(t).PostJSON("/namespaces/ns1/capps",
		CappRequest{Name: "new-app", Image: "nginx", Labels: map[string]string{"team": "a"}})
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestUpdate_LabelsKeptWhenNotSent_ReplacedWhenSent(t *testing.T) {
	h := engine(t, labelledCapp("app", "tickets"))
	w := h.PutJSON("/namespaces/ns1/capps/app", CappRequest{Name: "app", Image: "nginx"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp CappResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, map[string]string{appLabel: "tickets", "team": "kept"}, resp.Labels)

	w = h.PutJSON("/namespaces/ns1/capps/app", CappRequest{Name: "app", Image: "nginx", Labels: map[string]string{appLabel: "billing"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, map[string]string{appLabel: "billing", "team": "kept"}, resp.Labels, "labels outside the prefix are not the client's")
}

func TestList_FilterByLabel(t *testing.T) {
	h := engine(t, labelledCapp("a", "tickets"), labelledCapp("b", "billing"), makeCapp("c", "ns1"))
	w := h.Get("/namespaces/ns1/capps?filter=labels.studio.rcs.dana.io%2Fapp%3Dtickets")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp CappListResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Len(t, resp.Items, 1)
	assert.Equal(t, "a", resp.Items[0].Name)
	assert.Empty(t, resp.Missing)

	assert.Equal(t, http.StatusBadRequest, h.Get("/namespaces/ns1/capps?filter=labels.app!%3Dx").Code)
}
