package gm

import (
	"context"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
)

// ResendMessage asks the phone to try a failed message again (ActionType 25). Messages for Web
// reads no reply, so none is waited for: nil means Google took the request. Not idempotent, so it
// is posted once at most, despite libgm's retry on 5xx (onepost.go); after a 5xx the error is
// ErrRepeatBlocked and whether Google took it is unknown. libgm posts nothing else on this path.
// The request's shape hasn't been checked against a real phone.
func (c *libgmClient) ResendMessage(ctx context.Context, req *gmext.ResendMessageRequest) error {
	return sendNoResponse(sessionHandlerOf(c.Client), onePost(ctx), libgm.SendMessageParams{
		Action: gmproto.ActionType_RESEND_MESSAGE,
		Data:   req,
	})
}
