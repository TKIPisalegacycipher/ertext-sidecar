package server

import (
	"context"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

// resendMessage asks the phone to try a failed message again. A second request could send the
// message twice, so this makes one client call, which posts to Google once at most. An error may
// leave it unknown whether the request was taken. Logs the id and outcome only.
func (s *Server) resendMessage(r *pb.ResendMessage) *pb.Response {
	if r.GetMessageId() == "" || r.GetConversationId() == "" {
		return errResp(badRequest("message_id and conversation_id required"))
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		err := c.ResendMessage(ctx, &gmext.ResendMessageRequest{
			MessageId:    r.GetMessageId(),
			AsText:       r.GetAsText(),
			Conversation: &gmext.ConversationRef{ConversationId: r.GetConversationId()},
		})
		s.log.Info().Str("message_id", r.GetMessageId()).Bool("as_text", r.GetAsText()).
			Bool("ok", err == nil).Msg("asked to resend a message")
		return ackOr(err)
	})
}
