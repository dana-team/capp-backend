package config

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// queueConfigYAML is a valid configuration with cfunc functions on. kinds is
// the cluster's cfuncQueueKinds and queue is the functions.queue block, both
// as inline YAML.
func queueConfigYAML(kinds, queue string) string {
	return fmt.Sprintf(`
auth: {mode: passthrough}
clusters:
  - name: prod
    credential: {kubeconfigPath: /etc/k}
    cfuncQueueKinds: %s
resources:
  cfunc:
    enabled: true
    defaultSize: small
    sizes:
      small:
        requests: {cpu: 100m, memory: 128Mi}
        limits: {cpu: 200m, memory: 256Mi}
    flavors:
      python: {image: "python-env:1.35.0"}
    functions:
      enabled: true
      git: {baseURL: "https://git.example", token: s3cr3t-token}
      queue: %s
`, kinds, queue)
}

// configValue returns the setting at a dotted path of configuration keys, the
// names an administrator writes in the file.
func configValue(t *testing.T, root any, path string) any {
	t.Helper()
	value := reflect.Indirect(reflect.ValueOf(root))
	for key := range strings.SplitSeq(path, ".") {
		require.Equal(t, reflect.Struct, value.Kind(), "%s: %q is not inside a struct", path, key)
		found := false
		for i := range value.NumField() {
			if value.Type().Field(i).Tag.Get("mapstructure") == key {
				value, found = reflect.Indirect(value.Field(i)), true
				break
			}
		}
		require.True(t, found, "the configuration has no key %q (of %s)", key, path)
	}
	return value.Interface()
}

func TestLoad_CfuncQueueDefaults(t *testing.T) {
	cfg, err := Load("")
	require.NoError(t, err)

	for path, want := range map[string]any{
		"maxReplicas":                        10,
		"maxRetries":                         10,
		"connectorResources.requests.cpu":    "50m",
		"connectorResources.requests.memory": "64Mi",
		"connectorResources.limits.cpu":      "200m",
		"connectorResources.limits.memory":   "128Mi",
	} {
		t.Run(path, func(t *testing.T) {
			assert.EqualValues(t, want, configValue(t, cfg, "resources.cfunc.functions.queue."+path))
		})
	}
}

func TestLoad_CfuncQueueFromFile(t *testing.T) {
	cfg := loadTempConfig(t, queueConfigYAML("[kafka]", `{
        maxReplicas: 4, maxRetries: 5,
        connectorResources: {requests: {cpu: 60m, memory: 70Mi}, limits: {cpu: 300m, memory: 140Mi}}}`))

	for path, want := range map[string]any{
		"maxReplicas":                        4,
		"maxRetries":                         5,
		"connectorResources.requests.cpu":    "60m",
		"connectorResources.requests.memory": "70Mi",
		"connectorResources.limits.cpu":      "300m",
		"connectorResources.limits.memory":   "140Mi",
	} {
		t.Run(path, func(t *testing.T) {
			assert.EqualValues(t, want, configValue(t, cfg, "resources.cfunc.functions.queue."+path))
		})
	}
	t.Run("cfuncQueueKinds", func(t *testing.T) {
		assert.Equal(t, []string{"kafka"}, configValue(t, cfg.Clusters[0], "cfuncQueueKinds"))
	})
}

func TestValidate_CfuncQueue(t *testing.T) {
	const resources = `{connectorResources: {requests: {cpu: %s, memory: 64Mi}, limits: {cpu: 200m, memory: %s}}}`
	for _, tc := range []struct {
		name, kinds, queue string
		// errContain lists what the message must name; empty means valid.
		errContain []string
	}{
		{name: "defaults", kinds: "[]", queue: "{}"},
		{name: "kafka enabled", kinds: "[kafka]", queue: "{}"},
		{name: "lowest limits", kinds: "[kafka]", queue: "{maxReplicas: 1, maxRetries: 3}"},
		{
			name: "unknown kind", kinds: "[kafka, rabbitmq]", queue: "{}",
			errContain: []string{`clusters[0] ("prod")`, "cfuncQueueKinds", `"rabbitmq"`, "kafka"},
		},
		{
			name: "kind in the wrong case", kinds: "[Kafka]", queue: "{}",
			errContain: []string{"cfuncQueueKinds", `"Kafka"`},
		},
		{
			name: "no replicas allowed", kinds: "[]", queue: "{maxReplicas: 0}",
			errContain: []string{"resources.cfunc.functions.queue.maxReplicas"},
		},
		{
			// A trigger that names no maxRetries gets 3, so a lower cap would
			// refuse the default.
			name: "retry cap below the default of a trigger", kinds: "[]", queue: "{maxRetries: 2}",
			errContain: []string{"resources.cfunc.functions.queue.maxRetries", "3"},
		},
		{
			name: "connector quantity that does not parse", kinds: "[]", queue: fmt.Sprintf(resources, "lots", "128Mi"),
			errContain: []string{"resources.cfunc.functions.queue.connectorResources", "requests.cpu"},
		},
		{
			name: "connector request above its limit", kinds: "[]", queue: fmt.Sprintf(resources, "300m", "128Mi"),
			errContain: []string{"resources.cfunc.functions.queue.connectorResources", "requests.cpu"},
		},
		{
			name: "negative connector limit", kinds: "[]", queue: fmt.Sprintf(resources, "50m", "-1Mi"),
			errContain: []string{"resources.cfunc.functions.queue.connectorResources", "limits.memory"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(loadTempConfig(t, queueConfigYAML(tc.kinds, tc.queue)))
			if len(tc.errContain) == 0 {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			for _, want := range tc.errContain {
				assert.Contains(t, err.Error(), want)
			}
		})
	}
}
