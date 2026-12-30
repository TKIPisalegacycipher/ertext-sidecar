package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

const (
	outcomeDone    = pb.GroupOutcome_GROUP_OUTCOME_DONE
	outcomeRefused = pb.GroupOutcome_GROUP_OUTCOME_REFUSED
)

var testSim = &pb.Sim{SimNumber: 2, PayloadKind: 1}

// member is a participant of a group, with the identifier the phone knows them by.
func member(id string, isMe bool) *gmproto.Participant {
	return &gmproto.Participant{
		ID:   &gmproto.SmallInfo{ParticipantID: id, Number: "+15550101"},
		IsMe: isMe,
	}
}

// group holds me, a participant without an identifier, and p2.
func group(ref *gmproto.SomeKindOfGroupID) *gmproto.Conversation {
	c := gmConversation("g1")
	c.IsGroupChat = true
	c.SomeKindOfGroupID = ref
	c.Participants = []*gmproto.Participant{member("me", true), {}, member("p2", false)}
	return c
}

func requireChanged(t *testing.T, r *pb.Response, outcome pb.GroupOutcome, raw int32) *pb.GroupChanged {
	t.Helper()
	got := r.GetGroupChanged()
	require.NotNil(t, got, "%v", r.GetError())
	require.Equal(t, outcome, got.GetOutcome())
	require.Equal(t, raw, got.GetRawStatus())
	return got
}

func TestRenameGroup(t *testing.T) {
	for _, tc := range []struct {
		success bool
		want    pb.GroupOutcome
	}{{true, outcomeDone}, {false, outcomeRefused}} {
		h, f := connected(t)
		f.setUpdate(&gmproto.UpdateConversationResponse{Success: tc.success})
		h.send(req(2, &pb.RenameGroup{ConversationId: "g1", Name: "  Hikers "}))
		got := requireChanged(t, h.response(2), tc.want, 0)
		require.Nil(t, got.GetConversation())
		sent := f.gotUpdate()
		require.Equal(t, gmproto.ConversationActionStatus_RENAME_GROUP, sent.GetAction())
		require.Equal(t, "g1", sent.GetConversationID())
		require.Equal(t, "Hikers", sent.GetRenameData().GetName())
		require.NoError(t, h.close())
	}
}

func TestLeaveGroup(t *testing.T) {
	for _, tc := range []struct {
		success bool
		sim     *pb.Sim
		want    pb.GroupOutcome
	}{{true, testSim, outcomeDone}, {false, nil, outcomeRefused}} {
		h, f := connected(t)
		f.setGroup(&gmproto.LeaveRCSGroupResponse{Success: tc.success}, nil, nil, nil)
		h.send(req(2, &pb.LeaveGroup{ConversationId: "g1", Sim: tc.sim}))
		requireChanged(t, h.response(2), tc.want, 0)
		sent := f.gotLeave()
		require.Equal(t, "g1", sent.GetConversationID())
		if tc.sim == nil {
			require.Nil(t, sent.GetSIMPayload())
		} else {
			require.Equal(t, int32(2), sent.GetSIMPayload().GetSIMNumber())
			require.Equal(t, int32(1), sent.GetSIMPayload().GetTwo())
		}
		require.NoError(t, h.close())
	}
}

