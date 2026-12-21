package listfilter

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

func parse(t *testing.T, query string, fields ...string) (*Filter, *httptest.ResponseRecorder, bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/x"+query, nil)
	f, ok := Parse(c, fields...)
	return f, w, ok
}

func TestParse_None(t *testing.T) {
	f, _, ok := parse(t, "", Labels)
	require.True(t, ok)
	assert.Nil(t, f)
	assert.True(t, f.Empty())
	assert.True(t, f.MatchesLabels(nil))
}

func TestParse_Labels(t *testing.T) {
	for name, query := range map[string]string{
		"encoded":   "?filter=labels.studio.rcs.dana.io%2Fapp%3Dtickets",
		"unencoded": "?filter=labels.studio.rcs.dana.io/app=tickets",
	} {
		f, _, ok := parse(t, query, Labels)
		require.True(t, ok, name)
		assert.Equal(t, map[string]string{app: "tickets"}, f.Labels, name)
		assert.True(t, f.MatchesLabels(map[string]string{app: "tickets", "other": "x"}), name)
		assert.False(t, f.MatchesLabels(map[string]string{app: "other"}), name)
		assert.False(t, f.MatchesLabels(nil), name)
	}
}

func TestParse_RepeatedFiltersAllApply(t *testing.T) {
	f, _, ok := parse(t, "?filter=labels.studio.rcs.dana.io/app=tickets&filter=labels.studio.rcs.dana.io/tier=web", Labels)
	require.True(t, ok)
	assert.True(t, f.MatchesLabels(map[string]string{app: "tickets", "studio.rcs.dana.io/tier": "web"}))
	assert.False(t, f.MatchesLabels(map[string]string{app: "tickets"}))
}

func TestParse_Fields(t *testing.T) {
	f, _, ok := parse(t, "?filter=subject=alice", "subject")
	require.True(t, ok)
	assert.Equal(t, map[string]string{"subject": "alice"}, f.Fields)
	assert.Nil(t, f.Labels)
}

func TestParse_Refused(t *testing.T) {
	for name, tc := range map[string]struct {
		query  string
		fields []string
	}{
		"no equals sign":           {"?filter=labels.a", []string{Labels}},
		"no field":                 {"?filter=%3Dx", []string{Labels}},
		"labels on a list without": {"?filter=labels.studio.rcs.dana.io/app=x", []string{"subject"}},
		"another field":            {"?filter=name=x", []string{Labels}},
		"an invalid label key":     {"?filter=labels.bad%20key=x", []string{Labels}},
		"an invalid label value":   {"?filter=labels.a=not%20a%20value", []string{Labels}},
		"one label, two values":    {"?filter=labels.a=x&filter=labels.a=y", []string{Labels}},
		"a Kubernetes selector":    {"?filter=labels.a!=x", []string{Labels}},
	} {
		_, w, ok := parse(t, tc.query, tc.fields...)
		assert.False(t, ok, name)
		assert.Equal(t, http.StatusBadRequest, w.Code, name)
	}
}

func TestListOption_KeepsTheBaseLabels(t *testing.T) {
	f, _, _ := parse(t, "?filter=labels.studio.rcs.dana.io/app=tickets", Labels)
	opts := &client.ListOptions{}
	f.ListOption(map[string]string{"dana.io/capp-managed": "true"}).ApplyToList(opts)
	assert.True(t, opts.LabelSelector.Matches(labels.Set{"dana.io/capp-managed": "true", app: "tickets"}))
	assert.False(t, opts.LabelSelector.Matches(labels.Set{app: "tickets"}), "an unmanaged object stays out")

	opts = &client.ListOptions{}
	f.ListOption(nil).ApplyToList(opts)
	assert.True(t, opts.LabelSelector.Matches(labels.Set{app: "tickets"}))
	assert.False(t, opts.LabelSelector.Matches(labels.Set{app: "other"}))

	var none *Filter
	opts = &client.ListOptions{}
	none.ListOption(map[string]string{"dana.io/capp-managed": "true"}).ApplyToList(opts)
	assert.True(t, opts.LabelSelector.Matches(labels.Set{"dana.io/capp-managed": "true"}))
}
