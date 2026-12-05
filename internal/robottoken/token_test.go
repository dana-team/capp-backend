package robottoken_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/dana-team/capp-backend/internal/robottoken"
	"github.com/stretchr/testify/require"
)

// scannerPattern is the regex the package documentation gives secret scanners.
var scannerPattern = regexp.MustCompile(`^capp_rbt_[a-z2-7]{26}_[A-Za-z0-9_-]{43}$`)

func TestNewAndParse(t *testing.T) {
	id := robottoken.ID("prod", "team-a", "deployer")
	require.Len(t, id, robottoken.IDLength)
	require.Equal(t, id, robottoken.ID("prod", "team-a", "deployer"), "IDs are deterministic")
	require.NotEqual(t, id, robottoken.ID("staging", "team-a", "deployer"), "IDs differ across clusters")

	token, hash, err := robottoken.New(id)
	require.NoError(t, err)
	require.Regexp(t, scannerPattern, token)
	require.True(t, robottoken.Is(token))
	gotID, secret, ok := robottoken.Parse(token)
	require.True(t, ok)
	require.Equal(t, id, gotID)
	require.Equal(t, hash, robottoken.Hash(secret))
	require.NotContains(t, token, string(hash))

	again, _, err := robottoken.New(id)
	require.NoError(t, err)
	require.NotEqual(t, token, again, "each token has a fresh secret")
}

func TestParseRejects(t *testing.T) {
	token, _, err := robottoken.New(robottoken.ID("c", "n", "r"))
	require.NoError(t, err)
	id, secret, _ := robottoken.Parse(token)
	for name, bad := range map[string]string{
		"empty":            "",
		"prefix only":      robottoken.Prefix,
		"no prefix":        strings.TrimPrefix(token, robottoken.Prefix),
		"short secret":     token[:len(token)-1],
		"long secret":      token + "A",
		"uppercase id":     robottoken.Prefix + strings.ToUpper(id) + "_" + secret,
		"bad id alphabet":  robottoken.Prefix + "0" + id[1:] + "_" + secret,
		"wrong separator":  robottoken.Prefix + id + "-" + secret,
		"bad secret chars": robottoken.Prefix + id + "_" + "+" + secret[1:],
		"jwt":              "eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ4In0.sig",
	} {
		t.Run(name, func(t *testing.T) {
			_, _, ok := robottoken.Parse(bad)
			require.False(t, ok)
		})
	}
}
