// Package clientlabels lets API clients label the objects they write, under
// common.ClientLabelPrefixes only. Lists filter on labels through listfilter.
package clientlabels

import (
	"fmt"
	"maps"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/dana-team/capp-backend/pkg/api/common"
)

// Owned reports whether key is under a prefix clients may set.
func Owned(key string) bool {
	for _, p := range common.ClientLabelPrefixes {
		if strings.HasPrefix(key, p) {
			return true
		}
	}
	return false
}

// Validate refuses a label a client may not set, or one Kubernetes would refuse.
func Validate(l map[string]string) error {
	for k, v := range l {
		if !Owned(k) {
			return fmt.Errorf("label %q: clients may set labels under %s only", k, strings.Join(common.ClientLabelPrefixes, ", "))
		}
		if errs := validation.IsQualifiedName(k); len(errs) > 0 {
			return fmt.Errorf("label %q: %s", k, strings.Join(errs, "; "))
		}
		if errs := validation.IsValidLabelValue(v); len(errs) > 0 {
			return fmt.Errorf("label %q value %q: %s", k, v, strings.Join(errs, "; "))
		}
	}
	return nil
}

// Apply returns current with the client's labels replaced by want; labels
// outside the client prefixes are kept. A nil want (no "labels" in the
// request) keeps current as it is, so clients that do not know about labels
// leave them alone; an empty want removes the client's labels.
func Apply(current, want map[string]string) map[string]string {
	if want == nil {
		return current
	}
	out := make(map[string]string, len(current)+len(want))
	for k, v := range current {
		if !Owned(k) {
			out[k] = v
		}
	}
	maps.Copy(out, want)
	if len(out) == 0 {
		return nil
	}
	return out
}
