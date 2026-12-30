package gm

import (
	"context"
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
	return decodeBlocked(resp.DecryptedData)
}

// decodeBlocked decodes the answer's decrypted bytes: libgm decodes action 53 as its
// ListContactsResponse, which keeps one number per contact. No bytes means nobody is blocked.
func decodeBlocked(data []byte) (*gmext.FetchBlockedContactsResponse, error) {
	out := &gmext.FetchBlockedContactsResponse{}
	if err := proto.Unmarshal(data, out); err != nil {
		return nil, fmt.Errorf("decode blocked contacts: %w", err)
	}
	return out, nil
}
