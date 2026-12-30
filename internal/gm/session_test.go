package gm

import (
	"net/http"
	"os"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

// oldSession is a session saved by libgm b580a1a (2026-11-12), with made-up keys and values. A
// session a user already has must load after every libgm bump: failing here means unpairing them.
func oldSession(t *testing.T) (*libgmClient, []byte) {
	t.Helper()
	blob, err := os.ReadFile("testdata/session-libgm-b580a1a.json")
	require.NoError(t, err)
	c, err := NewFactory(zerolog.Nop())(blob)
	require.NoError(t, err)
	return c.(*libgmClient), blob
}

func TestSessionFromAnOlderLibgmLoadsWhole(t *testing.T) {
	c, blob := oldSession(t)
	require.True(t, c.AuthData.IsGoogleAccount())
	require.True(t, c.AuthData.HasCookies())
	require.NotNil(t, c.AuthData.Browser)
	require.NotEmpty(t, c.AuthData.TachyonAuthToken)
	_, err := c.AuthData.RefreshKey.GetPublicKey()
	require.NoError(t, err)
	again, err := c.SessionBlob()
	require.NoError(t, err)
	require.JSONEq(t, string(blob), string(again), "nothing lost or changed")
}

func setCookies(cookies ...string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Set-Cookie": cookies}}
}

func TestSessionBlobHoldsCookiesGoogleChanged(t *testing.T) {
	c, _ := oldSession(t)
	require.True(t, c.AuthData.UpdateCookiesFromResponse(setCookies("SIDCC=rotated; Path=/")).Changed)
	blob, err := c.SessionBlob()
	require.NoError(t, err)
	saved, err := NewFactory(zerolog.Nop())(blob)
	require.NoError(t, err)
	cookies := saved.(*libgmClient).AuthData.Cookies
	require.Equal(t, "rotated", cookies["SIDCC"])
	require.Equal(t, "a", cookies["SID"], "the rest stay")
}

// A response that signs the browser out must not end up in the saved session.
func TestSessionBlobKeepsRequiredCookiesARejectedResponseRemoved(t *testing.T) {
	c, blob := oldSession(t)
	require.True(t, c.AuthData.UpdateCookiesFromResponse(setCookies("SID=; Max-Age=0")).Rejected)
	again, err := c.SessionBlob()
	require.NoError(t, err)
	require.JSONEq(t, string(blob), string(again))
}
