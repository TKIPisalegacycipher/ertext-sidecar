package translate

import (
	"slices"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

// failures says why a message with one of these statuses failed. A failed status that isn't here
// (OUTGOING_FAILED_GENERIC, OUTGOING_FAILED_NO_RETRY_NO_FALLBACK) says nothing about why.
var failures = map[gmproto.MessageStatusType]pb.MessageFailure{
	gmproto.MessageStatusType_OUTGOING_FAILED_TOO_LARGE:                                               pb.MessageFailure_MESSAGE_FAILURE_TOO_LARGE,
	gmproto.MessageStatusType_OUTGOING_FAILED_EMERGENCY_NUMBER:                                        pb.MessageFailure_MESSAGE_FAILURE_EMERGENCY_NUMBER,
	gmproto.MessageStatusType_MESSAGE_STATUS_OUTGOING_FAILED_EMERGENCY_PROTOCOL_DETERMINATION_MESSAGE: pb.MessageFailure_MESSAGE_FAILURE_EMERGENCY_NUMBER,
	gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_LOST_RCS:                                      pb.MessageFailure_MESSAGE_FAILURE_RECIPIENT_LOST_RCS,
	gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_LOST_ENCRYPTION:                               pb.MessageFailure_MESSAGE_FAILURE_RECIPIENT_LOST_ENCRYPTION,
	gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_DID_NOT_DECRYPT:                               pb.MessageFailure_MESSAGE_FAILURE_RECIPIENT_COULD_NOT_DECRYPT,
	gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_DID_NOT_DECRYPT_NO_MORE_RETRY:                 pb.MessageFailure_MESSAGE_FAILURE_RECIPIENT_COULD_NOT_DECRYPT,
	gmproto.MessageStatusType_OUTGOING_FAILED_TO_ENCRYPT:                                              pb.MessageFailure_MESSAGE_FAILURE_COULD_NOT_ENCRYPT,
	gmproto.MessageStatusType_OUTGOING_RESTRICTED:                                                     pb.MessageFailure_MESSAGE_FAILURE_RESTRICTED,
	gmproto.MessageStatusType_OUTGOING_CANCELED:                                                       pb.MessageFailure_MESSAGE_FAILURE_CANCELED,
	gmproto.MessageStatusType_OUTGOING_FAILED_RECIPIENT_NEGATIVE_DELIVERY:                             pb.MessageFailure_MESSAGE_FAILURE_NOT_DELIVERED,

	gmproto.MessageStatusType_INCOMING_DOWNLOAD_FAILED:                 pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_FAILED,
	gmproto.MessageStatusType_INCOMING_EXPIRED_OR_NOT_AVAILABLE:        pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_EXPIRED,
	gmproto.MessageStatusType_INCOMING_DOWNLOAD_CANCELED:               pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_CANCELED,
	gmproto.MessageStatusType_INCOMING_DOWNLOAD_FAILED_TOO_LARGE:       pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_TOO_LARGE,
	gmproto.MessageStatusType_INCOMING_DOWNLOAD_FAILED_SIM_HAS_NO_DATA: pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_NO_MOBILE_DATA,
	gmproto.MessageStatusType_INCOMING_DOWNLOAD_RESTRICTED:             pb.MessageFailure_MESSAGE_FAILURE_DOWNLOAD_RESTRICTED,
	gmproto.MessageStatusType_INCOMING_FAILED_TO_DECRYPT:               pb.MessageFailure_MESSAGE_FAILURE_COULD_NOT_DECRYPT,
	gmproto.MessageStatusType_INCOMING_DECRYPTION_ABORTED:              pb.MessageFailure_MESSAGE_FAILURE_COULD_NOT_DECRYPT,
}

// IsFailure reports a status that says a message wasn't sent, fetched or read.
func IsFailure(s gmproto.MessageStatusType) bool {
	_, known := failures[s]
	return known || failed[s]
}

// mmsProbablyTooLarge is mautrix-gmessages' guess at a size carriers' MMS limits don't allow.
const mmsProbablyTooLarge = 1024 * 1024

// failure says why m failed, from m alone. An MMS that failed with no reason is probably too large
// if it holds a large file (as mautrix-gmessages explains it).
func failure(m *pb.Message) pb.MessageFailure {
	st := gmproto.MessageStatusType(m.GetRawStatus())
	if st == gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC && m.GetKind() == pb.MessageKind_MESSAGE_KIND_MMS &&
		slices.ContainsFunc(m.GetMedia(), func(f *pb.Media) bool { return f.GetSize() > mmsProbablyTooLarge }) {
		return pb.MessageFailure_MESSAGE_FAILURE_MMS_PROBABLY_TOO_LARGE
	}
	return failures[st]
}

// PhoneState is what the phone's settings say that explains a failed send. The zero value (no
// settings yet) explains nothing.
type PhoneState struct {
	NotDefaultSMSApp bool
	NoSIM            bool
}

// Update returns p after a settings event. The phone leaves isDefaultSMSApp out of some events:
// what was known stays.
func (p PhoneState) Update(s *gmproto.Settings) PhoneState {
	if rcs := s.GetRCSSettings(); rcs != nil && rcs.IsDefaultSMSApp != nil {
		p.NotDefaultSMSApp = !rcs.GetIsDefaultSMSApp()
	}
	// A card with no subscription (int1 is -1) can't send, as in mautrix-gmessages.
	p.NoSIM = !slices.ContainsFunc(s.GetSIMCards(), func(c *gmproto.SIMCard) bool {
		return c.GetSIMData().GetInt1() != -1
	})
	return p
}

// Explain gives an SMS or MMS that just failed with no reason the one p knows. Only for a live
// event: p says nothing about a message that failed some time ago.
func (p PhoneState) Explain(m *pb.Message) {
	if p.NotDefaultSMSApp && m.GetFailure() == pb.MessageFailure_MESSAGE_FAILURE_UNSPECIFIED &&
		gmproto.MessageStatusType(m.GetRawStatus()) == gmproto.MessageStatusType_OUTGOING_FAILED_GENERIC &&
		(m.GetKind() == pb.MessageKind_MESSAGE_KIND_SMS || m.GetKind() == pb.MessageKind_MESSAGE_KIND_MMS) {
		m.Failure = pb.MessageFailure_MESSAGE_FAILURE_NOT_DEFAULT_SMS_APP
	}
}

// Refusal says why the phone answered a send with st, a status other than SUCCESS.
func (p PhoneState) Refusal(st gmproto.SendMessageResponse_Status) pb.MessageFailure {
	switch {
	case st == gmproto.SendMessageResponse_FAILURE_4:
		return pb.MessageFailure_MESSAGE_FAILURE_NOT_DEFAULT_SMS_APP
	case st == gmproto.SendMessageResponse_FAILURE_3:
		return pb.MessageFailure_MESSAGE_FAILURE_TEMPORARY
	case st == gmproto.SendMessageResponse_FAILURE_2 && p.NoSIM:
		return pb.MessageFailure_MESSAGE_FAILURE_NO_SIM
	default:
		return pb.MessageFailure_MESSAGE_FAILURE_UNSPECIFIED
	}
}
