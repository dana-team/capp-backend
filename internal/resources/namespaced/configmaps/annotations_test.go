package configmaps

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestAnnotations(t *testing.T) {
	h := engine(t)
	path := "/namespaces/ns1/configmaps"
	w := h.PostJSON(path, ConfigMapRequest{Name: "test", Data: map[string]string{"key": "value"}, Annotations: map[string]string{"build.shipwright.io/referenced.secret": "true"}})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
	var resp ConfigMapResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "true", resp.Annotations["build.shipwright.io/referenced.secret"])
	w = h.PutJSON(path+"/test", ConfigMapUpdateRequest{Data: map[string]string{"key": "value"}, Annotations: map[string]string{"studio.rcs.dana.io/note": "hello world"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp = ConfigMapResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "hello world", resp.Annotations["studio.rcs.dana.io/note"])
	require.NotContains(t, resp.Annotations, "build.shipwright.io/referenced.secret")
	w = h.PutJSON(path+"/test", ConfigMapUpdateRequest{Data: map[string]string{"key": "value"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp = ConfigMapResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, "hello world", resp.Annotations["studio.rcs.dana.io/note"])
	w = h.PutJSON(path+"/test", ConfigMapUpdateRequest{Data: map[string]string{"key": "value"}, Annotations: map[string]string{}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	resp = ConfigMapResponse{}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Empty(t, resp.Annotations)
}

func TestAnnotationsRejectInvalidKeys(t *testing.T) {
	for _, key := range []string{"other.example/key", "studio.rcs.dana.io/bad key"} {
		t.Run(key, func(t *testing.T) {
			h := engine(t, managedCM("existing", "ns1"))
			annotations := map[string]string{key: "value"}
			created := h.PostJSON("/namespaces/ns1/configmaps", ConfigMapRequest{Name: "new", Annotations: annotations})
			require.Equal(t, http.StatusBadRequest, created.Code, created.Body.String())
			updated := h.PutJSON("/namespaces/ns1/configmaps/existing", ConfigMapUpdateRequest{Data: map[string]string{"key": "changed"}, Annotations: annotations})
			require.Equal(t, http.StatusBadRequest, updated.Code, updated.Body.String())
			got := h.Get("/namespaces/ns1/configmaps/existing")
			require.Equal(t, http.StatusOK, got.Code, got.Body.String())
			var resp ConfigMapResponse
			require.NoError(t, json.Unmarshal(got.Body.Bytes(), &resp))
			require.Equal(t, "value", resp.Data["key"])
		})
	}
}

func TestUnchangedAnnotationsDoNotUpdateResource(t *testing.T) {
	obj := managedCM("existing", "ns1")
	obj.Annotations = map[string]string{"studio.rcs.dana.io/note": "hello"}
	k8s := testutil.FakeClient(t, obj)
	h := testutil.NewEngineHelper(t, k8s, New())
	key := client.ObjectKeyFromObject(obj)
	before := obj.DeepCopy()
	require.NoError(t, k8s.Get(context.Background(), key, before))
	w := h.PutJSON("/namespaces/ns1/configmaps/existing", ConfigMapUpdateRequest{Data: map[string]string{"key": "value"}, Annotations: map[string]string{"studio.rcs.dana.io/note": "hello"}})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	after := obj.DeepCopy()
	require.NoError(t, k8s.Get(context.Background(), key, after))
	require.Equal(t, before.ResourceVersion, after.ResourceVersion)
}
