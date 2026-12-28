package queuekinds_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"maps"
	"math/big"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/resources/namespaced/cfunc/queuekinds"
	api "github.com/dana-team/capp-backend/pkg/api/cfunc"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const kafkaSecretType = "cfunc.dana.io/kafka-credentials"

// kafkaKind returns the Kafka kind. It does not stop the test when the kind is
// not registered; TestEveryKindIsImplemented covers that.
func kafkaKind() queuekinds.Kind {
	kind, _ := queuekinds.Get(api.QueueKindKafka)
	return kind
}

// minimalTrigger has only what a request must send.
func minimalTrigger() api.QueueTrigger {
	return api.QueueTrigger{
		Kind:  api.QueueKindKafka,
		Topic: "orders",
		Kafka: &api.KafkaQueue{BootstrapServers: []string{"kafka-1.example:9092"}},
	}
}

// fullTrigger sets every field, each to something other than its default.
func fullTrigger() api.QueueTrigger {
	return api.QueueTrigger{
		Kind:                   api.QueueKindKafka,
		Topic:                  "orders",
		ErrorTopic:             "orders-dlq",
		ResponseTopic:          "orders-done",
		ContentType:            "text/plain",
		MaxRetries:             new(5),
		Secret:                 "kafka-creds",
		MinReplicas:            new(2),
		MaxReplicas:            new(4),
		PollingIntervalSeconds: new(15),
		CooldownPeriodSeconds:  new(60),
		Kafka: &api.KafkaQueue{
			BootstrapServers:  []string{"kafka-1.example:9092", "kafka-2.example:9093"},
			ConsumerGroup:     "my-group",
			OffsetResetPolicy: "latest",
			LagThreshold:      new(50),
		},
	}
}

