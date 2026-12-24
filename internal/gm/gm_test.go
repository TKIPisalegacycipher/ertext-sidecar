package gm

import (
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

var _ Client = (*libgmClient)(nil)

func TestFactoryFreshAndRoundTrip(t *testing.T) {
	f := NewFactory(zerolog.Nop())
	fresh, err := f(nil)
	require.NoError(t, err)
	blob, err := fresh.SessionBlob()
	require.NoError(t, err)
	require.Contains(t, string(blob), "request_crypto") // NewAuthData filled the pairing keys

	again, err := f(blob)
	require.NoError(t, err)
	blob2, err := again.SessionBlob()
	require.NoError(t, err)
	require.JSONEq(t, string(blob), string(blob2))
}

func TestFactoryRejectsGarbage(t *testing.T) {
	_, err := NewFactory(zerolog.Nop())([]byte("not json"))
	require.Error(t, err)
}

func TestLibgmVersionNonEmpty(t *testing.T) {
	require.NotEmpty(t, LibgmVersion())
}

func TestLibgmLevelCappedAtError(t *testing.T) {
	for _, l := range []zerolog.Level{zerolog.TraceLevel, zerolog.DebugLevel, zerolog.InfoLevel, zerolog.WarnLevel, zerolog.ErrorLevel} {
		require.Equal(t, zerolog.ErrorLevel, libgmLevel(l), l.String())
	}
	require.Equal(t, zerolog.FatalLevel, libgmLevel(zerolog.FatalLevel))
	require.Equal(t, zerolog.Disabled, libgmLevel(zerolog.Disabled))
}

// Uploads run on their own client, which must keep using the session's tokens as they refresh, and
// must leave the time limit to the caller.
func TestUploadClient(t *testing.T) {
	c, err := NewFactory(zerolog.Nop())(nil)
	require.NoError(t, err)
	lc := c.(*libgmClient)
	require.Same(t, lc.AuthData, lc.up.AuthData)
	require.Zero(t, uploadSettings().Compile().Timeout)
}
