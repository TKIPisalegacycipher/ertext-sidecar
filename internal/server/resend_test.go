package server

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func TestResendMessageAsksThePhoneOnceAndAcks(t *testing.T) {
	h, f := connected(t)
	for i, asText := range []bool{false, true} {
		id := uint64(2 + i)
		h.send(req(id, &pb.ResendMessage{MessageId: "m1", ConversationId: "c1", AsText: asText}))
		require.NotNil(t, h.response(id).GetAck())
		reqs := f.gotResend()
		require.Len(t, reqs, i+1, "one request, one client call")
		require.Equal(t, "m1", reqs[i].GetMessageId())
		require.Equal(t, "c1", reqs[i].GetConversation().GetConversationId())
		require.Equal(t, asText, reqs[i].GetAsText())
		require.False(t, reqs[i].GetWithoutEncryption())
	}
	require.NoError(t, h.close())
}

func TestResendMessageNeedsBothIds(t *testing.T) {
	h, f := connected(t)
	h.send(req(2, &pb.ResendMessage{ConversationId: "c1"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(2).GetError().GetCode())
	h.send(req(3, &pb.ResendMessage{MessageId: "m1"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(3).GetError().GetCode())
	require.Empty(t, f.gotResend())
	require.NoError(t, h.close())
}

func TestResendMessageReportsAClientErrorWithoutRetrying(t *testing.T) {
	h, f := connected(t)
	f.setErr("resend", errors.New("boom"))
	h.send(req(2, &pb.ResendMessage{MessageId: "m1", ConversationId: "c1"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, h.response(2).GetError().GetCode())
	require.Len(t, f.gotResend(), 1)
	f.setErr("resend", fmt.Errorf("post: %w", gm.ErrRepeatBlocked))
	h.send(req(3, &pb.ResendMessage{MessageId: "m1", ConversationId: "c1"}))
	// INTERNAL reads as "unclear whether it was taken", never as a refusal.
	require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, h.response(3).GetError().GetCode())
	require.NoError(t, h.close())
}
