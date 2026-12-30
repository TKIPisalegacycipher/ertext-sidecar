package gm

import (
	"context"
	"errors"
	"net/http"

	"go.mau.fi/util/exhttp"
)

var errNotHTTPS = errors.New("refused a request that isn't https")

// httpsOnly makes clients built from cs refuse any request that isn't https. The transport sees
// each redirect as a request of its own, so this holds for those too. libgm's http.Client is
// unexported, so its CheckRedirect can't be set.
func httpsOnly(cs exhttp.ClientSettings) exhttp.ClientSettings {
	cs.TransportOverride = func(cs exhttp.ClientSettings) http.RoundTripper {
		return httpsTransport{cs.Configure(&http.Transport{})}
	}
	return cs
}

type httpsTransport struct{ *http.Transport }

func (t httpsTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, errNotHTTPS
	}
	return t.Transport.RoundTrip(req)
}

// DownloadSticker shadows libgm's to run it on the https-only client. libgm's DownloadSticker uses
// nothing of the client but its HTTP client.
func (c *libgmClient) DownloadSticker(ctx context.Context, url string) ([]byte, error) {
	return c.stickers.DownloadSticker(ctx, url)
}