func TestKafkaValidate(t *testing.T) {
	servers := func(entries ...string) func(*api.QueueTrigger) {
		return func(q *api.QueueTrigger) { q.Kafka.BootstrapServers = entries }
	}
	group := func(name string) func(*api.QueueTrigger) {
		return func(q *api.QueueTrigger) { q.Kafka.ConsumerGroup = name }
	}
	for _, tc := range []struct {
		name   string
		mutate func(*api.QueueTrigger)
		// errContain is part of the message; empty means valid.
		errContain string
	}{
		{name: "required fields only"},
		{name: "every field", mutate: func(q *api.QueueTrigger) { *q = fullTrigger() }},

		// Topics.
		{name: "topic with every allowed character", mutate: func(q *api.QueueTrigger) { q.Topic = "Team_A.orders-v2" }},
		{name: "longest topic", mutate: func(q *api.QueueTrigger) { q.Topic = strings.Repeat("a", 249) }},
		{name: "no topic", mutate: func(q *api.QueueTrigger) { q.Topic = "" }, errContain: "topic is required"},
		{name: "topic too long", mutate: func(q *api.QueueTrigger) { q.Topic = strings.Repeat("a", 250) }, errContain: "249"},
		{name: "topic with a slash", mutate: func(q *api.QueueTrigger) { q.Topic = "team/orders" }, errContain: `topic "team/orders"`},
		{name: "topic that is a dot", mutate: func(q *api.QueueTrigger) { q.Topic = "." }, errContain: `topic "."`},
		{name: "error topic that is two dots", mutate: func(q *api.QueueTrigger) { q.ErrorTopic = ".." }, errContain: `error topic ".."`},
		{name: "topic that starts with dots", mutate: func(q *api.QueueTrigger) { q.Topic = "..orders" }},
		{name: "topic list", mutate: func(q *api.QueueTrigger) { q.Topic = "orders,returns" }, errContain: `topic "orders,returns"`},
		{name: "bad error topic", mutate: func(q *api.QueueTrigger) { q.ErrorTopic = "orders dlq" }, errContain: `error topic "orders dlq"`},
		{name: "bad response topic", mutate: func(q *api.QueueTrigger) { q.ResponseTopic = "orders:done" }, errContain: `response topic "orders:done"`},
		{
			name:       "error topic is the topic",
			mutate:     func(q *api.QueueTrigger) { q.ErrorTopic = "orders" },
			errContain: "the error topic must differ from the topic, or a failed message would be read again forever.",
		},
		{
			name:       "response topic is the topic",
			mutate:     func(q *api.QueueTrigger) { q.ResponseTopic = "orders" },
			errContain: "the response topic must differ from the topic",
		},

		// Brokers.
		{name: "no kafka block", mutate: func(q *api.QueueTrigger) { q.Kafka = nil }, errContain: "kafka"},
		{name: "lowest and highest port", mutate: servers("a.example:1", "b.example:65535")},
		{name: "IP addresses", mutate: servers("10.0.0.1:9092", "[fd00::1]:9092")},
		{name: "no server", mutate: servers(), errContain: "bootstrapServers"},
		{name: "server without a port", mutate: servers("a.example"), errContain: `"a.example"`},
		{name: "server without a host", mutate: servers(":9092"), errContain: `":9092"`},
		{name: "port 0", mutate: servers("a.example:0"), errContain: `"a.example:0"`},
		{name: "port too high", mutate: servers("a.example:65536"), errContain: `"a.example:65536"`},
		{name: "port that is a name", mutate: servers("a.example:kafka"), errContain: `"a.example:kafka"`},
		{name: "server that is a URL", mutate: servers("https://a.example:9092"), errContain: `"https://a.example:9092"`},
		{name: "only the second server is bad", mutate: servers("a.example:9092", "b.example"), errContain: `"b.example"`},
		// The servers are stored joined with commas, so this would come back as
		// two entries.
		{name: "two servers in one entry", mutate: servers("a,b.example:9092"), errContain: `"a,b.example:9092"`},

		// The consumer group. Kubernetes expands $ in the connector's variables
		// and KEDA does not, so the two would use different groups.
		{name: "default consumer group sent back", mutate: group("prod.team-a.shop.orders")},
		{name: "longest consumer group", mutate: group(strings.Repeat("g", 249))},
		{name: "consumer group too long", mutate: group(strings.Repeat("g", 250)), errContain: "249"},
		{name: "consumer group with a variable", mutate: group("team$(HOME)"), errContain: `kafka.consumerGroup "team$(HOME)"`},
		{name: "blank consumer group", mutate: group(" "), errContain: `kafka.consumerGroup " "`},

		// Where a group starts.
		{name: "earliest that scales to zero", mutate: func(q *api.QueueTrigger) {
			q.Kafka.OffsetResetPolicy, q.MinReplicas = "earliest", new(0)
		}},
		{name: "latest with the default replicas", mutate: func(q *api.QueueTrigger) { q.Kafka.OffsetResetPolicy = "latest" }},
		{
			name: "latest that scales to zero",
			mutate: func(q *api.QueueTrigger) {
				q.Kafka.OffsetResetPolicy, q.MinReplicas = "latest", new(0)
			},
			errContain: `offset reset "latest" needs at least 1 replica. When the trigger sits at 0 replicas for days, ` +
				`Kafka can forget where it stopped, and "latest" then skips every message that arrived meanwhile. ` +
				`Use "earliest", or set minimum replicas to 1.`,
		},
		{name: "unknown offset reset", mutate: func(q *api.QueueTrigger) { q.Kafka.OffsetResetPolicy = "newest" }, errContain: `"newest"`},

		{name: "lowest lag threshold", mutate: func(q *api.QueueTrigger) { q.Kafka.LagThreshold = new(1) }},
		{name: "lag threshold 0", mutate: func(q *api.QueueTrigger) { q.Kafka.LagThreshold = new(0) }, errContain: "lagThreshold"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := minimalTrigger()
			if tc.mutate != nil {
				tc.mutate(&q)
			}
			requireMessage(t, kafkaKind().Validate(q), tc.errContain)
		})
	}
}

