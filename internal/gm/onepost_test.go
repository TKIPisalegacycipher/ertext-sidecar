package gm

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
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

// The client NewFactory builds has the guard: mainClientSettings alone doesn't show that it is used.
// Every connection goes to a local server, whatever the URL's host, so this never reaches Google.
func TestFactoryClientPostsAResendOnce(t *testing.T) {
	var posts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		posts.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	c, err := NewFactory(zerolog.Nop())(nil)
	require.NoError(t, err)

	// libgm keeps its HTTP client unexported.
	field := reflect.ValueOf(c.(*libgmClient).Client).Elem().FieldByName("http")
	require.Equal(t, reflect.TypeFor[*http.Client](), field.Type())
	hc := (*http.Client)(field.UnsafePointer())
	inner := hc.Transport
	if guard, ok := inner.(onePostTransport); ok {
		inner = guard.next
	}
	transport, ok := inner.(*http.Transport)
	require.True(t, ok, "can't redirect the client to the local server")
	toLocal := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}
	transport.Proxy, transport.DialContext, transport.DialTLSContext = nil, toLocal, toLocal
	defer hc.CloseIdleConnections()

	err = c.ResendMessage(context.Background(), &gmext.ResendMessageRequest{MessageId: "m"})
	require.EqualValues(t, 1, posts.Load(), "posts of one resend")
	require.ErrorIs(t, err, ErrRepeatBlocked)
}
