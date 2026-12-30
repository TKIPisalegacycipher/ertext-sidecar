package gm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/util/exhttp"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
)

// toServer sends libgm's requests, whose Google URLs are constants, to a local server instead.
type toServer struct {
	to   *url.URL
	next http.RoundTripper
}

func (s toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host, r.Host = s.to.Scheme, s.to.Host, ""
	return s.next.RoundTrip(r)
}

// libgm's real sender and its retry on 5xx, against a local server: never Google.
func TestResendMessagePostsOnceWhenTheServerFails(t *testing.T) {
	var posts, status atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		posts.Add(1)
		w.Header().Set("Content-Type", libgm.ContentTypePBLite)
		w.WriteHeader(int(status.Load()))
		_, _ = w.Write([]byte("[]"))
	}))
	defer srv.Close()
	to, err := url.Parse(srv.URL)
	require.NoError(t, err)

	settings := exhttp.SensibleClientSettings
	settings.TransportOverride = func(exhttp.ClientSettings) http.RoundTripper {
		return toServer{to, srv.Client().Transport}
	}
	c := &libgmClient{Client: libgm.NewClient(libgm.NewAuthData(), nil, zerolog.Nop(), guardedSettings(settings))}
	resend := func() error {
		return c.ResendMessage(context.Background(), &gmext.ResendMessageRequest{MessageId: "m"})
	}

	status.Store(http.StatusOK)
	require.NoError(t, resend())
	require.NoError(t, resend(), "the limit is per request, not per client")
	require.EqualValues(t, 2, posts.Load())

	posts.Store(0)
	status.Store(http.StatusInternalServerError)
	require.ErrorIs(t, resend(), ErrRepeatBlocked)
	require.EqualValues(t, 1, posts.Load())
}

func TestMainClientHasTheOnePostGuard(t *testing.T) {
	require.IsType(t, onePostTransport{}, mainClientSettings().Compile().Transport)
}