func TestAddGroupMember(t *testing.T) {
	for _, tc := range []struct {
		status gmproto.AddParticipantToRCSGroupResponse_Status
		want   pb.GroupOutcome
	}{
		{gmproto.AddParticipantToRCSGroupResponse_UNKNOWN_STATUS, outcomeRefused},
		{gmproto.AddParticipantToRCSGroupResponse_SUCCESS, outcomeDone},
		{gmproto.AddParticipantToRCSGroupResponse_FAILURE, outcomeRefused},
		{gmproto.AddParticipantToRCSGroupResponse_UNKNOWN_STATUS_3, outcomeRefused},
		{gmproto.AddParticipantToRCSGroupResponse_Status(99), outcomeRefused},
	} {
		h, f := connected(t)
		f.setGroup(nil, &gmproto.AddParticipantToRCSGroupResponse{Status: tc.status}, nil, group(nil))
		h.send(req(2, &pb.AddGroupMember{ConversationId: "g1", Number: " +15550102 ", Sim: testSim}))
		got := requireChanged(t, h.response(2), tc.want, int32(tc.status))
		sent := f.gotAdd()
		require.Equal(t, "g1", sent.GetConversationID())
		require.Equal(t, int32(2), sent.GetParticipant().GetMysteriousInt())
		require.Equal(t, "+15550102", sent.GetParticipant().GetNumber(), "trimmed")
		require.Equal(t, "+15550102", sent.GetParticipant().GetNumber2())
		require.Equal(t, int32(2), sent.GetSIMPayload().GetSIMNumber())
		if tc.want == outcomeDone {
			require.Equal(t, "g1", got.GetConversation().GetId(), "read again")
			require.Equal(t, "g1", f.gotConversationID())
		} else {
			require.Nil(t, got.GetConversation())
			require.NotContains(t, f.Calls(), "getconversation")
		}
		require.NoError(t, h.close())
	}
}

func TestAddGroupMemberWithoutTheReRead(t *testing.T) {
	for _, readErr := range []error{errors.New("no answer"), nil} { // nil: no conversation came back
		h, f := connected(t)
		f.setGroup(nil, &gmproto.AddParticipantToRCSGroupResponse{
			Status: gmproto.AddParticipantToRCSGroupResponse_SUCCESS,
		}, nil, nil)
		f.setErr("getconversation", readErr)
		h.send(req(2, &pb.AddGroupMember{ConversationId: "g1", Number: "+15550102"}))
		got := requireChanged(t, h.response(2), outcomeDone, 1)
		require.Nil(t, got.GetConversation())
		require.Nil(t, f.gotAdd().GetSIMPayload())
		require.NoError(t, h.close())
	}
}

func TestAddGroupMemberWithAHungReRead(t *testing.T) {
	f := newFake()
	f.setGroup(nil, &gmproto.AddParticipantToRCSGroupResponse{
		Status: gmproto.AddParticipantToRCSGroupResponse_SUCCESS,
	}, nil, nil)
	f.convHangs = true
	h := start(t, f.factory(), func(s *Server) { s.ReReadTimeout = 10 * time.Millisecond })
	h.send(req(1, &pb.Connect{SessionBlob: []byte("sess")}))
	require.NotNil(t, h.response(1).GetAck())
	h.send(req(2, &pb.AddGroupMember{ConversationId: "g1", Number: "+15550102"}))
	got := requireChanged(t, h.response(2), outcomeDone, 1)
	require.Nil(t, got.GetConversation())
	require.NoError(t, h.close())
}

