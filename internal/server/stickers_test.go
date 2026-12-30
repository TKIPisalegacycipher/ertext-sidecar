package server

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/frame"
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
			{Image: &gmproto.StickerImage{Url: "https://example.com/3.webp"}}, // no name: dropped
			{Name: "s/4", Image: &gmproto.StickerImage{Url: "https://example.com/4.webp"}},
		},
	}, {
		Name: "packs/2", Title: "Empty", // no sticker left: dropped
		Stickers: []*gmproto.Sticker{{Name: "s/5"}},
	}, {
		Name: "packs/3", Title: "None",
	}}
	f.mu.Unlock()
	h.send(req(2, &pb.ListStickerPacks{}))
	packs := h.response(2).GetStickerPacks().GetPacks()
	require.Len(t, packs, 1)
	require.Equal(t, "packs/1", packs[0].GetId())
	require.Equal(t, "Cats", packs[0].GetTitle())
	require.Equal(t, "Ann", packs[0].GetArtist())
	stickers := packs[0].GetStickers()
	require.Len(t, stickers, 2)
	require.Equal(t, "s/1", stickers[0].GetId())
	require.Equal(t, "https://example.com/1.webp", stickers[0].GetUrl())
	require.Equal(t, "a cat", stickers[0].GetDescription())
	require.Equal(t, int32(512), stickers[0].GetWidth())
	require.Equal(t, int32(400), stickers[0].GetHeight())
	// One without a size or a description is kept.
	require.Equal(t, "s/4", stickers[1].GetId())
	require.Equal(t, "https://example.com/4.webp", stickers[1].GetUrl())
	require.Empty(t, stickers[1].GetDescription())
	require.Zero(t, stickers[1].GetWidth())
	require.Zero(t, stickers[1].GetHeight())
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
		cause   error
		code    pb.ErrorCode
		message string // when set, all that is said
	}{
		{events.HTTPError{Action: "x", Resp: &http.Response{StatusCode: 401, Status: "401"}}, pb.ErrorCode_ERROR_CODE_INTERNAL, "sticker service: HTTP 401"},
		{events.ErrInvalidCredentials, pb.ErrorCode_ERROR_CODE_INTERNAL, "sticker service failed"},
		{libgm.ErrNoCookies, pb.ErrorCode_ERROR_CODE_INTERNAL, ""},
		{&url.Error{Op: "Get", URL: "https://example.com/secret", Err: errors.New("reset")}, pb.ErrorCode_ERROR_CODE_INTERNAL, ""},
		{context.DeadlineExceeded, pb.ErrorCode_ERROR_CODE_TIMEOUT, ""},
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
			if c.message != "" {
				require.Equal(t, c.message, got.GetMessage(), "case %d", i)
			}
			require.NotContains(t, got.GetMessage(), "secret")
		}
	}
	require.NoError(t, h.close())
}

// An answer that no frame can hold is an error for its request, and the sidecar keeps running.
func TestStickerPacksTooLargeForAFrame(t *testing.T) {
	h, f := connected(t)
	f.mu.Lock()
	f.packs = []*gmproto.StickerPack{{Name: "packs/1", Stickers: []*gmproto.Sticker{{
		Name: "s/1", Description: strings.Repeat("secret", frame.MaxSize/6+1),
		Image: &gmproto.StickerImage{Url: "https://example.com/1.webp"},
	}}}}
	f.mu.Unlock()
	h.send(req(2, &pb.ListStickerPacks{}))
	got := h.response(2).GetError()
	require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, got.GetCode())
	require.Equal(t, "the answer is too large to send", got.GetMessage())

	f.mu.Lock()
	f.packs = nil
	f.mu.Unlock()
	h.send(req(3, &pb.ListStickerPacks{}))
	require.NotNil(t, h.response(3).GetStickerPacks())
	require.NoError(t, h.close())
}
