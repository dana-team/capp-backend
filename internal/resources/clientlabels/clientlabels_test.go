package clientlabels

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
