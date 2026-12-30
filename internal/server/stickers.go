package server

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

// stickerTimeout bounds each call to Google's sticker service. libgm caps a picture at 5 MB.
const stickerTimeout = 30 * time.Second

func (s *Server) listStickerPacks() *pb.Response {
	return s.withClient(stickerTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		packs, err := c.ListStickerPacks(ctx)
		if err != nil {
			return errResp(stickerErr(err))
		}
		out := &pb.StickerPacks{}
		for _, p := range packs {
			if p == nil {
				continue
			}
			pack := &pb.StickerPack{Id: p.GetName(), Title: p.GetTitle(), Artist: p.GetArtist()}
			for _, st := range p.GetStickers() {
				if st.GetName() == "" || st.GetImage().GetUrl() == "" {
					continue
				}
				d := st.GetImage().GetDimensions()
				pack.Stickers = append(pack.Stickers, &pb.Sticker{
					Id: st.GetName(), Url: st.GetImage().GetUrl(), Description: st.GetDescription(),
					Width: d.GetWidth(), Height: d.GetHeight(),
				})
			}
			if len(pack.Stickers) > 0 {
				out.Packs = append(out.Packs, pack)
			}
		}
		s.log.Info().Int("packs", len(out.Packs)).Msg("sticker packs")
		return &pb.Response{Result: &pb.Response_StickerPacks{StickerPacks: out}}
	})
}

func (s *Server) downloadSticker(r *pb.DownloadSticker) *pb.Response {
	u, err := url.Parse(r.GetUrl())
	if err != nil || u.Scheme != "https" || u.Host == "" || !filepath.IsAbs(r.GetDestPath()) {
		return errResp(badRequest("an https address and an absolute dest_path required"))
	}
	return s.withClient(stickerTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		data, err := c.DownloadSticker(ctx, r.GetUrl())
		if err != nil {
			return errResp(stickerErr(err))
		}
		return ackOr(writeWhole(r.GetDestPath(), data))
	})
}

// writeWhole writes data to dest+".part", then renames it over dest. Its errors leave the path out.
func writeWhole(dest string, data []byte) error {
	part := dest + ".part"
	err := os.MkdirAll(filepath.Dir(dest), 0o700)
	if err == nil {
		err = os.WriteFile(part, data, 0o600)
	}
	if err == nil {
		err = os.Rename(part, dest)
	}
	if err != nil {
		_ = os.Remove(part)
		return errors.New("the sticker couldn't be written")
	}
	return nil
}

// stickerErr keeps only what is safe to pass on: a timeout, or an HTTP status. The cause isn't
// wrapped, so codeFor can't read a refusal by the sticker service as a lost pairing.
func stickerErr(err error) error {
	var httpErr events.HTTPError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("sticker service: %w", context.DeadlineExceeded)
	case errors.As(err, &httpErr) && httpErr.Resp != nil:
		return fmt.Errorf("sticker service: HTTP %d", httpErr.Resp.StatusCode)
	}
	return errors.New("sticker service failed")
}
