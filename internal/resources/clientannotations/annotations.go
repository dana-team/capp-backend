// Package clientannotations manages annotations that API clients may set.
package clientannotations

import (
	"fmt"
	"maps"
	"strings"

	"github.com/dana-team/capp-backend/internal/resources/clientlabels"
	"k8s.io/apimachinery/pkg/util/validation"
)

const shipwrightSecret = "build.shipwright.io/referenced.secret"

func owned(key string) bool { return key == shipwrightSecret || clientlabels.Owned(key) }

// Validate checks client ownership and Kubernetes annotation key syntax.
func Validate(annotations map[string]string) error {
	for key := range annotations {
		if !owned(key) {
			return fmt.Errorf("annotation %q: key is not client-owned", key)
		}
		if errs := validation.IsQualifiedName(key); len(errs) > 0 {
			return fmt.Errorf("annotation %q: %s", key, strings.Join(errs, "; "))
		}
	}
	return nil
}

// Apply replaces client-owned annotations when want is present, preserving others.
func Apply(current, want map[string]string) map[string]string {
	if want == nil {
		return current
	}
	out := maps.Clone(current)
	if out == nil {
		out = make(map[string]string)
	}
	for key := range out {
		if owned(key) {
			delete(out, key)
		}
	}
	maps.Copy(out, want)
	if len(out) == 0 {
		return nil
	}
	return out
}
