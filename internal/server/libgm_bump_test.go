package server

import (
	"errors"
	"fmt"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"go.mau.fi/util/ptr"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func isState(e *pb.Event) bool { return e.GetConnectionState() != nil }

func TestCookieChangeBecomesSessionUpdated(t *testing.T) {
	h, f := connected(t)
	f.mu.Lock()
	f.blob = []byte("new cookies")
	f.mu.Unlock()
	f.fire(&events.CookiesUpdated{})
	up := h.event(func(e *pb.Event) bool { return e.GetSessionUpdated() != nil })
	require.Equal(t, []byte("new cookies"), up.GetSessionUpdated().GetSessionBlob())
	require.NoError(t, h.close())
}

// clients hands out fakes in order, one per Connect.
func clients(t *testing.T, fakes ...*fakeClient) *harness {
	t.Helper()
	var n atomic.Int32
	return start(t, func(s []byte) (gmClient, error) { return fakes[n.Add(1)-1].factory()(s) })
}

func (h *harness) connect(id uint64) {
	h.t.Helper()
	h.send(req(id, &pb.Connect{SessionBlob: []byte("s")}))
	require.NotNil(h.t, h.response(id).GetAck())
}

func TestRelinkErrorsUnpairOnlyWhenTheNextClientHitsThemToo(t *testing.T) {
	for _, cause := range []error{libgm.ErrPairingPermissionDenied, libgm.ErrPairingKeysRejected} {
		t.Run(cause.Error(), func(t *testing.T) {
			fatal := &events.ListenFatalError{Error: fmt.Errorf("%w: again", cause)}
			a, b := newFake(), newFake()
			h := clients(t, a, b)
			h.connect(1)
			for range 2 { // one client saying it twice is still one try
				a.fire(fatal)
				st := h.event(isState).GetConnectionState()
				require.Equal(t, pb.ConnState_CONN_STATE_ERROR, st.GetState())
				require.Contains(t, st.GetDetail(), cause.Error())
			}
			h.connect(2)
			b.fire(fatal)
			require.Equal(t, pb.ConnState_CONN_STATE_UNPAIRED, h.event(isState).GetConnectionState().GetState())
			require.NoError(t, h.close())
		})
	}
}

func TestAnAnswerFromThePhoneClearsARelinkError(t *testing.T) {
	fatal := &events.ListenFatalError{Error: libgm.ErrPairingPermissionDenied}
	a, b := newFake(), newFake()
	h := clients(t, a, b)
	h.connect(1)
	a.fire(fatal)
	h.event(isState)
	h.connect(2)
	b.setList(&gmproto.ListConversationsResponse{})
	h.send(req(3, &pb.ListConversations{}))
	require.NotNil(t, h.response(3).GetConversationPage())
	b.fire(fatal)
	require.Equal(t, pb.ConnState_CONN_STATE_ERROR, h.event(isState).GetConnectionState().GetState())
	require.NoError(t, h.close())
}

func TestCodesForNewLibgmErrors(t *testing.T) {
	require.Equal(t, pb.ErrorCode_ERROR_CODE_UNAUTHORIZED, codeFor(fmt.Errorf("send: %w", libgm.ErrResponseWasAccountChange)))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, codeFor(libgm.ErrNoServerResponse))
	require.Contains(t, signInRejected(events.ErrAttestationRequired).Error(), "error 49")
	require.NotErrorIs(t, signInRejected(events.ErrCallerNoPermission), errAttestationRequired)
}

func contactPage(next string, ids ...string) *gmproto.ListContactsResponse {
	page := &gmproto.ListContactsResponse{NextPageToken: next}
	for _, id := range ids {
		page.Contacts = append(page.Contacts, &gmproto.Contact{ContactID: id, Number: &gmproto.ContactNumber{Number: "+15550100"}})
	}
	return page
}

func listAll(t *testing.T, pages func(string) (*gmproto.ListContactsResponse, error)) (*pb.Response, []string) {
	t.Helper()
	h, f := connected(t)
	f.mu.Lock()
	f.pages = pages
	f.mu.Unlock()
	h.send(req(2, &pb.ListContacts{}))
	resp := h.response(2)
	require.NoError(t, h.close())
	f.mu.Lock()
	defer f.mu.Unlock()
	return resp, f.pageTokens
}

