package auth_test

import (
	"net/http/httptest"
	"testing"

	"github.com/dana-team/capp-backend/internal/auth"
	"github.com/stretchr/testify/require"
)

func TestRequestRobotToken(t *testing.T) {
	const token = "capp_rbt_aaaaaaaaaaaaaaaaaaaaaaaaaa_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, tc := range []struct {
		header  string
		token   string
		claimed bool
	}{
		{header: "Bearer " + token, token: token, claimed: true},
		{header: "bearer " + token, token: token, claimed: true},
		{header: "BEARER   " + token + "  ", token: token, claimed: true},
		{header: "Basic " + token, claimed: true},
		{header: "Bearer x" + token, claimed: true},
		{header: token, claimed: true},
		{header: "Bearer user-token"},
		{header: ""},
	} {
		t.Run(tc.header, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.Header.Set("Authorization", tc.header)
			got, claimed := auth.RequestRobotToken(r)
			require.Equal(t, tc.claimed, claimed)
			require.Equal(t, tc.token, got)
		})
	}
}
