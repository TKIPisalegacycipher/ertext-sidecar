package server

import (
	"context"
	"strings"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

// listBlockedContacts answers the people blocked on the phone, without blank numbers. Logs the
// count only.
func (s *Server) listBlockedContacts() *pb.Response {
	return s.withClient(requestTimeout, func(ctx context.Context, c gm.Client) *pb.Response {
		resp, err := c.FetchBlockedContacts(ctx)
		if err != nil {
			return errResp(err)
		}
		out := &pb.BlockedContacts{}
		for _, contact := range resp.GetContacts() {
			b := &pb.BlockedContact{Name: contact.GetName()}
			for _, n := range contact.GetNumbers() {
				if strings.TrimSpace(n.GetNumber()) != "" {
					b.Numbers = append(b.Numbers, n.GetNumber())
				}
			}
			out.Contacts = append(out.Contacts, b)
		}
		s.log.Info().Int("contacts", len(out.Contacts)).Msg("listed blocked contacts")
		return &pb.Response{Result: &pb.Response_BlockedContacts{BlockedContacts: out}}
	})
}
