package server

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/encoding/protowire"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func TestListConversations(t *testing.T) {
	h, f := connected(t)
	f.setList(&gmproto.ListConversationsResponse{
		Conversations: []*gmproto.Conversation{{ConversationID: "c1"}},
		Cursor:        &gmproto.Cursor{LastItemID: "c1", LastItemTimestamp: 5},
	})
	h.send(req(2, &pb.ListConversations{Folder: pb.Folder_FOLDER_ARCHIVE}))
	page := h.response(2).GetConversationPage()
	require.Equal(t, "c1", page.GetConversations()[0].GetId())
	require.Equal(t, "c1", page.GetNext().GetLastItemId())
	lr := f.gotList()
	require.EqualValues(t, 100, lr.GetCount())
	require.Equal(t, gmproto.ListConversationsRequest_ARCHIVE, lr.GetFolder())
	require.Nil(t, lr.Cursor)

	h.send(req(3, &pb.ListConversations{Count: 7, Cursor: &pb.Cursor{LastItemId: "c1", LastItemTsMs: 5}}))
	h.response(3)
	lr = f.gotList()
	require.EqualValues(t, 7, lr.GetCount())
	require.Equal(t, "c1", lr.GetCursor().GetLastItemID())
	require.NoError(t, h.close())
}

func TestFetchMessages(t *testing.T) {
	h, f := connected(t)
	f.setFetch(&gmproto.ListMessagesResponse{Messages: []*gmproto.Message{
		{MessageID: "m2", Timestamp: 2_000_000}, {MessageID: "m1", Timestamp: 1_000_000},
	}})
	h.send(req(2, &pb.FetchMessages{ConversationId: "c1"}))
	page := h.response(2).GetMessagePage()
	require.Equal(t, "m1", page.GetMessages()[0].GetId())
	require.Equal(t, "m1", page.GetNext().GetLastItemId())
	require.Equal(t, []any{"c1", int64(25), (*gmproto.Cursor)(nil)}, f.gotFetch())

	h.send(req(3, &pb.FetchMessages{}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(3).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestSendMessage(t *testing.T) {
	h, f := connected(t)
	f.setSend(&gmproto.SendMessageResponse{Status: gmproto.SendMessageResponse_SUCCESS})
	h.send(req(2, &pb.SendMessage{ConversationId: "c1", TmpId: "tmp_1", Text: "hi", OutgoingParticipantId: "p-me"}))
	require.NotNil(t, h.response(2).GetAck())
	require.Equal(t, "tmp_1", f.gotSend().GetTmpID())

	f.setSend(&gmproto.SendMessageResponse{Status: gmproto.SendMessageResponse_FAILURE_2})
	h.send(req(3, &pb.SendMessage{ConversationId: "c1", TmpId: "tmp_2", Text: "hi"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_SEND_FAILED, h.response(3).GetError().GetCode())

	h.send(req(4, &pb.SendMessage{ConversationId: "c1", Text: "no tmp id"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(4).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestSendReaction(t *testing.T) {
	h, f := connected(t)
	f.setReact(&gmproto.SendReactionResponse{Success: true})
	h.send(req(2, &pb.SendReaction{MessageId: "m1", Emoji: "👍", Action: pb.ReactionAction_REACTION_ACTION_ADD}))
	require.NotNil(t, h.response(2).GetAck())
	require.Equal(t, "m1", f.gotReact().GetMessageID())

	f.setReact(&gmproto.SendReactionResponse{Success: false})
	h.send(req(3, &pb.SendReaction{MessageId: "m1", Emoji: "👍", Action: pb.ReactionAction_REACTION_ACTION_REMOVE}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_SEND_FAILED, h.response(3).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestMarkRead(t *testing.T) {
	h, f := connected(t)
	h.send(req(2, &pb.MarkRead{ConversationId: "c1", MessageId: "m9"}))
	require.NotNil(t, h.response(2).GetAck())
	require.Equal(t, [2]string{"c1", "m9"}, f.gotRead())
	h.send(req(3, &pb.MarkRead{ConversationId: "c1"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(3).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestArchiveConversation(t *testing.T) {
	h, f := connected(t)
	h.send(req(2, &pb.ArchiveConversation{ConversationId: "c1", Archived: true}))
	require.NotNil(t, h.response(2).GetAck())
	got := f.gotUpdate()
	require.Equal(t, "c1", got.GetConversationID())
	require.Equal(t, gmproto.ConversationActionStatus(4), got.GetAction())
	require.Equal(t, "c1", got.GetDeleteData().GetConversationID())
	require.Nil(t, got.GetUpdateData())

	h.send(req(3, &pb.ArchiveConversation{ConversationId: "c1", Archived: false}))
	require.NotNil(t, h.response(3).GetAck())
	got = f.gotUpdate()
	require.Equal(t, gmproto.ConversationActionStatus(3), got.GetAction())
	require.Equal(t, "c1", got.GetConversationID())
	require.Equal(t, "c1", got.GetDeleteData().GetConversationID())
	require.Nil(t, got.GetUpdateData())

	h.send(req(4, &pb.ArchiveConversation{Archived: true}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(4).GetError().GetCode())

	f.setUpdate(&gmproto.UpdateConversationResponse{Success: false})
	h.send(req(5, &pb.ArchiveConversation{ConversationId: "c1", Archived: true}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_SEND_FAILED, h.response(5).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestSetConversationMuted(t *testing.T) {
	h, f := connected(t)
	h.send(req(2, &pb.SetConversationMuted{ConversationId: "c1", Muted: true}))
	require.NotNil(t, h.response(2).GetAck())
	got := f.gotUpdate()
	require.Equal(t, "c1", got.GetConversationID())
	require.Equal(t, gmproto.ConversationActionStatus(5), got.GetAction())
	require.Equal(t, "c1", got.GetDeleteData().GetConversationID())
	require.Nil(t, got.GetUpdateData())

	h.send(req(3, &pb.SetConversationMuted{ConversationId: "c1", Muted: false}))
	require.NotNil(t, h.response(3).GetAck())
	got = f.gotUpdate()
	require.Equal(t, gmproto.ConversationActionStatus(6), got.GetAction())
	require.Equal(t, "c1", got.GetConversationID())
	require.Equal(t, "c1", got.GetDeleteData().GetConversationID())
	require.Nil(t, got.GetUpdateData())

	h.send(req(4, &pb.SetConversationMuted{Muted: true}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(4).GetError().GetCode())

	f.setUpdate(&gmproto.UpdateConversationResponse{Success: false})
	h.send(req(5, &pb.SetConversationMuted{ConversationId: "c1", Muted: true}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_SEND_FAILED, h.response(5).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestFieldReport(t *testing.T) {
	conv := func(id string) *gmproto.Conversation {
		c := &gmproto.Conversation{ConversationID: id}
		c.ProtoReflect().SetUnknown(protowire.AppendVarint(protowire.AppendTag(nil, 7, protowire.VarintType), 1))
		return c
	}
	for _, on := range []bool{true, false} {
		var logs bytes.Buffer
		f := newFake()
		srv := New(f.factory(), zerolog.New(zerolog.SyncWriter(&logs)), "test", "libgm-test")
		srv.FieldReport = on
		h := serve(t, srv)
		h.send(req(1, &pb.Connect{SessionBlob: []byte("sess")}))
		require.NotNil(t, h.response(1).GetAck())
		f.setList(&gmproto.ListConversationsResponse{Conversations: []*gmproto.Conversation{conv("listed")}})
		h.send(req(2, &pb.ListConversations{}))
		h.response(2)
		f.fire(conv("updated"))
		f.fire(&events.ClientReady{Conversations: []*gmproto.Conversation{conv("ready")}})
		require.NoError(t, h.close())

		var got []string
		for _, line := range strings.Split(logs.String(), "\n") {
			if strings.Contains(line, "field report") {
				got = append(got, line)
			}
		}
		if !on {
			require.Empty(t, got)
			continue
		}
		require.Len(t, got, 3)
		for i, id := range []string{"listed", "updated", "ready"} {
			require.JSONEq(t, `{"level":"info","conversation_id":"`+id+`","fields":"7=true","message":"field report"}`, got[i])
		}
	}
}

func TestDeleteConversation(t *testing.T) {
	h, f := connected(t)
	h.send(req(2, &pb.DeleteConversation{ConversationId: "c1"}))
	require.NotNil(t, h.response(2).GetAck())
	require.Equal(t, [2]string{"c1", ""}, f.gotDelete())
	h.send(req(3, &pb.DeleteConversation{}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(3).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestRequestFullMedia(t *testing.T) {
	h, f := connected(t)
	h.send(req(2, &pb.RequestFullMedia{MessageId: "m9", ActionMessageId: "a1"}))
	require.NotNil(t, h.response(2).GetAck())
	f.mu.Lock()
	require.Equal(t, [2]string{"m9", "a1"}, f.fullArgs)
	f.mu.Unlock()
	h.send(req(3, &pb.RequestFullMedia{MessageId: "m9"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(3).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestThumbnails(t *testing.T) {
	h, f := connected(t)
	f.setThumbs(&gmproto.GetThumbnailResponse{Thumbnail: []*gmproto.GetThumbnailResponse_Thumbnail{
		{Identifier: "p2", Data: &gmproto.ThumbnailData{ImageBuffer: []byte{0x89, 'P', 'N', 'G'}}},
	}})
	h.send(req(2, &pb.GetThumbnails{ParticipantIds: []string{"p2"}}))
	got := h.response(2).GetThumbnails().GetThumbnails()
	require.Len(t, got, 1)
	require.Equal(t, "p2", got[0].GetParticipantId())
	require.Equal(t, []byte{0x89, 'P', 'N', 'G'}, got[0].GetImage())
	require.Equal(t, []string{"p2"}, f.gotThumbIDs())
	require.NoError(t, h.close())
}

func TestContactThumbnails(t *testing.T) {
	h, f := connected(t)
	f.setContactThumbs(&gmproto.GetThumbnailResponse{Thumbnail: []*gmproto.GetThumbnailResponse_Thumbnail{
		{Identifier: "k1", Data: &gmproto.ThumbnailData{ImageBuffer: []byte{0xFF, 0xD8, 0xFF}}},
		{Identifier: "k2", Data: &gmproto.ThumbnailData{}}, // no photo: passed on empty, as GetThumbnails does
	}})
	h.send(req(2, &pb.GetContactThumbnails{ContactIds: []string{"k1", "k2", "k3"}}))
	got := h.response(2).GetThumbnails().GetThumbnails()
	require.Len(t, got, 2)
	require.Equal(t, "k1", got[0].GetParticipantId())
	require.Equal(t, []byte{0xFF, 0xD8, 0xFF}, got[0].GetImage())
	require.Equal(t, "k2", got[1].GetParticipantId())
	require.Empty(t, got[1].GetImage())
	require.Equal(t, []string{"k1", "k2", "k3"}, f.gotContactThumbIDs())
	require.NotContains(t, f.Calls(), "thumbs", "contact photos never ask for participant photos")

	h.send(req(3, &pb.GetContactThumbnails{}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(3).GetError().GetCode())
	f.mu.Lock()
	f.err["contactthumbs"] = errors.New("phone gone")
	f.mu.Unlock()
	h.send(req(4, &pb.GetContactThumbnails{ContactIds: []string{"k1"}}))
	require.NotNil(t, h.response(4).GetError())
	require.NoError(t, h.close())
}

func TestContactThumbnailsNeedAClient(t *testing.T) {
	h := start(t, newFake().factory())
	h.send(req(1, &pb.GetContactThumbnails{ContactIds: []string{"k1"}}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_NOT_CONNECTED, h.response(1).GetError().GetCode())
	require.NoError(t, h.close())
}

func TestDownloadMedia(t *testing.T) {
	h, f := connected(t)
	f.setMedia([]byte("jpeg bytes"))
	dest := filepath.Join(t.TempDir(), "media", "md1.jpg")
	h.send(req(2, &pb.DownloadMedia{MediaId: "md1", Key: []byte{1}, DestPath: dest}))
	require.NotNil(t, h.response(2).GetAck())
	got, err := os.ReadFile(dest)
	require.NoError(t, err)
	require.Equal(t, []byte("jpeg bytes"), got)
	_, err = os.Stat(dest + ".part")
	require.True(t, os.IsNotExist(err))

	h.send(req(3, &pb.DownloadMedia{MediaId: "md1", DestPath: "relative.jpg"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(3).GetError().GetCode())
	require.NoError(t, h.close())
}
