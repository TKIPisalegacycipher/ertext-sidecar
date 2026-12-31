package gm

import (
	"context"

	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
)

// These shadow libgm's methods so that a change to an RCS group, or a spam report to Google, is
// posted once at most, despite libgm's retry on 5xx (onepost.go): a repeated create might make a
// second group, and whether repeating the others is safe isn't known. After a 5xx the error is
// ErrRepeatBlocked and the change may have been made. libgm posts nothing else on these paths.

// UpdateConversation posts a rename or a block with a report once. Other updates, a plain block
// and an unblock included, keep libgm's retries.
func (c *libgmClient) UpdateConversation(ctx context.Context, req *gmproto.UpdateConversationRequest) (*gmproto.UpdateConversationResponse, error) {
	switch req.GetAction() {
	case gmproto.ConversationActionStatus_RENAME_GROUP, gmproto.ConversationActionStatus_BLOCK_AND_REPORT:
		ctx = onePost(ctx)
	}
	return c.Client.UpdateConversation(ctx, req)
}

// GetOrCreateConversation posts a request to create an RCS group once. Without CreateRCSGroup it
// finds what an earlier post made, so it keeps libgm's retries.
func (c *libgmClient) GetOrCreateConversation(ctx context.Context, req *gmproto.GetOrCreateConversationRequest) (*gmproto.GetOrCreateConversationResponse, error) {
	if req.GetCreateRCSGroup() {
		ctx = onePost(ctx)
	}
	return c.Client.GetOrCreateConversation(ctx, req)
}

func (c *libgmClient) LeaveRCSGroup(ctx context.Context, req *gmproto.LeaveRCSGroupRequest) (*gmproto.LeaveRCSGroupResponse, error) {
	return c.Client.LeaveRCSGroup(onePost(ctx), req)
}

func (c *libgmClient) AddParticipantToRCSGroup(ctx context.Context, req *gmproto.AddParticipantToRCSGroupRequest) (*gmproto.AddParticipantToRCSGroupResponse, error) {
	return c.Client.AddParticipantToRCSGroup(onePost(ctx), req)
}

func (c *libgmClient) RemoveParticipantFromRCSGroup(ctx context.Context, req *gmproto.RemoveParticipantFromRCSGroupRequest) (*gmproto.RemoveParticipantFromRCSGroupResponse, error) {
	return c.Client.RemoveParticipantFromRCSGroup(onePost(ctx), req)
}
