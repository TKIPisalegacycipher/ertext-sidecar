package translate_test

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/translate"
)

func connState(t *testing.T, evts []*pb.Event) pb.ConnState {
	t.Helper()
	require.Len(t, evts, 1)
	require.NotNil(t, evts[0].GetConnectionState(), "want ConnectionState, got %v", evts[0])
	return evts[0].GetConnectionState().GetState()
}

func TestEventConnectionStates(t *testing.T) {
	alert := func(a gmproto.AlertType) any { return &gmproto.UserAlertEvent{AlertType: a} }
	cases := []struct {
		in   any
		want pb.ConnState
	}{
		{alert(gmproto.AlertType_BROWSER_ACTIVE), pb.ConnState_CONN_STATE_CONNECTED},
		{alert(gmproto.AlertType_BROWSER_INACTIVE), pb.ConnState_CONN_STATE_TAKEN_ELSEWHERE},
		{alert(gmproto.AlertType_BROWSER_INACTIVE_FROM_TIMEOUT), pb.ConnState_CONN_STATE_TAKEN_ELSEWHERE},
		{alert(gmproto.AlertType_BROWSER_INACTIVE_FROM_INACTIVITY), pb.ConnState_CONN_STATE_TAKEN_ELSEWHERE},
		{&events.PhoneNotResponding{}, pb.ConnState_CONN_STATE_PHONE_OFFLINE},
		{&events.PhoneRespondingAgain{}, pb.ConnState_CONN_STATE_PHONE_ONLINE},
		{&events.ListenTemporaryError{Error: errors.New("dial")}, pb.ConnState_CONN_STATE_NETWORK_DOWN},
		{&events.ListenRecovered{}, pb.ConnState_CONN_STATE_CONNECTED},
		{&events.ListenFatalError{Error: errors.New("boom")}, pb.ConnState_CONN_STATE_ERROR},
		{&events.ListenFatalError{Error: fmt.Errorf("x: %w", events.ErrInvalidCredentials)}, pb.ConnState_CONN_STATE_UNPAIRED},
		{&gmproto.RevokePairData{}, pb.ConnState_CONN_STATE_UNPAIRED},
		{&events.GaiaLoggedOut{}, pb.ConnState_CONN_STATE_UNPAIRED},
		{&events.PingFailed{Error: events.ErrRequestedEntityNotFound, ErrorCount: 1}, pb.ConnState_CONN_STATE_UNPAIRED},
		{&events.ListenFatalError{Error: httpErr("polling", 401)}, pb.ConnState_CONN_STATE_UNPAIRED},
	}
	for _, c := range cases {
		require.Equal(t, c.want, connState(t, translate.Event(c.in)), "%T", c.in)
	}
}

func TestEventIgnored(t *testing.T) {
	require.Nil(t, translate.Event(&events.PingFailed{Error: errors.New("timeout"), ErrorCount: 3}))
	require.Nil(t, translate.Event(&gmproto.UserAlertEvent{AlertType: gmproto.AlertType_CONTACTS_REFRESH_STARTED}))
	require.Nil(t, translate.Event(&gmproto.TypingData{}))
	require.Nil(t, translate.Event("something unknown"))
}

func TestEventConversationsAndMessages(t *testing.T) {
	ready := translate.Event(&events.ClientReady{Conversations: []*gmproto.Conversation{
		{ConversationID: "c1"}, {ConversationID: "c2"},
	}})
	require.Len(t, ready, 2)
	require.Equal(t, "c2", ready[1].GetConversationUpserted().GetConversation().GetId())

	conv := translate.Event(&gmproto.Conversation{ConversationID: "c3"})
	require.Equal(t, "c3", conv[0].GetConversationUpserted().GetConversation().GetId())

	msg := translate.Event(&libgm.WrappedMessage{IsOld: true, Message: &gmproto.Message{
		MessageID: "m1", ConversationID: "c1",
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
	}})
	require.Equal(t, "m1", msg[0].GetMessageUpserted().GetMessage().GetId())
	require.True(t, msg[0].GetMessageUpserted().GetIsOld())

	del := translate.Event(&libgm.WrappedMessage{Message: &gmproto.Message{
		MessageID: "m2", ConversationID: "c1",
		MessageStatus: &gmproto.MessageStatus{Status: gmproto.MessageStatusType_MESSAGE_DELETED},
	}})
	require.Equal(t, &pb.MessageDeleted{ConversationId: "c1", MessageId: "m2"}, del[0].GetMessageDeleted())
}

func TestEventPlaceholderDeletesAreUpserts(t *testing.T) {
	for _, st := range []gmproto.MessageStatusType{gmproto.MessageStatusType_INCOMING_DELETED, gmproto.MessageStatusType_OUTGOING_DELETED} {
		evts := translate.Event(deletedMsg(st))
		require.Len(t, evts, 1, st.String())
		require.Nil(t, evts[0].GetMessageDeleted(), st.String())
		require.Equal(t, pb.MessageStatus_MESSAGE_STATUS_DELETED, evts[0].GetMessageUpserted().GetMessage().GetStatus(), st.String())
	}
}

