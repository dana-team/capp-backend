// Package queuekinds holds what differs between the broker types of a cfunc
// queue trigger, one Kind for each. The functions handler uses it for the
// triggers and the secrets handler for the credentials Secrets.
package queuekinds

import (
	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
	corev1 "k8s.io/api/core/v1"
)

// Kind is one broker type. Its errors do not name the trigger; the caller
// puts that in front.
type Kind interface {
	// Name is the kind in the API and Fission's messageQueueType.
	Name() string
	// Validate checks the kind's own block and its topic rules. Fields the
	// request leaves out are valid when they have a default.
	Validate(q api.QueueTrigger) error
	// Default fills the fields of the kind's own block that are left out.
	Default(q *api.QueueTrigger, cluster, namespace, function, trigger string)
	// Metadata is the MessageQueueTrigger metadata of a defaulted trigger. Its
	// key set never changes, because Fission ignores added and removed keys.
	Metadata(q api.QueueTrigger) map[string]string
	// FromMetadata fills the kind's own block from stored metadata.
	FromMetadata(metadata map[string]string, q *api.QueueTrigger)
	// SecretType is the type of the kind's credentials Secret.
	SecretType() string
	// CheckSecret checks that the connector and KEDA can read the Secret.
	CheckSecret(secret *corev1.Secret) error
}

// kinds holds one implementation for each name in api.QueueKinds.
var kinds = []Kind{kafka{}}

// refusal is an error written as sentences for the user, who may not know the
// broker. The UI shows it as it is.
type refusal string

func (r refusal) Error() string { return string(r) }

// Get returns the kind of that name.
func Get(name string) (Kind, bool) {
	return find(func(k Kind) bool { return k.Name() == name })
}

// ForSecretType returns the kind whose credentials Secrets have that type.
func ForSecretType(secretType string) (Kind, bool) {
	return find(func(k Kind) bool { return k.SecretType() == secretType })
}

func find(match func(Kind) bool) (Kind, bool) {
	for _, kind := range kinds {
		if match(kind) {
			return kind, true
		}
	}
	return nil, false
}
