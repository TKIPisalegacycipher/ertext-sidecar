package gm

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"

	"go.mau.fi/util/exhttp"
)

// libgm posts a request again, with the same body, when Google answers with a 5xx (up to 3 posts
// in all), even though the first may already have been taken. For a request that must not be
// repeated, onePost marks its context, and the transport below lets only one HTTP round trip
// through for that mark. The guard is here rather than in an httptrace hook because cancelling
// from GetConn races with the hand-over of an idle connection, so the post could still leave.

// ErrRepeatBlocked is returned instead of posting a once-only request a second time.
var ErrRepeatBlocked = errors.New("not posted again: Google may or may not have taken the request")

type onePostKey struct{}

// onePost returns a context that allows one HTTP round trip. Use it for one request only, and only
// where libgm posts nothing else first.
func onePost(ctx context.Context) context.Context {
	return context.WithValue(ctx, onePostKey{}, new(atomic.Bool))
}

// onePostTransport enforces onePost. Requests without the mark pass through untouched. net/http's
// own replays happen inside one round trip, and it makes them for a POST only when nothing was
// written or the server said it did not process it.
type onePostTransport struct{ next http.RoundTripper }

func (t onePostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if used, ok := r.Context().Value(onePostKey{}).(*atomic.Bool); ok && used.Swap(true) {
		if r.Body != nil {
			_ = r.Body.Close()
		}
		return nil, ErrRepeatBlocked
	}
	return t.next.RoundTrip(r)
}

// CloseIdleConnections keeps http.Client.CloseIdleConnections (libgm's Disconnect) working.
func (t onePostTransport) CloseIdleConnections() {
	if c, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}

// guardedSettings are s with its transport behind onePostTransport.
func guardedSettings(s exhttp.ClientSettings) exhttp.ClientSettings {
	override := s.TransportOverride
	s.TransportOverride = func(cs exhttp.ClientSettings) http.RoundTripper {
		cs.TransportOverride = override
		return onePostTransport{cs.Compile().Transport}
	}
	return s
}

// mainClientSettings are the HTTP settings of the client that talks to the phone.
func mainClientSettings() exhttp.ClientSettings {
	return guardedSettings(exhttp.SensibleClientSettings)
}