func TestEventSimsAndResync(t *testing.T) {
	sims := translate.Event(&gmproto.Settings{SIMCards: []*gmproto.SIMCard{{SIMParticipant: &gmproto.SIMParticipant{ID: "p-me"}}}})
	require.Equal(t, "p-me", sims[0].GetSimsUpdated().GetSims()[0].GetParticipantId())
	resync := translate.Event(&events.NoDataReceived{})
	require.NotNil(t, resync[0].GetResyncNeeded())
}

func TestEventPhoneAlerts(t *testing.T) {
	for in, want := range map[gmproto.AlertType]pb.PhoneAlertKind{
		gmproto.AlertType_MOBILE_BATTERY_LOW:      pb.PhoneAlertKind_PHONE_ALERT_KIND_BATTERY_LOW,
		gmproto.AlertType_MOBILE_BATTERY_RESTORED: pb.PhoneAlertKind_PHONE_ALERT_KIND_BATTERY_RESTORED,
		gmproto.AlertType_MOBILE_WIFI_CONNECTION:  pb.PhoneAlertKind_PHONE_ALERT_KIND_WIFI,
		gmproto.AlertType_MOBILE_DATA_CONNECTION:  pb.PhoneAlertKind_PHONE_ALERT_KIND_MOBILE_DATA,
		gmproto.AlertType_RCS_CONNECTION:          pb.PhoneAlertKind_PHONE_ALERT_KIND_RCS_CONNECTED,
	} {
		evts := translate.Event(&gmproto.UserAlertEvent{AlertType: in})
		require.Len(t, evts, 1, in.String())
		require.NotNil(t, evts[0].GetPhoneAlert(), in.String())
		require.Equal(t, want, evts[0].GetPhoneAlert().GetKind(), in.String())
	}
}

func TestEventRcsSettings(t *testing.T) {
	no := false
	evts := translate.Event(&gmproto.Settings{
		SIMCards: []*gmproto.SIMCard{{}},
		RCSSettings: &gmproto.RCSSettings{
			IsEnabled: true, ShowTypingIndicators: true, IsDefaultSMSApp: &no,
		},
	})
	require.Len(t, evts, 2)
	require.NotNil(t, evts[0].GetSimsUpdated())
	got := evts[1].GetRcsSettings()
	require.NotNil(t, got)
	require.True(t, got.GetEnabled())
	require.False(t, got.GetSendReadReceipts())
	require.True(t, got.GetShowTypingIndicators())
	require.NotNil(t, got.DefaultSmsApp)
	require.False(t, got.GetDefaultSmsApp())

	// Not said is not "no".
	evts = translate.Event(&gmproto.Settings{
		SIMCards:    []*gmproto.SIMCard{{}},
		RCSSettings: &gmproto.RCSSettings{SendReadReceipts: true},
	})
	require.Len(t, evts, 2)
	require.Nil(t, evts[1].GetRcsSettings().DefaultSmsApp)
	require.True(t, evts[1].GetRcsSettings().GetSendReadReceipts())

	// A settings event without RCS settings says nothing about them.
	require.Len(t, translate.Event(&gmproto.Settings{}), 1)

	// Without SIM cards the event is partial: a missing field would read as off.
	evts = translate.Event(&gmproto.Settings{RCSSettings: &gmproto.RCSSettings{IsEnabled: true}})
	require.Len(t, evts, 1)
	require.NotNil(t, evts[0].GetSimsUpdated())
}

func TestTyping(t *testing.T) {
	for _, tc := range []struct {
		kind gmproto.TypingTypes
		want bool
	}{{gmproto.TypingTypes_STARTED_TYPING, true}, {gmproto.TypingTypes_STOPPED_TYPING, false}} {
		out := translate.Event(&gmproto.TypingData{
			ConversationID: "c1", User: &gmproto.User{Number: "+15550100"}, Type: tc.kind,
		})
		require.Len(t, out, 1)
		got := out[0].GetTyping()
		require.Equal(t, "c1", got.GetConversationId())
		require.Equal(t, "+15550100", got.GetNumber())
		require.Equal(t, tc.want, got.GetTyping())
	}
}

func TestIsCredentialError(t *testing.T) {
	require.True(t, translate.IsCredentialError(fmt.Errorf("wrap: %w", events.ErrInvalidCredentials)))
	require.True(t, translate.IsCredentialError(events.ErrRequestedEntityNotFound))
	require.False(t, translate.IsCredentialError(errors.New("other")))
	require.False(t, translate.IsCredentialError(nil))
}

func httpErr(action string, code int) error {
	return events.HTTPError{Action: action, Resp: &http.Response{StatusCode: code}}
}

