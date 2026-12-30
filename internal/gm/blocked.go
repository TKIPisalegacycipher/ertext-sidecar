package gm

import (
	"context"
	"errors"
	"fmt"

	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
)

// FetchBlockedContacts lists the people blocked on the phone (ActionType 53, a read-only query in
// Messages for Web). Reverse-engineered and unverified on a real phone. The web client joins an
// answer that comes in several parts; libgm keeps the first, so a very long list may be cut short.
func (c *libgmClient) FetchBlockedContacts(ctx context.Context) (*gmext.FetchBlockedContactsResponse, error) {
	resp, err := sendWithParams(sessionHandlerOf(c.Client), ctx, libgm.SendMessageParams{
		Action: gmproto.ActionType_FETCH_BLOCKED_CONTACTS,
		Data:   &gmext.FetchBlockedContactsRequest{},
	})
	if err != nil {
		return nil, err
	}
	return blockedAnswer(resp)
}

// blockedAnswer reads the phone's reply. One with no encrypted data is an error, not an empty
// list: it says nothing about who is blocked. A phone with nobody blocked might answer that way,
// which a by-hand check will settle.
func blockedAnswer(resp *libgm.IncomingRPCMessage) (*gmext.FetchBlockedContactsResponse, error) {
	if resp.Message.GetEncryptedData() == nil {
		return nil, errors.New("blocked contacts: the reply has no encrypted data")
	}
	return decodeBlocked(resp.DecryptedData)
}

// decodeBlocked decodes the answer's decrypted bytes: libgm decodes action 53 as its
// ListContactsResponse, which keeps one number per contact. Zero bytes are an empty list.
func decodeBlocked(data []byte) (*gmext.FetchBlockedContactsResponse, error) {
	out := &gmext.FetchBlockedContactsResponse{}
	if err := proto.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("decode blocked contacts: %w", err)
	}
	return out, nil
}