func TestKafkaDefault(t *testing.T) {
	for _, tc := range []struct {
		name string
		give api.QueueTrigger
		want api.KafkaQueue
	}{
		{
			name: "fills what the request leaves out",
			give: minimalTrigger(),
			want: api.KafkaQueue{
				BootstrapServers:  []string{"kafka-1.example:9092"},
				ConsumerGroup:     "prod.team-a.shop.orders",
				OffsetResetPolicy: "earliest",
				LagThreshold:      new(10),
			},
		},
		{name: "keeps what the request sets", give: fullTrigger(), want: *fullTrigger().Kafka},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.give
			kafkaKind().Default(&got, "prod", "team-a", "shop", "orders")

			// The fields every kind shares are the caller's to default.
			want := tc.give
			want.Kafka = &tc.want
			assert.Equal(t, want, got)
		})
	}
}

// Two triggers with one group split the messages between them, so the default
// must differ whenever any of the names does. All of them may hold hyphens.
func TestKafkaDefault_GroupsNeverMeet(t *testing.T) {
	seen := map[string][4]string{}
	for _, names := range [][4]string{
		{"prod", "team", "a-shop", "orders"},
		{"prod", "team-a", "shop", "orders"},
		{"prod", "team-a", "shop-orders", "new"},
		{"prod", "team-a", "shop", "orders-new"},
		{"dr", "team-a", "shop", "orders"},
	} {
		q := minimalTrigger()
		kafkaKind().Default(&q, names[0], names[1], names[2], names[3])
		group := q.Kafka.ConsumerGroup
		assert.NotContains(t, seen, group, "%v and %v share a group", names, seen[group])
		seen[group] = names
	}
}

func TestKafkaMetadata(t *testing.T) {
	defaulted := minimalTrigger()
	defaulted.Kafka.ConsumerGroup = "g"
	defaulted.Kafka.OffsetResetPolicy = "earliest"
	defaulted.Kafka.LagThreshold = new(10)

	for _, tc := range []struct {
		name    string
		trigger api.QueueTrigger
		want    map[string]string
	}{
		{
			name: "defaults", trigger: defaulted,
			want: map[string]string{
				"bootstrapServers": "kafka-1.example:9092", "consumerGroup": "g",
				"offsetResetPolicy": "earliest", "lagThreshold": "10",
				"kafkaTopic": "orders", "topicFromEnv": "KAFKA_TOPIC",
			},
		},
		{
			// Exactly the same six keys. KEDA reads the topic through the last two;
			// a key named topic breaks every later update in Fission.
			name: "every field", trigger: fullTrigger(),
			want: map[string]string{
				"bootstrapServers": "kafka-1.example:9092,kafka-2.example:9093", "consumerGroup": "my-group",
				"offsetResetPolicy": "latest", "lagThreshold": "50",
				"kafkaTopic": "orders", "topicFromEnv": "KAFKA_TOPIC",
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			metadata := kafkaKind().Metadata(tc.trigger)
			assert.Equal(t, tc.want, metadata)

			got := tc.trigger
			got.Kafka = nil
			kafkaKind().FromMetadata(metadata, &got)
			assert.Equal(t, tc.trigger, got, "reading the metadata back must give the same trigger")
		})
	}
}

// A trigger made with the fission CLI can hold anything. Without an offset
// policy, the connector and KEDA both use latest.
func TestKafkaFromMetadata_Foreign(t *testing.T) {
	for _, tc := range []struct {
		name     string
		metadata map[string]string
		want     api.KafkaQueue
	}{
		{name: "no metadata", want: api.KafkaQueue{BootstrapServers: []string{}, OffsetResetPolicy: "latest"}},
		{
			name:     "only some keys, and an unknown one",
			metadata: map[string]string{"bootstrapServers": "a.example:9092", "version": "2.0.0"},
			want:     api.KafkaQueue{BootstrapServers: []string{"a.example:9092"}, OffsetResetPolicy: "latest"},
		},
		{
			name:     "lag threshold that is not a number",
			metadata: map[string]string{"bootstrapServers": "a.example:9092", "consumerGroup": "g", "lagThreshold": "many"},
			want:     api.KafkaQueue{BootstrapServers: []string{"a.example:9092"}, ConsumerGroup: "g", OffsetResetPolicy: "latest"},
		},
		{
			// Validate refuses such entries, so the response could not be sent back.
			name:     "spaces and an empty entry in the servers",
			metadata: map[string]string{"bootstrapServers": "a.example:9092, b.example:9092,", "offsetResetPolicy": "earliest"},
			want:     api.KafkaQueue{BootstrapServers: []string{"a.example:9092", "b.example:9092"}, OffsetResetPolicy: "earliest"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := api.QueueTrigger{Kind: api.QueueKindKafka, Topic: "orders"}
			kafkaKind().FromMetadata(tc.metadata, &q)
			assert.Equal(t, api.QueueTrigger{Kind: api.QueueKindKafka, Topic: "orders", Kafka: &tc.want}, q)
		})
	}
}

