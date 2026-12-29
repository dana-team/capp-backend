package cfunc_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The tests go through JSON, because the JSON is the contract with clients.
func TestFunctionTrigger_QueueJSON(t *testing.T) {
	for name, body := range map[string]string{
		"every field": `{
			"name": "orders",
			"type": "queue",
			"queue": {
				"kind": "kafka",
				"topic": "orders",
				"errorTopic": "orders-dlq",
				"responseTopic": "orders-done",
				"contentType": "application/json",
				"maxRetries": 3,
				"secret": "kafka-creds",
				"minReplicas": 1,
				"maxReplicas": 10,
				"pollingIntervalSeconds": 30,
				"cooldownPeriodSeconds": 300,
				"resources": {
					"requests": {"cpu": "50m", "memory": "64Mi"},
					"limits": {"cpu": "200m", "memory": "128Mi"}
				},
				"kafka": {
					"bootstrapServers": ["kafka-1.example:9092", "kafka-2.example:9092"],
					"consumerGroup": "team-a-process-order-orders",
					"offsetResetPolicy": "earliest",
					"lagThreshold": 10
				}
			},
			"status": "ScaledObjectReady",
			"message": "ready"
		}`,
		// A field the client leaves out must stay absent, so that the backend
		// can tell "use the default" from a value.
		"required fields only": `{
			"name": "orders",
			"type": "queue",
			"queue": {
				"kind": "kafka",
				"topic": "orders",
				"kafka": {"bootstrapServers": ["kafka-1.example:9092"]}
			}
		}`,
		// 0 is a real choice here (no retries, scale to zero), not "unset".
		"explicit zeros": `{
			"name": "orders",
			"type": "queue",
			"queue": {
				"kind": "kafka",
				"topic": "orders",
				"maxRetries": 0,
				"minReplicas": 0,
				"cooldownPeriodSeconds": 0,
				"kafka": {"bootstrapServers": ["kafka-1.example:9092"]}
			}
		}`,
	} {
		t.Run(name, func(t *testing.T) {
			decoder := json.NewDecoder(strings.NewReader(body))
			decoder.DisallowUnknownFields()
			var trigger cfunc.FunctionTrigger
			require.NoError(t, decoder.Decode(&trigger))

			got, err := json.Marshal(trigger)
			require.NoError(t, err)
			assert.JSONEq(t, body, string(got))
		})
	}
}
