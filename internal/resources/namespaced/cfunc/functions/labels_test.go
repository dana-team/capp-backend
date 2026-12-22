package functions

import (
	"net/http"
	"testing"

	fissionv1 "github.com/fission/fission/pkg/apis/core/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const appLabel = "studio.rcs.dana.io/app"

func labelledRequest(name, app string) FunctionRequest {
	req := basicRequest()
	req.Name = name
	req.Triggers = nil
	req.Labels = map[string]string{appLabel: app}
	return req
}

func TestLabels_CreateUpdateAndList(t *testing.T) {
	f := newFixture(t, interceptor.Funcs{}, builderPool())

	w := f.PostJSON(nsPath, labelledRequest("shop", "tickets"))
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	assert.Equal(t, "tickets", decode[FunctionResponse](t, w).Labels[appLabel])
	assert.Equal(t, "tickets", get(t, f.client, "shop", &fissionv1.Function{}).Labels[appLabel])
	require.Equal(t, http.StatusCreated, f.PostJSON(nsPath, labelledRequest("cart", "billing")).Code)

	bad := labelledRequest("x", "tickets")
	bad.Labels = map[string]string{"team": "a"}
	assert.Equal(t, http.StatusBadRequest, f.PostJSON(nsPath, bad).Code)

	// An update without labels keeps them; one with labels replaces them.
	keep := labelledRequest("shop", "")
	keep.Labels = nil
	w = f.PutJSON(nsPath+"/shop", keep)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "tickets", decode[FunctionResponse](t, w).Labels[appLabel])
	w = f.PutJSON(nsPath+"/shop", labelledRequest("shop", "orders"))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Equal(t, "orders", get(t, f.client, "shop", &fissionv1.Function{}).Labels[appLabel], "a label change alone is written")

	w = f.Get(nsPath + "?filter=labels.studio.rcs.dana.io%2Fapp%3Dbilling")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	list := decode[FunctionListResponse](t, w)
	require.Equal(t, 1, list.Total)
	assert.Equal(t, "cart", list.Items[0].Name)

	assert.Equal(t, http.StatusBadRequest, f.Get(nsPath+"?filter=labels.app!%3Dx").Code)
}
