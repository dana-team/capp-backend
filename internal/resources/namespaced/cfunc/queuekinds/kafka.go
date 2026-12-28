package queuekinds

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"

	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
	corev1 "k8s.io/api/core/v1"
)

const (
	kafkaSecretType = "cfunc.dana.io/kafka-credentials"

	keyUsername = "username"

	offsetEarliest = "earliest"
	offsetLatest   = "latest"

	defaultLagThreshold = 10
	maxNameLength       = 249
	maxPort             = 65535
)

// The metadata keys. Fission hands each to the connector as an environment
// variable and to KEDA as a scaler parameter, so the names are theirs, except
// kafkaTopic. KEDA gets the topic through it: a key named topic would clash with
// the connector's own TOPIC, and pointing KEDA at TOPIC would leave it on the old
// topic after an edit, because nothing in the ScaledObject changes (ADR 0018 in
// dana-team/specs).
const (
	metaBootstrapServers  = "bootstrapServers"
	metaConsumerGroup     = "consumerGroup"
	metaOffsetResetPolicy = "offsetResetPolicy"
	metaLagThreshold      = "lagThreshold"
	metaKafkaTopic        = "kafkaTopic"
	metaTopicFromEnv      = "topicFromEnv"

	// kafkaTopicEnv is the variable Fission makes of metaKafkaTopic.
	kafkaTopicEnv = "KAFKA_TOPIC"
)

var (
	// kafkaName is what topics and consumer groups are made of.
	kafkaName = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

	// kafkaSecretKeys are the keys both the connector and KEDA read. All are
	// always there, because Fission copies the list of keys only when it
	// creates the trigger's objects.
	kafkaSecretKeys = []string{"sasl", keyUsername, "password", "tls", "ca", "cert", "key"}

	// kafkaKeyHints maps keys of the older KafkaSource format to the ones the
	// connector reads.
	kafkaKeyHints = map[string]string{"user": keyUsername, "sasl.mechanism": "sasl"}
)

// kafka runs on Fission's Kafka connector and KEDA's Kafka scaler.
type kafka struct{}

func (kafka) Name() string { return api.QueueKindKafka }

func (kafka) SecretType() string { return kafkaSecretType }

func (kafka) Validate(q api.QueueTrigger) error {
	if err := validateTopics(q); err != nil {
		return err
	}
	if q.Kafka == nil {
		return errors.New("the kafka settings are required")
	}
	if len(q.Kafka.BootstrapServers) == 0 {
		return errors.New("kafka.bootstrapServers needs at least one broker, as host:port")
	}
	for _, server := range q.Kafka.BootstrapServers {
		if !validServer(server) {
			return fmt.Errorf("kafka.bootstrapServers: %q must be host:port, with a port from 1 to %d", server, maxPort)
		}
	}
	// Kubernetes expands $ in the connector's variables and KEDA does not, so
	// with one the two would use different groups.
	if group := q.Kafka.ConsumerGroup; group != "" && !validKafkaName(group) {
		return fmt.Errorf("kafka.consumerGroup %q must be 1 to %d letters, digits, dots, underscores or hyphens", group, maxNameLength)
	}
	switch q.Kafka.OffsetResetPolicy {
	case "", offsetEarliest:
	case offsetLatest:
		if q.MinReplicas != nil && *q.MinReplicas < 1 {
			return refusal(`offset reset "latest" needs at least 1 replica. When the trigger sits at 0 replicas for days, ` +
				`Kafka can forget where it stopped, and "latest" then skips every message that arrived meanwhile. ` +
				`Use "earliest", or set minimum replicas to 1.`)
		}
	default:
		return fmt.Errorf("kafka.offsetResetPolicy must be %q or %q, got %q", offsetEarliest, offsetLatest, q.Kafka.OffsetResetPolicy)
	}
	if q.Kafka.LagThreshold != nil && *q.Kafka.LagThreshold < 1 {
		return fmt.Errorf("kafka.lagThreshold must be at least 1, got %d", *q.Kafka.LagThreshold)
	}
	return nil
}

func validateTopics(q api.QueueTrigger) error {
	if q.Topic == "" {
		return errors.New("topic is required")
	}
	for _, topic := range []struct{ field, name string }{
		{"topic", q.Topic}, {"error topic", q.ErrorTopic}, {"response topic", q.ResponseTopic},
	} {
		if topic.name == "." || topic.name == ".." {
			return fmt.Errorf("%s %q is not a name Kafka allows", topic.field, topic.name)
		}
		if topic.name != "" && !validKafkaName(topic.name) {
			return fmt.Errorf("%s %q must be 1 to %d letters, digits, dots, underscores or hyphens", topic.field, topic.name, maxNameLength)
		}
	}
	if q.ErrorTopic == q.Topic {
		return refusal("the error topic must differ from the topic, or a failed message would be read again forever.")
	}
	if q.ResponseTopic == q.Topic {
		return refusal("the response topic must differ from the topic, or the function would be called with its own responses forever.")
	}
	return nil
}

func validKafkaName(name string) bool {
	return len(name) <= maxNameLength && kafkaName.MatchString(name)
}

// validServer reports whether server is host:port. The servers are stored
// joined with commas, so an entry cannot hold one.
func validServer(server string) bool {
	host, port, err := net.SplitHostPort(server)
	if err != nil || host == "" || strings.ContainsAny(host, ",/ \t\r\n") {
		return false
	}
	number, err := strconv.ParseUint(port, 10, 16)
	return err == nil && number > 0
}

