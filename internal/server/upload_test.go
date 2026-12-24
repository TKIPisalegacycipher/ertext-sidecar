package server

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func writeFile(t *testing.T, name string, size int64) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(path, []byte("jpeg"), 0o600))
	require.NoError(t, os.Truncate(path, size))
	return path
}

// An upload sends nothing itself; what it answers with is what SendMessage then sends.
func TestUploadThenSend(t *testing.T) {
	h, f := connected(t)
	f.mu.Lock()
	f.upload = &gmproto.MediaContent{MediaID: "md1", MediaName: "pic.jpg", DecryptionKey: []byte{1, 2}}
	f.mu.Unlock()
	f.setSend(&gmproto.SendMessageResponse{Status: gmproto.SendMessageResponse_SUCCESS})

	h.send(req(2, &pb.UploadMedia{Path: writeFile(t, "a.jpg", 4), Name: "pic.jpg", Mime: "image/jpeg"}))
	blob := h.response(2).GetMediaUploaded().GetMediaContent()
	require.NotEmpty(t, blob)
	f.mu.Lock()
	require.Equal(t, []string{"jpeg", "pic.jpg", "image/jpeg"}, f.uploadArgs)
	f.mu.Unlock()
	require.Nil(t, f.gotSend())

	h.send(req(3, &pb.SendMessage{ConversationId: "c1", TmpId: "tmp_1", MediaContent: blob}))
	require.NotNil(t, h.response(3).GetAck())
	media := f.gotSend().GetMessagePayload().GetMessageInfo()[0].GetMediaContent()
	require.Equal(t, "md1", media.GetMediaID())
	require.Equal(t, []byte{1, 2}, media.GetDecryptionKey())
	require.NoError(t, h.close())
}

func TestUploadRefused(t *testing.T) {
	h, f := connected(t)
	dir := t.TempDir()
	for i, r := range []*pb.UploadMedia{
		{Path: "secret-name.jpg", Name: "a", Mime: "image/jpeg"}, // relative
		{Path: writeFile(t, "secret-name.jpg", 4), Mime: "image/jpeg"},
		{Path: writeFile(t, "secret-name.jpg", 4), Name: "a"},
		{Path: filepath.Join(dir, "secret-name.jpg"), Name: "a", Mime: "image/jpeg"}, // missing
		{Path: dir, Name: "a", Mime: "image/jpeg"},
		{Path: writeFile(t, "secret-name.jpg", 0), Name: "a", Mime: "image/jpeg"},
		{Path: writeFile(t, "secret-name.jpg", maxUploadSize+1), Name: "a", Mime: "image/jpeg"},
	} {
		id := uint64(i + 2)
		h.send(req(id, r))
		got := h.response(id).GetError()
		require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, got.GetCode(), "case %d", i)
		require.NotContains(t, got.GetMessage(), "secret-name", "case %d", i)
		require.NotContains(t, got.GetMessage(), dir, "case %d", i)
	}
	require.NotContains(t, f.Calls(), "upload")
	require.NoError(t, h.close())
}

func TestUploadFailure(t *testing.T) {
	h, f := connected(t)
	fail := func(cause error) error {
		return fmt.Errorf("failed to finalize upload: %w", &url.Error{Op: "Post", URL: "https://upload/secret-id", Err: cause})
	}
	for i, c := range []struct {
		cause error
		code  pb.ErrorCode
	}{
		{errors.New("connection reset"), pb.ErrorCode_ERROR_CODE_INTERNAL},
		{context.DeadlineExceeded, pb.ErrorCode_ERROR_CODE_TIMEOUT},
	} {
		f.mu.Lock()
		f.err["upload"] = fail(c.cause)
		f.mu.Unlock()
		id := uint64(i + 2)
		h.send(req(id, &pb.UploadMedia{Path: writeFile(t, "a.jpg", 4), Name: "a", Mime: "image/jpeg"}))
		got := h.response(id).GetError()
		require.Equal(t, c.code, got.GetCode())
		require.Contains(t, got.GetMessage(), c.cause.Error())
		require.NotContains(t, got.GetMessage(), "secret-id")
	}
	require.NoError(t, h.close())
}

func TestUploadNeedsAClient(t *testing.T) {
	h := start(t, newFake().factory())
	h.send(req(1, &pb.UploadMedia{Path: writeFile(t, "a.jpg", 4), Name: "a", Mime: "image/jpeg"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_NOT_CONNECTED, h.response(1).GetError().GetCode())
	require.NoError(t, h.close())
}
