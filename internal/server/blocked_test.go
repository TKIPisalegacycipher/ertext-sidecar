package server

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gmext"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func TestListBlockedContacts(t *testing.T) {
	h, f := connected(t)
	f.setBlocked(&gmext.FetchBlockedContactsResponse{Contacts: []*gmext.BlockedContact{
		{Name: "A", Numbers: []*gmext.ContactNumber{{Number: "+15550100"}, {Number: ""}, {Number: "+15550101"}}},
		{Numbers: []*gmext.ContactNumber{{Number: "+15550102"}}},
	}})
	h.send(req(2, &pb.ListBlockedContacts{}))
	got := h.response(2).GetBlockedContacts().GetContacts()
	require.Len(t, got, 2)
	require.Equal(t, []string{"+15550100", "+15550101"}, got[0].GetNumbers())
	require.Empty(t, got[1].GetName())
	require.NoError(t, h.close())
}

func TestListBlockedContactsFails(t *testing.T) {
	h, f := connected(t)
	f.mu.Lock()
	f.err["blocked"] = errors.New("no answer")
	f.mu.Unlock()
	h.send(req(2, &pb.ListBlockedContacts{}))
	resp := h.response(2)
	require.NotNil(t, resp.GetError())
	require.Nil(t, resp.GetBlockedContacts())
	require.NoError(t, h.close())
}
