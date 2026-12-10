package clientlabels

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const app = "studio.rcs.dana.io/app"

func TestValidate(t *testing.T) {
	assert.NoError(t, Validate(nil))
	assert.NoError(t, Validate(map[string]string{app: "tickets"}))
	for name, l := range map[string]map[string]string{
		"outside the prefixes": {"team": "a"},
		"the managed label":    {"dana.io/capp-managed": "true"},
		"a lookalike prefix":   {"xstudio.rcs.dana.io/app": "a"},
		"an invalid key":       {"studio.rcs.dana.io/bad key": "a"},
		"an invalid value":     {app: "not a value!"},
		"a value too long":     {app: string(make([]byte, 64))},
	} {
		assert.Error(t, Validate(l), name)
	}
}

func TestApply(t *testing.T) {
	current := map[string]string{"dana.io/capp-managed": "true", app: "old", "studio.rcs.dana.io/x": "1"}
	assert.Equal(t, current, Apply(current, nil), "no labels in the request keeps them")
	assert.Equal(t, map[string]string{"dana.io/capp-managed": "true", app: "new"}, Apply(current, map[string]string{app: "new"}))
	assert.Equal(t, map[string]string{"dana.io/capp-managed": "true"}, Apply(current, map[string]string{}), "an empty map clears the client's labels")
	assert.Nil(t, Apply(nil, map[string]string{}))
	assert.Equal(t, map[string]string{app: "a"}, Apply(nil, map[string]string{app: "a"}))
}

func selectorOf(t *testing.T, query string) (labels.Selector, *httptest.ResponseRecorder, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/x"+query, nil)
	sel, ok := Selector(c)
	return sel, w, ok
}

func TestSelector(t *testing.T) {
	sel, _, ok := selectorOf(t, "")
	require.True(t, ok)
	assert.Nil(t, sel, "no selector")

	sel, _, ok = selectorOf(t, "?labelSelector=studio.rcs.dana.io%2Fapp%3Dtickets")
	require.True(t, ok)
	assert.True(t, sel.Matches(labels.Set{app: "tickets"}))
	assert.False(t, sel.Matches(labels.Set{app: "other"}))

	_, w, ok := selectorOf(t, "?labelSelector=a%3D%3D%3Db")
	assert.False(t, ok)
	assert.Equal(t, http.StatusBadRequest, w.Code)
}

func TestListOption_KeepsTheBaseLabels(t *testing.T) {
	sel, _, _ := selectorOf(t, "?labelSelector=studio.rcs.dana.io%2Fapp%3Dtickets")
	opts := &client.ListOptions{}
	ListOption(map[string]string{"dana.io/capp-managed": "true"}, sel).ApplyToList(opts)
	assert.True(t, opts.LabelSelector.Matches(labels.Set{"dana.io/capp-managed": "true", app: "tickets"}))
	assert.False(t, opts.LabelSelector.Matches(labels.Set{app: "tickets"}), "an unmanaged object stays out")

	opts = &client.ListOptions{}
	ListOption(nil, sel).ApplyToList(opts)
	assert.True(t, opts.LabelSelector.Matches(labels.Set{app: "tickets"}))
}
