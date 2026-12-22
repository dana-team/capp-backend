// Package listfilter reads ?filter= (common.FilterParam), the one filtering
// convention of every list endpoint: repeated "<field>=<value>" exact matches,
// all of which an object must meet. The syntax does not depend on how a
// resource is stored, so a resource kept in Kubernetes and one kept in the
// database filter the same way; each applies the Filter in its own store.
package listfilter

import (
	"fmt"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/util/validation"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/pkg/api/common"
)

// Labels is the field to pass to Parse for an endpoint that filters on its
// objects' labels ("labels.<key>").
const Labels = common.FilterLabelsField + "*"

// Filter is what a list request asked for. A nil Filter asks for nothing.
type Filter struct {
	// Labels are the labels an object must carry, key to value.
	Labels map[string]string
	// Fields are the other fields an object must equal, by field name.
	Fields map[string]string
}

// Parse reads the request's filter. fields names what the endpoint filters
// on: a field name, or Labels. A filter that does not parse, or names another
// field, is answered with 400 and ok is false. Parse returns nil when the
// request has no filter.
func Parse(c *gin.Context, fields ...string) (f *Filter, ok bool) {
	raws := c.QueryArray(common.FilterParam)
	if len(raws) == 0 {
		return nil, true
	}
	f = &Filter{}
	for _, raw := range raws {
		if err := f.add(raw, fields); err != nil {
			apierrors.Respond(c, apierrors.NewBadRequest(fmt.Sprintf("invalid %s %q: %s", common.FilterParam, raw, err)))
			return nil, false
		}
	}
	return f, true
}

func (f *Filter) add(raw string, fields []string) error {
	field, value, found := strings.Cut(raw, "=")
	if !found || field == "" {
		return fmt.Errorf(`want "<field>=<value>"`)
	}
	if key, isLabel := strings.CutPrefix(field, common.FilterLabelsField); isLabel && slices.Contains(fields, Labels) {
		if errs := validation.IsQualifiedName(key); len(errs) > 0 {
			return fmt.Errorf("label %q: %s", key, strings.Join(errs, "; "))
		}
		if errs := validation.IsValidLabelValue(value); len(errs) > 0 {
			return fmt.Errorf("label %q value %q: %s", key, value, strings.Join(errs, "; "))
		}
		return set(&f.Labels, key, value)
	}
	if !slices.Contains(fields, field) {
		return fmt.Errorf("this list cannot filter on %q; it filters on %s", field, describe(fields))
	}
	return set(&f.Fields, field, value)
}

// set records key=value; a key asked for twice with different values
// matches nothing, so it is refused.
func set(m *map[string]string, key, value string) error {
	if *m == nil {
		*m = map[string]string{}
	}
	if old, dup := (*m)[key]; dup && old != value {
		return fmt.Errorf("%q is filtered on twice", key)
	}
	(*m)[key] = value
	return nil
}

func describe(fields []string) string {
	if len(fields) == 0 {
		return "nothing"
	}
	out := make([]string, len(fields))
	for i, f := range fields {
		if f == Labels {
			f = common.FilterLabelsField + "<key>"
		}
		out[i] = f
	}
	return strings.Join(out, ", ")
}

// Empty reports whether f asks for nothing.
func (f *Filter) Empty() bool { return f == nil || len(f.Labels)+len(f.Fields) == 0 }

// MatchesLabels reports whether an object with these labels meets f's label
// filters, for stores that filter in memory.
func (f *Filter) MatchesLabels(l map[string]string) bool {
	if f == nil {
		return true
	}
	for k, v := range f.Labels {
		if got, ok := l[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// ListOption selects, in a Kubernetes list, the objects with all of base's
// labels that meet f's label filters (f may be nil). The two are one
// selector: listing with client.MatchingLabels and a second selector would
// keep only the last.
func (f *Filter) ListOption(base map[string]string) client.ListOption {
	all := labels.SelectorFromSet(base)
	if f != nil {
		for _, k := range sortedKeys(f.Labels) {
			req, err := labels.NewRequirement(k, selection.Equals, []string{f.Labels[k]})
			if err != nil {
				// Parse validated every key and value, so this cannot happen.
				return client.MatchingLabelsSelector{Selector: labels.Nothing()}
			}
			all = all.Add(*req)
		}
	}
	return client.MatchingLabelsSelector{Selector: all}
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
