package gm

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"go.mau.fi/util/exhttp"
	"go.mau.fi/util/ptr"
)

// alwaysFails answers every post with a 500, without a network.
type alwaysFails struct{ posts atomic.Int32 }

func (a *alwaysFails) RoundTrip(r *http.Request) (*http.Response, error) {
	a.posts.Add(1)
	return &http.Response{
		StatusCode: http.StatusInternalServerError, Header: http.Header{},
		Body: io.NopCloser(strings.NewReader("")), Request: r,
	}, nil
}

// failingClient is libgm's real client, guarded as NewFactory's, on alwaysFails.
func failingClient() (*libgmClient, *alwaysFails) {
	server := &alwaysFails{}
	settings := exhttp.SensibleClientSettings
	settings.TransportOverride = func(exhttp.ClientSettings) http.RoundTripper { return server }
	return &libgmClient{
		Client: libgm.NewClient(libgm.NewAuthData(), nil, zerolog.Nop(), guardedSettings(settings)),
	}, server
}

func leaveGroup(ctx context.Context, c *libgmClient) error {
	_, err := c.LeaveRCSGroup(ctx, &gmproto.LeaveRCSGroupRequest{ConversationID: "g"})
	return err
}

func readGroup(ctx context.Context, c *libgmClient) error {
	_, err := c.GetConversation(ctx, "g")
	return err
}

func update(action gmproto.ConversationActionStatus) func(context.Context, *libgmClient) error {
	return func(ctx context.Context, c *libgmClient) error {
		_, err := c.UpdateConversation(ctx, &gmproto.UpdateConversationRequest{Action: action, ConversationID: "g"})
		return err
	}
}

func create(rcsGroup *bool) func(context.Context, *libgmClient) error {
	return func(ctx context.Context, c *libgmClient) error {
		_, err := c.GetOrCreateConversation(ctx, &gmproto.GetOrCreateConversationRequest{CreateRCSGroup: rcsGroup})
		return err
	}
}

// synctest's clock skips libgm's waits between posts.
func TestOnlyGroupChangesAndReportsArePostedOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(context.Context, *libgmClient) error
		once bool
	}{
		{"rename", update(gmproto.ConversationActionStatus_RENAME_GROUP), true},
		{"leave", leaveGroup, true},
		{"add", func(ctx context.Context, c *libgmClient) error {
			_, err := c.AddParticipantToRCSGroup(ctx, &gmproto.AddParticipantToRCSGroupRequest{ConversationID: "g"})
			return err
		}, true},
		{"remove", func(ctx context.Context, c *libgmClient) error {
			_, err := c.RemoveParticipantFromRCSGroup(ctx, &gmproto.RemoveParticipantFromRCSGroupRequest{})
			return err
		}, true},
		{"create an RCS group", create(ptr.Ptr(true)), true},
		{"block and report", update(gmproto.ConversationActionStatus_BLOCK_AND_REPORT), true},
		{"block", update(gmproto.ConversationActionStatus_BLOCK), false},
		{"unblock", update(gmproto.ConversationActionStatus_UNBLOCK), false},
		{"find or create without one", create(nil), false},
		{"mark unread", update(gmproto.ConversationActionStatus_MARK_UNREAD), false},
		{"read", readGroup, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c, server := failingClient()
				err := tc.call(t.Context(), c)
				if tc.once {
					require.ErrorIs(t, err, ErrRepeatBlocked)
					require.EqualValues(t, 1, server.posts.Load())
				} else {
					require.ErrorAs(t, err, &events.HTTPError{})
					require.EqualValues(t, libgm.ServerErrorMaxAttempts, server.posts.Load())
				}
			})
		})
	}
}

// The mark is on a call's context, not on the client: a read during or after a change, even with
// the same parent context, keeps its retries.
func TestTheGuardLeavesOtherRequestsAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c, server := failingClient()
		var wg sync.WaitGroup
		var left, read error
		wg.Go(func() { left = leaveGroup(t.Context(), c) })
		wg.Go(func() { read = readGroup(t.Context(), c) })
		wg.Wait()
		require.ErrorIs(t, left, ErrRepeatBlocked)
		require.NotErrorIs(t, read, ErrRepeatBlocked)
		require.EqualValues(t, 1+libgm.ServerErrorMaxAttempts, server.posts.Load())

		server.posts.Store(0)
		require.NotErrorIs(t, readGroup(t.Context(), c), ErrRepeatBlocked)
		require.ErrorIs(t, leaveGroup(t.Context(), c), ErrRepeatBlocked)
		require.EqualValues(t, libgm.ServerErrorMaxAttempts+1, server.posts.Load())
	})
}
