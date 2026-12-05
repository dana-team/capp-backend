// Package robottoken defines the robot token format. It imports nothing from
// this module, so both internal/auth and internal/authorization can use it.
//
// A token is capp_rbt_<id>_<secret>: <id> is 26 characters of lowercase base32
// naming the robot, <secret> is 32 random bytes in base64url without padding.
// The backend stores only sha256(<secret>), so nothing it keeps can be turned
// back into a token. Secret scanners can match tokens with
// `capp_rbt_[a-z2-7]{26}_[A-Za-z0-9_-]{43}`.
package robottoken

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"strings"
)

const (
	// Prefix starts every robot token. It routes the token to robot verification
	// before any identity provider runs, and lets secret scanners find leaks.
	Prefix = "capp_rbt_"
	// IDLength is the length of the base32 robot ID.
	IDLength     = 26
	secretLength = 43
	secretBytes  = 32
)

var idEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// ID is the deterministic ID of a robot. It is unique across clusters, so a
// token alone names its target, and two creates of one robot collide on it.
func ID(cluster, namespace, name string) string {
	sum := sha256.Sum256([]byte(cluster + "/" + namespace + "/" + name))
	return strings.ToLower(idEncoding.EncodeToString(sum[:16]))
}

// New returns a new token for the robot ID and the hash to store.
func New(id string) (token string, hash []byte, err error) {
	secret := make([]byte, secretBytes)
	if _, err := rand.Read(secret); err != nil {
		return "", nil, err
	}
	encoded := base64.RawURLEncoding.EncodeToString(secret)
	return Prefix + id + "_" + encoded, Hash(encoded), nil
}

// Hash is the stored form of a token's secret part. The secret has 256 bits of
// randomness, so a plain SHA-256 is enough and no slow hash is needed.
func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// Parse splits a token into its ID and secret. It accepts only the exact format
// New produces.
func Parse(token string) (id, secret string, ok bool) {
	rest, found := strings.CutPrefix(token, Prefix)
	if !found || len(rest) != IDLength+1+secretLength || rest[IDLength] != '_' {
		return "", "", false
	}
	id, secret = rest[:IDLength], rest[IDLength+1:]
	for _, r := range id {
		if (r < 'a' || r > 'z') && (r < '2' || r > '7') {
			return "", "", false
		}
	}
	decoded, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(decoded) != secretBytes {
		return "", "", false
	}
	return id, secret, true
}

// Is reports whether a bearer token claims to be a robot token. Any token with
// the prefix is handled as one, valid or not.
func Is(token string) bool { return strings.HasPrefix(token, Prefix) }
