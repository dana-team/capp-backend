package queuekinds_test

import (
	"testing"

	"github.com/dana-team/capp-backend/internal/resources/namespaced/cfunc/queuekinds"
	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The configuration accepts every name in api.QueueKinds, so each needs an
// implementation, and a Secret type of its own to be found by.
func TestEveryKindIsImplemented(t *testing.T) {
	for _, name := range api.QueueKinds() {
		t.Run(name, func(t *testing.T) {
			kind, ok := queuekinds.Get(name)
			require.True(t, ok)
			assert.Equal(t, name, kind.Name())

			require.NotEmpty(t, kind.SecretType())
			bySecret, ok := queuekinds.ForSecretType(kind.SecretType())
			require.True(t, ok)
			assert.Equal(t, name, bySecret.Name())
		})
	}
}

func TestUnknownKind(t *testing.T) {
	for _, tc := range []struct {
		name string
		find func(string) (queuekinds.Kind, bool)
		key  string
	}{
		{name: "other broker", find: queuekinds.Get, key: "rabbitmq"},
		{name: "wrong case", find: queuekinds.Get, key: "Kafka"},
		{name: "no name", find: queuekinds.Get, key: ""},
		{name: "ordinary Secret", find: queuekinds.ForSecretType, key: "Opaque"},
		{name: "Secret without a type", find: queuekinds.ForSecretType, key: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ok := tc.find(tc.key)
			assert.False(t, ok)
		})
	}
}