func TestIsCredentialErrorPolling401(t *testing.T) {
	require.True(t, translate.IsCredentialError(httpErr("polling", http.StatusUnauthorized)))
	require.True(t, translate.IsCredentialError(fmt.Errorf("wrap: %w", httpErr("polling", http.StatusUnauthorized))))
	require.False(t, translate.IsCredentialError(httpErr("polling", http.StatusInternalServerError)))
	require.False(t, translate.IsCredentialError(httpErr("downloading avatar", http.StatusUnauthorized)))
	require.False(t, translate.IsCredentialError(events.HTTPError{Action: "polling"})) // nil Resp
}

func TestARefusedLongPollSaysWhatToDo(t *testing.T) {
	fatal := func(err error) *pb.ConnectionState {
		return translate.Event(&events.ListenFatalError{Error: err})[0].GetConnectionState()
	}
	got := fatal(fmt.Errorf("poll: %w", httpErr("polling", 403)))
	require.Equal(t, pb.ConnState_CONN_STATE_ERROR, got.GetState())
	require.Equal(t, translate.LinkRefused, got.GetDetail())
	// Only a 403 is a refusal, and an error without a response has no status.
	require.NotEqual(t, translate.LinkRefused, fatal(httpErr("polling", 500)).GetDetail())
	require.NotPanics(t, func() { fatal(fmt.Errorf("x: %w", events.HTTPError{Action: "polling"})) })
}

func TestEventNilErrorsDoNotPanic(t *testing.T) {
	require.Equal(t, pb.ConnState_CONN_STATE_NETWORK_DOWN, connState(t, translate.Event(&events.ListenTemporaryError{})))
	fatal := translate.Event(&events.ListenFatalError{})
	require.Equal(t, pb.ConnState_CONN_STATE_ERROR, connState(t, fatal))
	require.Empty(t, fatal[0].GetConnectionState().GetDetail())
	require.Nil(t, translate.Event(&events.PingFailed{}))
	require.Nil(t, translate.Event(&libgm.WrappedMessage{}))
	require.Nil(t, translate.Event((*libgm.WrappedMessage)(nil)))
}

func deletedMsg(st gmproto.MessageStatusType) *libgm.WrappedMessage {
	return &libgm.WrappedMessage{Message: &gmproto.Message{
		MessageID: "m9", ConversationID: "c1", MessageStatus: &gmproto.MessageStatus{Status: st},
	}}
}

func TestEventMessageDeleted300(t *testing.T) {
	evts := translate.Event(deletedMsg(gmproto.MessageStatusType_MESSAGE_DELETED))
	require.Len(t, evts, 1)
	require.Equal(t, &pb.MessageDeleted{ConversationId: "c1", MessageId: "m9"}, evts[0].GetMessageDeleted())
}

func TestMobileDBSyncPredicates(t *testing.T) {
	alert := func(a gmproto.AlertType) any { return &gmproto.UserAlertEvent{AlertType: a} }
	syncing, ok := translate.MobileDBSync(alert(gmproto.AlertType_MOBILE_DATABASE_SYNC_STARTED))
	require.True(t, ok)
	require.True(t, syncing)
	syncing, ok = translate.MobileDBSync(alert(gmproto.AlertType_MOBILE_DATABASE_SYNC_COMPLETE))
	require.True(t, ok)
	require.False(t, syncing)
	_, ok = translate.MobileDBSync(alert(gmproto.AlertType_BROWSER_ACTIVE))
	require.False(t, ok)
	_, ok = translate.MobileDBSync(&events.PhoneNotResponding{})
	require.False(t, ok)

	require.True(t, translate.SuppressedDuringDBSync(deletedMsg(gmproto.MessageStatusType_MESSAGE_DELETED)))
	require.False(t, translate.SuppressedDuringDBSync(deletedMsg(gmproto.MessageStatusType_INCOMING_DELETED)))
	require.False(t, translate.SuppressedDuringDBSync(&libgm.WrappedMessage{}))

	done := translate.Event(alert(gmproto.AlertType_MOBILE_DATABASE_SYNC_COMPLETE))
	require.Len(t, done, 1)
	require.NotNil(t, done[0].GetResyncNeeded())
	require.Nil(t, translate.Event(alert(gmproto.AlertType_MOBILE_DATABASE_SYNC_STARTED)))
}

func TestEventPushThrottleEndedResyncs(t *testing.T) {
	alert := func(a gmproto.AlertType) any { return &gmproto.UserAlertEvent{AlertType: a} }
	ended := translate.Event(alert(gmproto.AlertType_PUSH_THROTTLE_ENDED))
	require.Len(t, ended, 1)
	require.NotNil(t, ended[0].GetResyncNeeded())
	require.Nil(t, translate.Event(alert(gmproto.AlertType_PUSH_THROTTLE_STARTED)))
}
