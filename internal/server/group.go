package server

import (
	"context"
	"fmt"
	"strings"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/translate"
)

// Changes to an RCS group, as mautrix-gmessages makes them. A phone that says no is an answer
// (GroupChanged, REFUSED); an RpcError means it gave none, or was never asked. Errors and logs
// never quote a name or number.

// required refuses a request if any of its fields is blank.
func required(message string, fields ...string) error {
	for _, f := range fields {
		if strings.TrimSpace(f) == "" {
			return badRequest("%s", message)
		}
	}
	return nil
}

// nothingChanged marks an error from the read before a change: the change was never sent, so the
// group is as it was. The code stays the cause's, so only the message says so; ertext.proto
// promises its start to clients.
func nothingChanged(err error) error {
	return fmt.Errorf("nothing was changed: couldn't read the group first: %w", err)
}

// groupChanged logs the phone's answer and builds the response. conv may be nil.
func (s *Server) groupChanged(kind, convID string, done bool, rawStatus int32, conv *pb.Conversation) *pb.Response {
	outcome := pb.GroupOutcome_GROUP_OUTCOME_REFUSED
	if done {
		outcome = pb.GroupOutcome_GROUP_OUTCOME_DONE
	}
	s.log.Info().Str("request", kind).Str("conversation_id", convID).Stringer("outcome", outcome).
		Int32("raw_status", rawStatus).Msg("group change")
	return &pb.Response{Result: &pb.Response_GroupChanged{GroupChanged: &pb.GroupChanged{
		Outcome: outcome, RawStatus: rawStatus, Conversation: conv,
	}}}
}

func (s *Server) renameGroup(r *pb.RenameGroup) *pb.Response {
	id, name := r.GetConversationId(), strings.TrimSpace(r.GetName())
	if err := required("conversation_id and name required", id, name); err != nil {
		return errResp(err)
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.UpdateConversation(ctx, &gmproto.UpdateConversationRequest{
			Action:         gmproto.ConversationActionStatus_RENAME_GROUP,
			ConversationID: id,
			Data: &gmproto.UpdateConversationRequest_RenameData{RenameData: &gmproto.RenameGroupData{
				Name: name,
			}},
		})
		if err != nil {
			return errResp(err)
		}
		return s.groupChanged("rename", id, resp.GetSuccess(), 0, nil)
	})
}

func (s *Server) leaveGroup(r *pb.LeaveGroup) *pb.Response {
	id := r.GetConversationId()
	if err := required("conversation_id required", id); err != nil {
		return errResp(err)
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.LeaveRCSGroup(ctx, &gmproto.LeaveRCSGroupRequest{
			ConversationID: id,
			SIMPayload:     translate.SIMPayload(r.GetSim()),
		})
		if err != nil {
			return errResp(err)
		}
		return s.groupChanged("leave", id, resp.GetSuccess(), 0, nil)
	})
}

// addGroupMember adds a number. Only the phone knows the new participant's id, so after a success
// the conversation is read again; if that fails the add is still done, without it.
func (s *Server) addGroupMember(r *pb.AddGroupMember) *pb.Response {
	id, number := r.GetConversationId(), strings.TrimSpace(r.GetNumber())
	if err := required("conversation_id and number required", id, number); err != nil {
		return errResp(err)
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.AddParticipantToRCSGroup(ctx, &gmproto.AddParticipantToRCSGroupRequest{
			ConversationID: id,
			Participant:    &gmproto.ContactNumber{MysteriousInt: numberPicked, Number: number, Number2: number},
			SIMPayload:     translate.SIMPayload(r.GetSim()),
		})
		if err != nil {
			return errResp(err)
		}
		done := resp.GetStatus() == gmproto.AddParticipantToRCSGroupResponse_SUCCESS
		var conv *pb.Conversation
		if done {
			readCtx, cancel := context.WithTimeout(ctx, s.ReReadTimeout)
			defer cancel()
			switch got, err := c.GetConversation(readCtx, id); {
			case err != nil:
				s.log.Warn().Str("conversation_id", id).Stringer("code", codeFor(err)).Msg("couldn't read the group after an add")
			case got == nil:
				s.log.Warn().Str("conversation_id", id).Msg("no group came back after an add")
			default:
				conv = translate.Conversation(got)
			}
		}
		return s.groupChanged("add", id, done, int32(resp.GetStatus()), conv)
	})
}

// removeGroupMember reads the conversation for the group reference and the participant's
// identifier, which the phone's request takes.
func (s *Server) removeGroupMember(r *pb.RemoveGroupMember) *pb.Response {
	id, participantID := r.GetConversationId(), r.GetParticipantId()
	if err := required("conversation_id and participant_id required", id, participantID); err != nil {
		return errResp(err)
	}
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		conv, err := c.GetConversation(ctx, id)
		if err != nil {
			return errResp(nothingChanged(err))
		}
		// Every group has me in it, so no participants means the read didn't work, not that this
		// one is gone.
		if len(conv.GetParticipants()) == 0 {
			return errResp(nothingChanged(fmt.Errorf("%w: no conversation or no participants", errSendFailed)))
		}
		var target *gmproto.Participant
		for _, p := range conv.GetParticipants() {
			if p.GetID().GetParticipantID() == participantID {
				target = p
				break
			}
		}
		if target == nil { // already gone: the client's list is behind, so it gets this one
			return s.groupChanged("remove", id, true, 0, translate.Conversation(conv))
		}
		if target.GetIsMe() {
			return errResp(badRequest("can't remove yourself: leave the group instead"))
		}
		ref := conv.GetSomeKindOfGroupID()
		if ref == nil {
			ref = &gmproto.SomeKindOfGroupID{ConversationID: id}
		}
		resp, err := c.RemoveParticipantFromRCSGroup(ctx, &gmproto.RemoveParticipantFromRCSGroupRequest{
			ConversationRef: ref,
			Participant:     target.GetID(),
		})
		if err != nil {
			return errResp(err)
		}
		done := resp.GetResult() == gmproto.RemoveParticipantFromRCSGroupResponse_SUCCESS
		return s.groupChanged("remove", id, done, int32(resp.GetResult()), nil)
	})
}
