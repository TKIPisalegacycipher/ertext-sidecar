package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"

	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

// maxUploadSize is mautrix-gmessages' MaxFileSize. libgm holds the file in memory twice (plain and
// encrypted) while it uploads.
const maxUploadSize = 100 << 20

func (s *Server) uploadMedia(r *pb.UploadMedia) *pb.Response {
	if !filepath.IsAbs(r.GetPath()) || r.GetName() == "" || r.GetMime() == "" {
		return errResp(badRequest("an absolute path, a name and a mime required"))
	}
	return s.withClient(uploadTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		data, err := readUpload(r.GetPath())
		if err != nil {
			return errResp(err)
		}
		media, err := c.UploadMedia(ctx, data, r.GetName(), r.GetMime())
		if err != nil {
			return errResp(withoutURL(err))
		}
		blob, err := proto.Marshal(media)
		if err != nil {
			return errResp(err)
		}
		return &pb.Response{Result: &pb.Response_MediaUploaded{MediaUploaded: &pb.MediaUploaded{MediaContent: blob}}}
	})
}

// readUpload reads the file to upload. Its errors leave the path out: a file name is message
// content, and error messages may be logged.
func readUpload(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, unreadable(err)
	}
	defer f.Close()
	info, err := f.Stat()
	switch {
	case err != nil:
		return nil, unreadable(err)
	case !info.Mode().IsRegular():
		return nil, badRequest("the upload isn't a file")
	case info.Size() == 0:
		return nil, badRequest("the file to upload is empty")
	case info.Size() > maxUploadSize:
		return nil, badRequest("the file to upload is over 100 MiB")
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, unreadable(err)
	}
	return data, nil
}

// unreadable is a BAD_REQUEST with err's cause but not the path an fs.PathError carries.
func unreadable(err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	return badRequest("the file to upload can't be read: %v", err)
}

// withoutURL drops the URL net/http puts in its errors: an upload's URL lets anyone who has it
// write to the upload.
func withoutURL(err error) error {
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return fmt.Errorf("media upload failed: %w", urlErr.Err)
	}
	return err
}