func contactIDs(resp *pb.Response) []string {
	var ids []string
	for _, c := range resp.GetContacts().GetContacts() {
		ids = append(ids, c.GetContactId())
	}
	return ids
}

func TestListContactsPagesToTheEnd(t *testing.T) {
	resp, tokens := listAll(t, func(token string) (*gmproto.ListContactsResponse, error) {
		return map[string]*gmproto.ListContactsResponse{
			"": contactPage("p2", "k1", "k2"), "p2": contactPage("p3"), "p3": contactPage("", "k3"),
		}[token], nil
	})
	require.Equal(t, []string{"k1", "k2", "k3"}, contactIDs(resp), "an empty page doesn't end the list")
	require.Equal(t, []string{"", "p2", "p3"}, tokens)
}

func TestListContactsStopsAtARepeatedToken(t *testing.T) {
	resp, tokens := listAll(t, func(token string) (*gmproto.ListContactsResponse, error) {
		return map[string]*gmproto.ListContactsResponse{
			"": contactPage("a", "k1"), "a": contactPage("b", "k2"), "b": contactPage("a", "k3"),
		}[token], nil
	})
	require.Equal(t, []string{"k1", "k2", "k3"}, contactIDs(resp))
	require.Equal(t, []string{"", "a", "b"}, tokens)
}

func TestListContactsStopsAtThePageLimit(t *testing.T) {
	n := 0
	resp, tokens := listAll(t, func(string) (*gmproto.ListContactsResponse, error) {
		n++
		return contactPage(strconv.Itoa(n), "k"), nil
	})
	require.Len(t, contactIDs(resp), maxContactPages)
	require.Len(t, tokens, maxContactPages)
}

func TestListContactsKeepsWhatItHasWhenALaterPageFails(t *testing.T) {
	resp, _ := listAll(t, func(token string) (*gmproto.ListContactsResponse, error) {
		if token == "" {
			return contactPage("p2", "k1"), nil
		}
		return nil, libgm.ErrPhoneNotResponding
	})
	require.Equal(t, []string{"k1"}, contactIDs(resp))

	resp, _ = listAll(t, func(string) (*gmproto.ListContactsResponse, error) { return nil, libgm.ErrPhoneNotResponding })
	require.Equal(t, pb.ErrorCode_ERROR_CODE_PHONE_NOT_RESPONDING, resp.GetError().GetCode())
}

func TestFullMediaInTheAnswerIsSentOn(t *testing.T) {
	h, f := connected(t)
	answer := func(mediaID string) *gmproto.Message {
		return &gmproto.Message{
			// Nested ids only: libgm doesn't fill in this answer's.
			AnotherMessageID:  &gmproto.AnotherMessageID{MessageID: "m9"},
			SomeKindOfGroupID: &gmproto.SomeKindOfGroupID{ConversationID: "c1"},
			MessageStatus:     &gmproto.MessageStatus{Status: gmproto.MessageStatusType_INCOMING_COMPLETE},
			MessageInfo: []*gmproto.MessageInfo{{ActionMessageID: ptr.Ptr("a1"), Data: &gmproto.MessageInfo_MediaContent{
				MediaContent: &gmproto.MediaContent{MediaID: mediaID},
			}}},
		}
	}
	ask := func(id uint64, msg *gmproto.Message, err error) {
		f.mu.Lock()
		f.fullResp, f.err["fullsize"] = msg, err
		f.mu.Unlock()
		h.send(req(id, &pb.RequestFullMedia{MessageId: "m9", ActionMessageId: "a1"}))
		h.response(id)
	}
	ask(2, answer(""), nil) // no original yet
	ask(3, answer("orig"), errors.New("failed"))
	for _, e := range h.events {
		require.Nil(t, e.GetMessageUpserted())
	}
	ask(4, answer("orig"), nil)
	up := h.event(func(e *pb.Event) bool { return e.GetMessageUpserted() != nil }).GetMessageUpserted()
	require.True(t, up.GetIsOld(), "never notifies")
	require.Equal(t, "m9", up.GetMessage().GetId())
	require.Equal(t, "c1", up.GetMessage().GetConversationId())
	require.Equal(t, "orig", up.GetMessage().GetMedia()[0].GetMediaId())
	require.NoError(t, h.close())
}