func TestKafkaSecretType(t *testing.T) {
	assert.Equal(t, kafkaSecretType, kafkaKind().SecretType())
}

func TestKafkaCheckSecret(t *testing.T) {
	const password = "hunter2-do-not-show"
	cert, key := clientCertificate(t)
	_, otherKey := clientCertificate(t)
	const unusablePair = "has a client certificate and key that cannot be used together. " +
		"Both must be PEM, the key must not have a password, and it must belong to the certificate."
	const caSet = "has a CA certificate, and ca must be empty: with one set, the connector accepts any broker certificate. " +
		"Leave it empty. If your brokers use a CA the platform does not trust yet, ask the platform team to add it."
	// scram is a valid Secret with SASL and TLS off.
	scram := map[string]string{
		"sasl": "scram_sha512", "username": "app", "password": password,
		"tls": "disable", "ca": "", "cert": "", "key": "",
	}
	// with returns scram with some keys changed.
	with := func(changes map[string]string) map[string]string {
		data := maps.Clone(scram)
		maps.Copy(data, changes)
		return data
	}
	without := func(key string) map[string]string {
		data := maps.Clone(scram)
		delete(data, key)
		return data
	}

	for _, tc := range []struct {
		name       string
		secretType string // default kafkaSecretType
		data       map[string]string
		// errContain is part of the message; empty means valid.
		errContain string
	}{
		{name: "SCRAM-SHA-512", data: scram},
		{name: "SCRAM-SHA-256", data: with(map[string]string{"sasl": "scram_sha256"})},
		{name: "PLAIN", data: with(map[string]string{"sasl": "plaintext"})},
		{name: "no SASL", data: with(map[string]string{"sasl": "", "username": "", "password": ""})},
		{name: "TLS with the system CAs", data: with(map[string]string{"tls": "enable"})},
		{name: "TLS with a client certificate", data: with(map[string]string{"tls": "enable", "cert": cert, "key": key})},

		{
			name: "another type", secretType: "Opaque", data: scram,
			errContain: "is not a Kafka credentials Secret, so the connector would not find its login in it. " +
				"Pick a Kafka credentials Secret, or create one on the Secrets page with the type Kafka credentials.",
		},
		{
			name: "no tls key", data: without("tls"),
			errContain: `has no "tls" key. Kafka credentials always have the keys sasl, username, password, tls, ca, cert and key. ` +
				"Open the Secret on the Secrets page and save it once to add the missing keys.",
		},
		{name: "no sasl key", data: without("sasl"), errContain: `has no "sasl" key`},
		{name: "no username key", data: without("username"), errContain: `has no "username" key`},
		{name: "no password key", data: without("password"), errContain: `has no "password" key`},
		{name: "no ca key", data: without("ca"), errContain: `has no "ca" key`},
		{name: "no cert key", data: without("cert"), errContain: `has no "cert" key`},
		{name: "no private key entry", data: without("key"), errContain: `has no "key" key`},
		{name: "no keys at all", errContain: `has no "sasl" key`},
		{
			// The unknown key explains the missing one, so it is reported first.
			name: "user in place of username",
			data: map[string]string{
				"sasl": "scram_sha512", "user": "app", "password": password, "tls": "disable", "ca": "", "cert": "", "key": "",
			},
			errContain: `has the key "user", which the connector does not read; it reads "username". ` +
				"Open the Secret on the Secrets page and save it to fix its keys.",
		},
		{
			name: "old KafkaSource mechanism key", data: with(map[string]string{"sasl.mechanism": "SCRAM-SHA-512"}),
			errContain: `has the key "sasl.mechanism", which the connector does not read; it reads "sasl".`,
		},
		{
			name: "key that resembles nothing", data: with(map[string]string{"note": "x"}),
			errContain: `has the key "note", which the connector does not read`,
		},
		{
			name: "sasl none", data: with(map[string]string{"sasl": "none"}),
			errContain: `has sasl "none", which the connector does not accept. ` +
				"For no SASL, set SASL to None in the Secret's form, which leaves sasl empty.",
		},
		{
			name: "sasl spelled as Kafka does", data: with(map[string]string{"sasl": "SCRAM-SHA-256"}),
			errContain: `has sasl "SCRAM-SHA-256"; use plaintext, scram_sha256 or scram_sha512.`,
		},
		{
			// kubectl create secret --from-file keeps the line end.
			name: "sasl with a line end", data: with(map[string]string{"sasl": "scram_sha512\n"}),
			errContain: `has sasl "scram_sha512\n"; use`,
		},
		{name: "SASL without a username", data: with(map[string]string{"username": ""}), errContain: "username"},
		{name: "SASL without a password", data: with(map[string]string{"password": ""}), errContain: "password"},
		{
			name: "empty tls", data: with(map[string]string{"tls": ""}),
			errContain: "has an empty tls value, which the autoscaler does not accept. " +
				`Turn TLS on or off in the Secret's form, which writes "enable" or "disable".`,
		},
		{name: "tls true", data: with(map[string]string{"tls": "true"}), errContain: `has tls "true"`},
		{
			name: "certificate without its key", data: with(map[string]string{"tls": "enable", "cert": "CERT"}),
			errContain: "has a client certificate without its key. The connector needs both or neither.",
		},
		{
			name: "key without its certificate", data: with(map[string]string{"tls": "enable", "key": "KEY"}),
			errContain: "has a client key without its certificate. The connector needs both or neither.",
		},
		{
			name: "certificate and key that are not PEM", data: with(map[string]string{"tls": "enable", "cert": "junk", "key": "junk"}),
			errContain: unusablePair,
		},
		{
			name: "key of another certificate", data: with(map[string]string{"tls": "enable", "cert": cert, "key": otherKey}),
			errContain: unusablePair,
		},

		// With a CA, the connector stops verifying the broker.
		{name: "CA with TLS", data: with(map[string]string{"tls": "enable", "ca": cert}), errContain: caSet},
		{name: "CA without TLS", data: with(map[string]string{"ca": cert}), errContain: caSet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "kafka-creds", Namespace: "team-a"},
				Type:       kafkaSecretType,
				Data:       map[string][]byte{},
			}
			if tc.secretType != "" {
				secret.Type = corev1.SecretType(tc.secretType)
			}
			for key, value := range tc.data {
				secret.Data[key] = []byte(value)
			}

			err := kafkaKind().CheckSecret(secret)

			requireMessage(t, err, tc.errContain)
			if err != nil {
				// The secrets routes send the message as it is.
				assert.True(t, strings.HasPrefix(err.Error(), `Secret "kafka-creds" `), err.Error())
				assert.NotContains(t, err.Error(), password)
				assert.NotContains(t, err.Error(), "PRIVATE KEY")
			}
		})
	}
}

// requireMessage checks that err says errContain, or that there is no error
// when errContain is empty.
func requireMessage(t *testing.T, err error, errContain string) {
	t.Helper()
	if errContain == "" {
		require.NoError(t, err)
		return
	}
	require.ErrorContains(t, err, errContain)
}

// clientCertificate returns a self-signed certificate and its key, as PEM.
func clientCertificate(t *testing.T) (cert, key string) {
	t.Helper()
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := &x509.Certificate{SerialNumber: big.NewInt(1)}
	der, err := x509.CreateCertificate(rand.Reader, template, template, private.Public(), private)
	require.NoError(t, err)
	keyDER, err := x509.MarshalPKCS8PrivateKey(private)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}))
}
