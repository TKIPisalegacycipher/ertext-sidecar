package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func TestListStickerPacks(t *testing.T) {
	h, f := connected(t)
	f.mu.Lock()
	f.packs = []*gmproto.StickerPack{nil, {
		Name: "packs/1", Title: "Cats", Artist: "Ann",
		Stickers: []*gmproto.Sticker{
			{Name: "s/1", Description: "a cat", Image: &gmproto.StickerImage{
				Url: "https://example.com/1.webp", Dimensions: &gmproto.StickerImage_Dimensions{Width: 512, Height: 400}}},
			{Name: "s/2"}, // no picture: dropped
		},
	}}
	f.mu.Unlock()
	h.send(req(2, &pb.ListStickerPacks{}))
	packs := h.response(2).GetStickerPacks().GetPacks()
	require.Len(t, packs, 1)
	require.Equal(t, "Cats", packs[0].GetTitle())
	require.Equal(t, "Ann", packs[0].GetArtist())
	require.Len(t, packs[0].GetStickers(), 1)
	require.Equal(t, int32(400), packs[0].GetStickers()[0].GetHeight())
	require.NoError(t, h.close())
}

func TestDownloadSticker(t *testing.T) {
	h, f := connected(t)
	f.mu.Lock()
	f.sticker = []byte("webp")
	f.mu.Unlock()
	dest := filepath.Join(t.TempDir(), "new", "s.bin")
	h.send(req(2, &pb.DownloadSticker{Url: "https://example.com/1.webp", DestPath: dest}))
	require.NotNil(t, h.response(2).GetAck())
	got, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, "webp", string(got))
	require.NoFileExists(t, dest+".part")
	f.mu.Lock()
	require.Equal(t, "https://example.com/1.webp", f.stickerURL)
	f.mu.Unlock()
	require.NoError(t, h.close())
}

func TestDownloadStickerRefused(t *testing.T) {
	h, f := connected(t)
	for i, r := range []*pb.DownloadSticker{
		{Url: "http://example.com/secret.webp", DestPath: filepath.Join(t.TempDir(), "s")},
		{Url: "file:///c:/secret.webp", DestPath: filepath.Join(t.TempDir(), "s")},
		{Url: "", DestPath: filepath.Join(t.TempDir(), "s")},
		{Url: "https://example.com/secret.webp", DestPath: "s"},
	} {
		id := uint64(i + 2)
		h.send(req(id, r))
		got := h.response(id).GetError()
		require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, got.GetCode(), "case %d", i)
		require.NotContains(t, got.GetMessage(), "secret")
	}
	require.NotContains(t, f.Calls(), "sticker")
	require.NoError(t, h.close())
}

// A destination that can't be written is reported without its path.
func TestDownloadStickerUnwritable(t *testing.T) {
	h, f := connected(t)
	f.mu.Lock()
	f.sticker = []byte("webp")
	f.mu.Unlock()
	dest := filepath.Join(t.TempDir(), "secret")
	require.NoError(t, os.Mkdir(dest, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dest, "x"), nil, 0o600))
	h.send(req(2, &pb.DownloadSticker{Url: "https://example.com/1.webp", DestPath: dest}))
	got := h.response(2).GetError()
	require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, got.GetCode())
	require.NotContains(t, got.GetMessage(), "secret")
	require.NoFileExists(t, dest+".part")
	require.NoError(t, h.close())
}

// UNAUTHORIZED makes the client drop its pairing, so the sticker service must never cause it.
func TestStickerErrorsAreNeverUnauthorized(t *testing.T) {
	h, f := connected(t)
	id := uint64(1)
	for i, c := range []struct {
		cause error
		code  pb.ErrorCode
	}{
		{events.HTTPError{Action: "x", Resp: &http.Response{StatusCode: 401, Status: "401"}}, pb.ErrorCode_ERROR_CODE_INTERNAL},
		{libgm.ErrNoCookies, pb.ErrorCode_ERROR_CODE_INTERNAL},
		{&url.Error{Op: "Get", URL: "https://example.com/secret", Err: errors.New("reset")}, pb.ErrorCode_ERROR_CODE_INTERNAL},
		{context.DeadlineExceeded, pb.ErrorCode_ERROR_CODE_TIMEOUT},
	} {
		f.mu.Lock()
		f.err["stickers"], f.err["sticker"] = c.cause, c.cause
		f.mu.Unlock()
		// One at a time: responses may arrive in any order, and h.response drops the others.
		for _, body := range []any{
			&pb.ListStickerPacks{},
			&pb.DownloadSticker{Url: "https://example.com/secret", DestPath: filepath.Join(t.TempDir(), "s")},
		} {
			id++
			h.send(req(id, body))
			got := h.response(id).GetError()
			require.Equal(t, c.code, got.GetCode(), "case %d", i)
			require.NotContains(t, got.GetMessage(), "secret")
		}
	}
	require.NoError(t, h.close())
}
