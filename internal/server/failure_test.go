package server

import (
	"bytes"
	"testing"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func failedSMS(old bool) *libgm.WrappedMessage {
	return &libgm.WrappedMessage{IsOld: old, Message: &gmproto.Message{
		MessageID: "m1", ConversationID: "c1", Type: 1,
		MessageStatus: &gmproto.MessageStatus{
			Status: gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC, SubCode: 7,
			ErrMsg: "Alice at +1 555 0100", StatusText: "Not sent to Alice",
		},
	}}
}

func isUpsert(e *pb.Event) bool { return e.GetMessageUpserted() != nil }

func TestRefusedSendSaysWhy(t *testing.T) {
	h, f := connected(t)
	send := func(id uint64, st gmproto.SendMessageResponse_Status) *pb.RpcError {
		f.setSend(&gmproto.SendMessageResponse{Status: st})
		h.send(req(id, &pb.SendMessage{ConversationId: "c1", TmpId: "tmp_1", Text: "hi"}))
		return h.response(id).GetError()
	}
	e := send(2, gmproto.SendMessageResponse_FAILURE_4)
	require.Equal(t, pb.ErrorCode_ERROR_CODE_SEND_FAILED, e.GetCode())
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_NOT_DEFAULT_SMS_APP, e.GetFailure())
	require.Zero(t, send(3, gmproto.SendMessageResponse_FAILURE_2).GetFailure())
	f.fire(&gmproto.Settings{})
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_NO_SIM, send(4, gmproto.SendMessageResponse_FAILURE_2).GetFailure())
	require.NoError(t, h.close())
}

func TestSettingsExplainOnlyALiveFailure(t *testing.T) {
	h, f := connected(t)
	f.fire(&gmproto.Settings{RCSSettings: &gmproto.RCSSettings{IsDefaultSMSApp: proto.Bool(false)}})
	f.fire(failedSMS(false))
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_NOT_DEFAULT_SMS_APP,
		h.event(isUpsert).GetMessageUpserted().GetMessage().GetFailure())
	f.fire(failedSMS(true))
	require.Zero(t, h.event(isUpsert).GetMessageUpserted().GetMessage().GetFailure())
	require.NoError(t, h.close())
}

func TestFailureLogHoldsCodesAndNeverThePhonesText(t *testing.T) {
	var buf bytes.Buffer
	s := New(nil, zerolog.New(&buf), "", "")
	s.logFailure(failedSMS(false).Message)
	line := buf.String()
	require.Contains(t, line, "OUTGOING_FAILED_GENERIC")
	require.Contains(t, line, `"sub_code":7`)
	require.Contains(t, line, `"has_err_msg":true`)
	require.NotContains(t, line, "Alice")
	require.NotContains(t, line, "555")

	buf.Reset()
	s.logFailure(&gmproto.Message{MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_OUTGOING_COMPLETE}})
	require.Empty(t, buf.String())
}
