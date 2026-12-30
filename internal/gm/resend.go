package gm

import (
	"context"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
)

// ResendMessage asks the phone to try a failed message again (ActionType 25). Messages for Web
// reads no reply, so none is waited for: nil means Google took the request. Not idempotent. The
// request's shape hasn't been checked against a real phone.
func (c *libgmClient) ResendMessage(ctx context.Context, req *gmext.ResendMessageRequest) error {
	return sendNoResponse(sessionHandlerOf(c.Client), ctx, libgm.SendMessageParams{
		Action: gmproto.ActionType_RESEND_MESSAGE,
		Data:   req,
	})
}
