package server

import (
	"context"
	"fmt"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

// markUnread marks a conversation unread on the phone, in the shape of the archive action
// (archiveConversation), as mautrix-gmessages does. The phone then reports the conversation with
// its markedUnreadTimestamp set. A rejected update comes back as SEND_FAILED.
func (s *Server) markUnread(r *pb.MarkUnread) *pb.Response {
	if r.GetConversationId() == "" {
		return errResp(badRequest("conversation_id required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.UpdateConversation(ctx, &gmproto.UpdateConversationRequest{
			Action:         gmproto.ConversationActionStatus_MARK_UNREAD,
			ConversationID: r.GetConversationId(),
			Data: &gmproto.UpdateConversationRequest_DeleteData{DeleteData: &gmproto.DeleteConversationData{
				ConversationID: r.GetConversationId(),
			}},
		})
		if err != nil {
			return errResp(err)
		}
		if !resp.GetSuccess() {
			return errResp(fmt.Errorf("%w: mark unread rejected", errSendFailed))
		}
		return ack()
	})
}