func TestRemoveGroupMember(t *testing.T) {
	ref := &gmproto.SomeKindOfGroupID{ConversationID: "g1", MaybePhoneNumber: "x"}
	for _, tc := range []struct {
		result gmproto.RemoveParticipantFromRCSGroupResponse_Result
		ref    *gmproto.SomeKindOfGroupID
		want   pb.GroupOutcome
	}{
		{gmproto.RemoveParticipantFromRCSGroupResponse_UNKNOWN_RESULT, ref, outcomeRefused},
		{gmproto.RemoveParticipantFromRCSGroupResponse_SUCCESS, ref, outcomeDone},
		{gmproto.RemoveParticipantFromRCSGroupResponse_SUCCESS, nil, outcomeDone},
		{gmproto.RemoveParticipantFromRCSGroupResponse_UNKNOWN_RESULT_2, ref, outcomeRefused},
		{gmproto.RemoveParticipantFromRCSGroupResponse_UNKNOWN_RESULT_3, ref, outcomeRefused},
		{gmproto.RemoveParticipantFromRCSGroupResponse_UNKNOWN_RESULT_4, ref, outcomeRefused},
		{gmproto.RemoveParticipantFromRCSGroupResponse_UNKNOWN_RESULT_5, ref, outcomeRefused},
		{gmproto.RemoveParticipantFromRCSGroupResponse_Result(99), ref, outcomeRefused},
	} {
		h, f := connected(t)
		f.setGroup(nil, nil, &gmproto.RemoveParticipantFromRCSGroupResponse{Result: tc.result}, group(tc.ref))
		h.send(req(2, &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p2"}))
		requireChanged(t, h.response(2), tc.want, int32(tc.result))
		require.Equal(t, "g1", f.gotConversationID())
		sent := f.gotRemove()
		wantRef := tc.ref
		if wantRef == nil {
			wantRef = &gmproto.SomeKindOfGroupID{ConversationID: "g1"}
		}
		require.True(t, proto.Equal(wantRef, sent.GetConversationRef()), "%v", sent.GetConversationRef())
		require.True(t, proto.Equal(member("p2", false).GetID(), sent.GetParticipant()), "%v", sent.GetParticipant())
		require.NoError(t, h.close())
	}
}

func TestRemoveGroupMemberAlreadyGone(t *testing.T) {
	h, f := connected(t)
	f.setGroup(nil, nil, nil, group(nil))
	h.send(req(2, &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p9"}))
	got := requireChanged(t, h.response(2), outcomeDone, 0)
	require.Equal(t, "g1", got.GetConversation().GetId(), "the group as just read")
	require.NotEmpty(t, got.GetConversation().GetParticipants())
	require.NotContains(t, f.Calls(), "remove")
	require.NoError(t, h.close())
}

func TestRemoveGroupMemberRefusesMe(t *testing.T) {
	h, f := connected(t)
	f.setGroup(nil, nil, nil, group(nil))
	h.send(req(2, &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "me"}))
	require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, h.response(2).GetError().GetCode())
	require.NotContains(t, f.Calls(), "remove")
	require.NoError(t, h.close())
}

func TestRemoveGroupMemberWithoutTheConversation(t *testing.T) {
	for _, conv := range []*gmproto.Conversation{nil, gmConversation("g1")} { // none, or no members
		h, f := connected(t)
		f.setGroup(nil, nil, nil, conv)
		h.send(req(2, &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p2"}))
		e := h.response(2).GetError()
		require.Equal(t, pb.ErrorCode_ERROR_CODE_SEND_FAILED, e.GetCode())
		require.True(t, strings.HasPrefix(e.GetMessage(), "nothing was changed: "), e.GetMessage())
		require.NotContains(t, f.Calls(), "remove")
		require.NoError(t, h.close())
	}
}

// The code stays the cause's: SEND_FAILED would claim that the phone answered, and NOT_CONNECTED
// that there is no client. The message says that the group is as it was.
func TestRemoveGroupMemberWhenTheReadFails(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code pb.ErrorCode
	}{
		{errors.New("lost"), pb.ErrorCode_ERROR_CODE_INTERNAL},
		{context.DeadlineExceeded, pb.ErrorCode_ERROR_CODE_TIMEOUT},
		{libgm.ErrPhoneNotResponding, pb.ErrorCode_ERROR_CODE_PHONE_NOT_RESPONDING},
		{libgm.ErrResponseWasAccountChange, pb.ErrorCode_ERROR_CODE_UNAUTHORIZED},
	} {
		h, f := connected(t)
		f.setErr("getconversation", tc.err)
		h.send(req(2, &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p2"}))
		e := h.response(2).GetError()
		require.Equal(t, tc.code, e.GetCode())
		require.True(t, strings.HasPrefix(e.GetMessage(), "nothing was changed: "), e.GetMessage())
		require.Contains(t, e.GetMessage(), tc.err.Error(), "the cause")
		require.NotContains(t, f.Calls(), "remove")
		require.NoError(t, h.close())
	}
}

// Once the remove itself has been sent, the message must not promise that nothing happened.
func TestRemoveGroupMemberWithoutAnAnswerPromisesNothing(t *testing.T) {
	h, f := connected(t)
	f.setGroup(nil, nil, nil, group(nil))
	f.setErr("remove", errors.New("lost"))
	h.send(req(2, &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p2"}))
	require.NotContains(t, h.response(2).GetError().GetMessage(), "nothing was changed")
	require.NoError(t, h.close())
}

func TestGroupChangesRefuseBlankFields(t *testing.T) {
	h, f := connected(t)
	for i, body := range []any{
		&pb.RenameGroup{ConversationId: " ", Name: "Hikers"},
		&pb.RenameGroup{ConversationId: "g1", Name: "  "},
		&pb.LeaveGroup{},
		&pb.AddGroupMember{Number: "+15550102"},
		&pb.AddGroupMember{ConversationId: "g1", Number: " "},
		&pb.RemoveGroupMember{ParticipantId: "p2"},
		&pb.RemoveGroupMember{ConversationId: "g1"},
	} {
		id := uint64(10 + i)
		h.send(req(id, body))
		e := h.response(id).GetError()
		require.Equal(t, pb.ErrorCode_ERROR_CODE_BAD_REQUEST, e.GetCode(), "%T", body)
		require.NotContains(t, e.GetMessage(), "5550102")
		require.NotContains(t, e.GetMessage(), "Hikers")
		require.NotContains(t, e.GetMessage(), "unknown request", "handled")
	}
	require.Equal(t, []string{"new", "config", "connect"}, f.Calls(), "nothing sent")
	require.NoError(t, h.close())
}

func TestGroupChangesWithoutAnAnswerAreErrors(t *testing.T) {
	for _, tc := range []struct {
		call string
		body any
	}{
		{"update", &pb.RenameGroup{ConversationId: "g1", Name: "Hikers"}},
		{"leave", &pb.LeaveGroup{ConversationId: "g1"}},
		{"add", &pb.AddGroupMember{ConversationId: "g1", Number: "+15550102"}},
		{"getconversation", &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p2"}},
		{"remove", &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p2"}},
	} {
		h, f := connected(t)
		f.setGroup(nil, nil, nil, group(nil))
		f.setErr(tc.call, errors.New("lost"))
		h.send(req(2, tc.body))
		e := h.response(2).GetError()
		require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, e.GetCode(), tc.call)
		require.NoError(t, h.close())
	}
}

// Google answered a change with a 5xx, so the client didn't post it again (gm.ErrRepeatBlocked).
// INTERNAL reads as "may have happened", never as a refusal, and the server doesn't ask again.
func TestGroupChangesThatMayHaveHappenedAreInternal(t *testing.T) {
	blocked := fmt.Errorf("post: %w", gm.ErrRepeatBlocked)
	for _, tc := range []struct {
		call  string
		body  any
		calls int
	}{
		{"update", &pb.RenameGroup{ConversationId: "g1", Name: "Hikers"}, 1},
		{"leave", &pb.LeaveGroup{ConversationId: "g1"}, 1},
		{"add", &pb.AddGroupMember{ConversationId: "g1", Number: "+15550102"}, 1},
		{"remove", &pb.RemoveGroupMember{ConversationId: "g1", ParticipantId: "p2"}, 1},
		// The phone's offer of an RCS group, then the create itself.
		{"create", &pb.GetOrCreateConversation{Numbers: []string{"+15550100", "+15550101"}, AllowRcsGroup: true}, 2},
	} {
		h, f := connected(t)
		f.setGroup(nil, nil, nil, group(nil))
		f.setCreate(&gmproto.GetOrCreateConversationResponse{Status: gmproto.GetOrCreateConversationResponse_CREATE_RCS})
		if tc.call == "create" {
			f.mu.Lock()
			f.rcsErr = blocked
			f.mu.Unlock()
		} else {
			f.setErr(tc.call, blocked)
		}
		h.send(req(2, tc.body))
		e := h.response(2).GetError()
		require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, e.GetCode(), tc.call)
		require.Contains(t, e.GetMessage(), "may or may not have taken", tc.call)
		require.NotContains(t, e.GetMessage(), "nothing was changed", tc.call)
		got := 0
		for _, call := range f.Calls() {
			if call == tc.call {
				got++
			}
		}
		require.Equal(t, tc.calls, got, tc.call)
		require.NoError(t, h.close())
	}
}
