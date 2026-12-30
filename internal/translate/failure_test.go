package translate_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/translate"
)

// Every status libgm knows: a reason only on a failed or an incoming message, and every failed one
// explained but the two that say nothing.
func TestFailureOfEveryStatus(t *testing.T) {
	silent := map[gmproto.MessageStatusType]bool{
		gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC:              true,
		gmproto.MessageStatusType_OUTGOING_FAILED_NO_RETRY_NO_FALLBACK: true,
	}
	for n, name := range gmproto.MessageStatusType_name {
		st := gmproto.MessageStatusType(n)
		m := translate.Message(gmMsg("m", 1, st))
		explained := m.Failure != pb.MessageFailure_MESSAGE_FAILURE_UNSPECIFIED
		switch m.Status {
		case pb.MessageStatus_MESSAGE_STATUS_FAILED:
			require.Equal(t, !silent[st], explained, name)
			require.True(t, translate.IsFailure(st), name)
		case pb.MessageStatus_MESSAGE_STATUS_INCOMING:
			require.Equal(t, explained, translate.IsFailure(st), name)
		default:
			require.False(t, explained, name)
			require.False(t, translate.IsFailure(st), name)
		}
	}
}

func TestFailure(t *testing.T) {
	for st, want := range map[gmproto.MessageStatusType]pb.MessageFailure{
		gmproto.MessageStatusType_OUTGOING_FAILED_TOO_LARGE:                pb.MessageFailure_MESSAGE_FAILURE_TOO_LARGE,
		gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_LOST_RCS:       pb.MessageFailure_MESSAGE_FAILURE_RECIPIENT_LOST_RCS,
		gmproto.MessageStatusType_INCOMING_EXPIRED_OR_NOT_AVAILABLE:        pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_EXPIRED,
		gmproto.MessageStatusType_INCOMING_DOWNLOAD_FAILED_SIM_HAS_NO_DATA: pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_NO_MOBILE_DATA,
		gmproto.MessageStatusType_INCOMING_COMPLETE:                        pb.MessageFailure_MESSAGE_FAILURE_UNSPECIFIED,
		gmproto.MessageStatusType_INCOMING_UNKNOWN_CONTENT_TYPE:            pb.MessageFailure_MESSAGE_FAILURE_UNSPECIFIED,
	} {
		require.Equal(t, want, translate.Message(gmMsg("m", 1, st)).Failure, st.String())
	}
}

func withFile(msgType, size int64) *gmproto.Message {
	m := gmMsg("m", 1, gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC)
	m.Type = msgType
	m.MessageInfo = []*gmproto.MessageInfo{{Data: &gmproto.MessageInfo_MediaContent{MediaContent: &gmproto.MediaContent{Size: size}}}}
	return m
}

func TestLargeMMSThatFailedWithNoReasonIsProbablyTooLarge(t *testing.T) {
	const mib = 1024 * 1024
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_MMS_PROBABLY_TOO_LARGE, translate.Message(withFile(2, mib+1)).Failure)
	require.Zero(t, translate.Message(withFile(2, mib)).Failure)
	require.Zero(t, translate.Message(withFile(4, 5*mib)).Failure, "RCS has no such limit")
}

func TestPhoneStateExplainsAGenericSMSFailure(t *testing.T) {
	settings := func(isDefault *bool) *gmproto.Settings {
		return &gmproto.Settings{RCSSettings: &gmproto.RCSSettings{IsDefaultSMSApp: isDefault}}
	}
	explain := func(p translate.PhoneState, msgType int64, st gmproto.MessageStatusType) pb.MessageFailure {
		in := gmMsg("m", 1, st)
		in.Type = msgType
		m := translate.Message(in)
		p.Explain(m)
		return m.Failure
	}
	generic := gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC
	var p translate.PhoneState
	require.Zero(t, explain(p, 1, generic), "nothing known yet")

	p = p.Update(settings(proto.Bool(false)))
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_NOT_DEFAULT_SMS_APP, explain(p, 1, generic))
	require.Zero(t, explain(p, 4, generic), "RCS")
	require.Zero(t, explain(p, 1, gmproto.MessageStatusType_OUTGOING_COMPLETE), "sent")
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_EMERGENCY_NUMBER,
		explain(p, 1, gmproto.MessageStatusType_OUTGOING_FAILED_EMERGENCY_NUMBER), "its own reason stays")

	p = p.Update(settings(nil))
	require.True(t, p.NotDefaultSMSApp, "an event without the flag changes nothing")
	p = p.Update(settings(proto.Bool(true)))
	require.Zero(t, explain(p, 1, generic))
}

func TestRefusal(t *testing.T) {
	var p translate.PhoneState
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_NOT_DEFAULT_SMS_APP, p.Refusal(gmproto.SendMessageResponse_FAILURE_4))
	require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_TEMPORARY, p.Refusal(gmproto.SendMessageResponse_FAILURE_3))
	require.Zero(t, p.Refusal(gmproto.SendMessageResponse_FAILURE_2), "the SIMs aren't known yet")
	require.Zero(t, p.Refusal(gmproto.SendMessageResponse_UNKNOWN))

	sim := func(subscription int64) *gmproto.Settings {
		return &gmproto.Settings{SIMCards: []*gmproto.SIMCard{{SIMData: &gmproto.SIMData{Int1: subscription}}}}
	}
	require.Zero(t, p.Update(sim(1)).Refusal(gmproto.SendMessageResponse_FAILURE_2))
	for _, none := range []*gmproto.Settings{{}, sim(-1)} {
		require.Equal(t, pb.MessageFailure_MESSAGE_FAILURE_NO_SIM, p.Update(none).Refusal(gmproto.SendMessageResponse_FAILURE_2))
	}
}
