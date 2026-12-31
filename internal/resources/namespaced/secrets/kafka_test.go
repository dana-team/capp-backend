package secrets

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/internal/apierrors"
	"github.com/dana-team/capp-backend/internal/resources/tracking/trackingtest"
	"github.com/dana-team/capp-backend/internal/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	k8serrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const kafkaType = "cfunc.dana.io/kafka-credentials"

const (
	noTLSKey = `Secret "s1" has no "tls" key. Kafka credentials always have the keys sasl, username, password, tls, ca, cert and key. ` +
		"Open the Secret on the Secrets page and save it once to add the missing keys."
	noKeys = `Secret "s1" has no "sasl" key. Kafka credentials always have the keys sasl, username, password, tls, ca, cert and key. ` +
		"Open the Secret on the Secrets page and save it once to add the missing keys."
	saslNone = `Secret "s1" has sasl "none", which the connector does not accept. ` +
		"For no SASL, set SASL to None in the Secret's form, which leaves sasl empty."
)

// kafkaData returns valid credentials with changes applied.
func kafkaData(changes map[string]string) map[string]string {
	data := map[string]string{
		"sasl": "scram_sha512", "username": "app", "password": "pa55word",
		"tls": "disable", "ca": "", "cert": "", "key": "",
	}
	maps.Copy(data, changes)
	return data
}

// kafkaDataWithoutTLS lacks the tls key, which is not the same as an empty one.
func kafkaDataWithoutTLS() map[string]string {
	data := kafkaData(nil)
	delete(data, "tls")
	return data
}

// storedSecret is s1 in ns1, as the cluster holds it.
func storedSecret(secretType string, data map[string]string) *corev1.Secret {
	secret := managedSecret("s1", "ns1")
	secret.Type = corev1.SecretType(secretType)
	secret.Data = make(map[string][]byte, len(data))
	for key, value := range data {
		secret.Data[key] = []byte(value)
	}
	return secret
}

func readS1(t *testing.T, k8sClient client.Client) (*corev1.Secret, error) {
	t.Helper()
	secret := &corev1.Secret{}
	err := k8sClient.Get(t.Context(), client.ObjectKey{Namespace: "ns1", Name: "s1"}, secret)
	return secret, err
}

