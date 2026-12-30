package gm

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/util/exhttp"
)

// A sticker's picture is never fetched in the clear, even when an https address redirects to http.
func TestDownloadStickerFollowsOnlyHTTPS(t *testing.T) {
	var plainHits atomic.Int32
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plainHits.Add(1)
		_, _ = w.Write([]byte("clear"))
	}))
	defer plain.Close()
	mux := http.NewServeMux()
	mux.HandleFunc("/picture", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("webp")) })
	mux.Handle("/to-https", http.RedirectHandler("/picture", http.StatusFound))
	mux.Handle("/to-http", http.RedirectHandler(plain.URL, http.StatusFound))
	secure := httptest.NewTLSServer(mux)
	defer secure.Close()

	roots := x509.NewCertPool()
	roots.AddCert(secure.Certificate())
	base := exhttp.SensibleClientSettings.WithTLSConfig(&tls.Config{RootCAs: roots})
	c := &libgmClient{
		Client:   libgm.NewClient(libgm.NewAuthData(), nil, zerolog.Nop(), base),
		stickers: libgm.NewClient(libgm.NewAuthData(), nil, zerolog.Nop(), httpsOnly(base)),
	}

	for _, path := range []string{"/picture", "/to-https"} {
		got, err := c.DownloadSticker(context.Background(), secure.URL+path)
		require.NoError(t, err, path)
		require.Equal(t, "webp", string(got), path)
	}
	_, err := c.DownloadSticker(context.Background(), secure.URL+"/to-http")
	require.ErrorIs(t, err, errNotHTTPS)
	require.Zero(t, plainHits.Load())
}

// The factory's clients download stickers with that limit.
func TestFactoryStickerClientIsHTTPSOnly(t *testing.T) {
	plain := httptest.NewServer(http.NotFoundHandler())
	defer plain.Close()
	c, err := NewFactory(zerolog.Nop())(nil)
	require.NoError(t, err)
	_, err = c.DownloadSticker(context.Background(), plain.URL)
	require.ErrorIs(t, err, errNotHTTPS)
}
