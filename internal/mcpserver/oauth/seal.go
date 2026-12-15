package oauth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// errSealed is returned for any value that cannot be opened: tampered,
// sealed for another purpose, sealed with another key, or expired. The
// cause is not told apart on purpose.
var errSealed = errors.New("invalid or expired value")

// sealer encrypts the OAuth state capp-mcp hands out (client IDs, pending
// logins, authorization codes, refresh tokens) so that any replica can open
// what another issued. capp-mcp scales on Knative, often to zero, so the
// authorize, callback and token requests of one login routinely reach
// different pods; nothing is kept in memory or in a store.
type sealer struct {
	aead cipher.AEAD
	now  func() time.Time
}

func newSealer(key []byte) (*sealer, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("oauth key must be 32 bytes, got %d", len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &sealer{aead: aead, now: time.Now}, nil
}

type envelope struct {
	// Exp is the Unix expiry; 0 means the value does not expire.
	Exp  int64           `json:"e,omitempty"`
	Data json.RawMessage `json:"d"`
}

// seal encrypts v for purpose. The purpose is authenticated data, so a value
// sealed as one kind (say a client ID) can never be opened as another (an
// authorization code). ttl 0 means no expiry.
func (s *sealer) seal(purpose string, v any, ttl time.Duration) (string, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	env := envelope{Data: data}
	if ttl > 0 {
		env.Exp = s.now().Add(ttl).Unix()
	}
	plain, err := json.Marshal(env)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, s.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	out := s.aead.Seal(nonce, nonce, plain, []byte(purpose))
	return base64.RawURLEncoding.EncodeToString(out), nil
}

// open decrypts a value sealed for purpose into v.
func (s *sealer) open(purpose, sealed string, v any) error {
	raw, err := base64.RawURLEncoding.DecodeString(sealed)
	if err != nil || len(raw) < s.aead.NonceSize() {
		return errSealed
	}
	nonce, ct := raw[:s.aead.NonceSize()], raw[s.aead.NonceSize():]
	plain, err := s.aead.Open(nil, nonce, ct, []byte(purpose))
	if err != nil {
		return errSealed
	}
	var env envelope
	if err := json.Unmarshal(plain, &env); err != nil {
		return errSealed
	}
	if env.Exp != 0 && s.now().Unix() >= env.Exp {
		return errSealed
	}
	if err := json.Unmarshal(env.Data, v); err != nil {
		return errSealed
	}
	return nil
}