func errorMessage(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Err apierrors.APIError `json:"error"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body), w.Body.String())
	return body.Err.Message
}

// Which credentials are valid is tested in queuekinds. These tables test that
// the routes ask, and that a refused Secret is not written.
func TestCreate_KafkaCredentials(t *testing.T) {
	tests := []struct {
		name       string
		secretType string
		data       map[string]string
		wantErr    string // empty: created
	}{
		{name: "valid", secretType: kafkaType, data: kafkaData(nil)},
		{name: "missing key", secretType: kafkaType, data: kafkaDataWithoutTLS(), wantErr: noTLSKey},
		{name: "value the connector refuses", secretType: kafkaType, data: kafkaData(map[string]string{"sasl": "none"}), wantErr: saslNone},
		{name: "no data", secretType: kafkaType, wantErr: noKeys},
		{name: "the same keys in an Opaque Secret", secretType: "Opaque", data: kafkaDataWithoutTLS()},
		{name: "the same keys without a type", data: kafkaDataWithoutTLS()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k8sClient := testutil.FakeClient(t)

			w := testutil.NewEngineHelper(t, k8sClient, New()).PostJSON("/namespaces/ns1/secrets",
				SecretRequest{Name: "s1", Type: tt.secretType, Data: tt.data})

			stored, err := readS1(t, k8sClient)
			if tt.wantErr != "" {
				require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
				assert.Equal(t, tt.wantErr, errorMessage(t, w))
				assert.True(t, k8serrors.IsNotFound(err), "a refused Secret must not be created")
				return
			}
			require.Equal(t, http.StatusCreated, w.Code, w.Body.String())
			require.NoError(t, err)
			assert.Equal(t, tt.data, bytesToStringMap(stored.Data))
		})
	}
}

func TestUpdate_KafkaCredentials(t *testing.T) {
	unmanaged := storedSecret(kafkaType, kafkaData(nil))
	unmanaged.Labels = nil

	tests := []struct {
		name     string
		stored   *corev1.Secret
		data     map[string]string
		wantCode int
		wantErr  string // checked for a 400
	}{
		{
			name: "new password", stored: storedSecret(kafkaType, kafkaData(nil)),
			data: kafkaData(map[string]string{"password": "n3w"}), wantCode: http.StatusOK,
		},
		{
			name: "missing key", stored: storedSecret(kafkaType, kafkaData(nil)),
			data: kafkaDataWithoutTLS(), wantCode: http.StatusBadRequest, wantErr: noTLSKey,
		},
		{
			name: "value the connector refuses", stored: storedSecret(kafkaType, kafkaData(nil)),
			data: kafkaData(map[string]string{"sasl": "none"}), wantCode: http.StatusBadRequest, wantErr: saslNone,
		},
		{
			name: "no data", stored: storedSecret(kafkaType, kafkaData(nil)),
			wantCode: http.StatusBadRequest, wantErr: noKeys,
		},
		{
			// The messages tell users to fix a Secret by saving it.
			name: "repairs a Secret that kubectl broke", stored: storedSecret(kafkaType, kafkaDataWithoutTLS()),
			data: kafkaData(nil), wantCode: http.StatusOK,
		},
		{
			name: "the same keys in an Opaque Secret", stored: storedSecret("Opaque", kafkaData(nil)),
			data: kafkaDataWithoutTLS(), wantCode: http.StatusOK,
		},
		{
			name: "a Secret Capp does not manage stays hidden", stored: unmanaged,
			data: kafkaDataWithoutTLS(), wantCode: http.StatusNotFound,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			k8sClient := testutil.FakeClient(t, tt.stored)
			before, err := readS1(t, k8sClient)
			require.NoError(t, err)

			w := testutil.NewEngineHelper(t, k8sClient, New()).PutJSON("/namespaces/ns1/secrets/s1",
				SecretUpdateRequest{Data: tt.data})

			require.Equal(t, tt.wantCode, w.Code, w.Body.String())
			after, err := readS1(t, k8sClient)
			require.NoError(t, err)
			if tt.wantCode == http.StatusOK {
				assert.Equal(t, tt.data, bytesToStringMap(after.Data))
				return
			}
			assert.Equal(t, before, after, "a refused request must not change the Secret")
			if tt.wantErr != "" {
				assert.Equal(t, tt.wantErr, errorMessage(t, w))
			}
		})
	}
}

// Broken credentials are refused first. Otherwise the user would have to choose
// what to do with the drift, and only then learn that the data is wrong.
func TestUpdate_KafkaCredentialsCheckedBeforeDrift(t *testing.T) {
	const listPath = "/api/v1/clusters/c1/namespaces/ns1/secrets"
	k8sClient := testutil.FakeClient(t)
	tracker, _ := trackingtest.New(t)
	e := trackingtest.Engine(t, k8sClient, New().WithTracker(tracker))
	w := e.PostJSON(listPath, SecretRequest{Name: "s1", Type: kafkaType, Data: kafkaData(nil)})
	require.Equal(t, http.StatusCreated, w.Code, w.Body.String())

	secret, err := readS1(t, k8sClient)
	require.NoError(t, err)
	secret.Data["password"] = []byte("changed with kubectl")
	require.NoError(t, k8sClient.Update(t.Context(), secret))

	w = e.PutJSON(listPath+"/s1", SecretUpdateRequest{Data: kafkaData(nil)})
	require.Equal(t, http.StatusConflict, w.Code, "valid credentials still meet the drift: %s", w.Body.String())

	w = e.PutJSON(listPath+"/s1", SecretUpdateRequest{Data: kafkaDataWithoutTLS()})
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	assert.Equal(t, noTLSKey, errorMessage(t, w))
}