// Default joins the names with dots because the last three cannot contain
// one. With hyphens, two functions could get the same group and each would
// miss the messages the other reads.
func (kafka) Default(q *api.QueueTrigger, cluster, namespace, function, trigger string) {
	if q.Kafka.ConsumerGroup == "" {
		q.Kafka.ConsumerGroup = strings.Join([]string{cluster, namespace, function, trigger}, ".")
	}
	if q.Kafka.OffsetResetPolicy == "" {
		q.Kafka.OffsetResetPolicy = offsetEarliest
	}
	if q.Kafka.LagThreshold == nil {
		q.Kafka.LagThreshold = new(defaultLagThreshold)
	}
}

func (kafka) Metadata(q api.QueueTrigger) map[string]string {
	return map[string]string{
		metaBootstrapServers:  strings.Join(q.Kafka.BootstrapServers, ","),
		metaConsumerGroup:     q.Kafka.ConsumerGroup,
		metaOffsetResetPolicy: q.Kafka.OffsetResetPolicy,
		metaLagThreshold:      strconv.Itoa(*q.Kafka.LagThreshold),
		metaKafkaTopic:        q.Topic,
		metaTopicFromEnv:      kafkaTopicEnv,
	}
}

// FromMetadata leaves out what it cannot read, because a trigger made outside
// the API can hold anything. The topic comes from the trigger's spec, not from
// here.
func (kafka) FromMetadata(metadata map[string]string, q *api.QueueTrigger) {
	q.Kafka = &api.KafkaQueue{
		BootstrapServers:  []string{},
		ConsumerGroup:     metadata[metaConsumerGroup],
		OffsetResetPolicy: metadata[metaOffsetResetPolicy],
	}
	if q.Kafka.OffsetResetPolicy == "" {
		// What the connector and KEDA use without the key.
		q.Kafka.OffsetResetPolicy = offsetLatest
	}
	for server := range strings.SplitSeq(metadata[metaBootstrapServers], ",") {
		if server = strings.TrimSpace(server); server != "" {
			q.Kafka.BootstrapServers = append(q.Kafka.BootstrapServers, server)
		}
	}
	if lag, err := strconv.Atoi(metadata[metaLagThreshold]); err == nil {
		q.Kafka.LagThreshold = &lag
	}
}

// CheckSecret never puts the value of a key other than sasl and tls in its
// message.
func (kafka) CheckSecret(secret *corev1.Secret) error {
	if problem := kafkaSecretProblem(secret); problem != "" {
		return refusal(fmt.Sprintf("Secret %q %s", secret.Name, problem))
	}
	return nil
}

func kafkaSecretProblem(secret *corev1.Secret) string {
	if secret.Type != kafkaSecretType {
		return "is not a Kafka credentials Secret, so the connector would not find its login in it. " +
			"Pick a Kafka credentials Secret, or create one on the Secrets page with the type Kafka credentials."
	}
	if problem := kafkaKeysProblem(secret.Data); problem != "" {
		return problem
	}

	value := func(key string) string { return string(secret.Data[key]) }
	switch sasl := value("sasl"); sasl {
	case "":
	case "plaintext", "scram_sha256", "scram_sha512":
		for _, key := range []string{keyUsername, "password"} {
			if value(key) == "" {
				return fmt.Sprintf("has sasl %q but an empty %s. Fill it in, or set SASL to None in the Secret's form.", sasl, key)
			}
		}
	case "none":
		return `has sasl "none", which the connector does not accept. ` +
			"For no SASL, set SASL to None in the Secret's form, which leaves sasl empty."
	default:
		return fmt.Sprintf("has sasl %q; use plaintext, scram_sha256 or scram_sha512.", sasl)
	}

	switch mode := value("tls"); mode {
	case "enable", "disable":
	case "":
		return "has an empty tls value, which the autoscaler does not accept. " +
			`Turn TLS on or off in the Secret's form, which writes "enable" or "disable".`
	default:
		return fmt.Sprintf(`has tls %q; use "enable" or "disable".`, mode)
	}

	// The connector stops verifying the broker when it gets a CA, so the CA is
	// part of the connector image instead (ADR 0019 in dana-team/specs).
	if value("ca") != "" {
		return "has a CA certificate, and ca must be empty: with one set, the connector accepts any broker certificate. " +
			"Leave it empty. If your brokers use a CA the platform does not trust yet, ask the platform team to add it."
	}

	hasCert, hasKey := value("cert") != "", value("key") != ""
	switch {
	case hasCert && !hasKey:
		return "has a client certificate without its key. The connector needs both or neither."
	case hasKey && !hasCert:
		return "has a client key without its certificate. The connector needs both or neither."
	case hasCert && hasKey:
		// The cause is left out, because the message must not show the key.
		if _, err := tls.X509KeyPair(secret.Data["cert"], secret.Data["key"]); err != nil {
			return "has a client certificate and key that cannot be used together. " +
				"Both must be PEM, the key must not have a password, and it must belong to the certificate."
		}
	}
	return ""
}

// kafkaKeysProblem reports an unknown key before a missing one, because a
// wrong name ("user") is why the right one is missing.
func kafkaKeysProblem(data map[string][]byte) string {
	var unknown []string
	for key := range data {
		if !slices.Contains(kafkaSecretKeys, key) {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) > 0 {
		key := slices.Min(unknown)
		reads := "only sasl, username, password, tls, ca, cert and key"
		if hint, ok := kafkaKeyHints[key]; ok {
			reads = strconv.Quote(hint)
		}
		return fmt.Sprintf("has the key %q, which the connector does not read; it reads %s. "+
			"Open the Secret on the Secrets page and save it to fix its keys.", key, reads)
	}
	for _, key := range kafkaSecretKeys {
		if _, ok := data[key]; !ok {
			return fmt.Sprintf("has no %q key. Kafka credentials always have the keys sasl, username, password, tls, ca, cert and key. "+
				"Open the Secret on the Secrets page and save it once to add the missing keys.", key)
		}
	}
	return ""
}
