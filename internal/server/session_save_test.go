package server

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.mau.fi/mautrix-gmessages/pkg/libgm"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/events"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

func (f *fakeClient) setBlob(b string) {
	f.mu.Lock()
	f.blob = []byte(b)
	f.mu.Unlock()
}

// saves reads every frame already sent and returns the sessions among all events so far, in order,
// with "ERROR" for a connection error. Only for a synctest bubble.
func (h *harness) saves() []string {
	h.t.Helper()
	synctest.Wait()
	for len(h.envs) > 0 {
		if e := h.next().GetEvent(); e != nil {
			h.events = append(h.events, e)
		}
	}
	var out []string
	for _, e := range h.events {
		if up := e.GetSessionUpdated(); up != nil {
			out = append(out, string(up.GetSessionBlob()))
		} else if e.GetConnectionState().GetState() == pb.ConnState_CONN_STATE_ERROR {
			out = append(out, "ERROR")
		}
	}
	return out
}

func changeCookies(f *fakeClient, blobs ...string) {
	for _, b := range blobs {
		f.setBlob(b)
		f.fire(&events.CookiesUpdated{})
	}
}

func TestCookieChangesAreSavedOnceAMinute(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, f := connected(t)
		changeCookies(f, "sess") // what Connect was given
		require.Empty(t, h.saves(), "nothing changed")
		changeCookies(f, "1")
		require.Equal(t, []string{"1"}, h.saves(), "the first is saved at once")
		changeCookies(f, "2")
		time.Sleep(30 * time.Second)
		changeCookies(f, "3")
		require.Equal(t, []string{"1"}, h.saves())
		time.Sleep(30 * time.Second)
		require.Equal(t, []string{"1", "3"}, h.saves(), "one save for both")
		time.Sleep(time.Hour)
		require.Equal(t, []string{"1", "3"}, h.saves())
		require.NoError(t, h.close())
	})
}

func TestANewTokenIsSavedAtOnceWithTheWaitingCookies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h, f := connected(t)
		changeCookies(f, "1", "2")
		f.setBlob("token")
		f.fire(&events.AuthTokenRefreshed{})
		require.Equal(t, []string{"1", "token"}, h.saves())
		time.Sleep(time.Hour)
		require.Equal(t, []string{"1", "token"}, h.saves(), "nothing left waiting")
		require.NoError(t, h.close())
	})
}

func TestWaitingCookiesAreSavedBeforeTheClientGoes(t *testing.T) {
	for _, tc := range []struct {
		name string
		end  func(*harness, *fakeClient)
		want []string
	}{
		{"shutdown", func(h *harness, _ *fakeClient) { require.NoError(h.t, h.close()) }, []string{"1", "2"}},
		{"disconnect", func(h *harness, _ *fakeClient) { h.send(req(2, &pb.Disconnect{})) }, []string{"1", "2"}},
		{"fatal error", func(_ *harness, f *fakeClient) {
			f.fire(&events.ListenFatalError{Error: errors.New("boom")})
		}, []string{"1", "2", "ERROR"}},
		// Rust chose the new Connect's session before it could have these.
		{"replaced", func(h *harness, _ *fakeClient) {
			h.send(req(2, &pb.StartPairing{}))
			time.Sleep(time.Hour)
		}, []string{"1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, pairing := newFake(), newFake()
				h := start(t, func(s []byte) (gmClient, error) {
					if s == nil {
						return pairing.factory()(s)
					}
					return f.factory()(s)
				})
				h.send(req(1, &pb.Connect{SessionBlob: []byte("sess")}))
				require.NotNil(t, h.response(1).GetAck())
				changeCookies(f, "1", "2")
				tc.end(h, f)
				require.Equal(t, tc.want, h.saves())
				_ = h.in.Close()
				synctest.Wait()
			})
		})
	}
}

func TestWaitingCookiesAreSavedWhenConnectIsRefused(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.connectGate = make(chan struct{})
		f.err["connect"] = httpErr("", http.StatusForbidden)
		h := start(t, f.factory())
		h.send(req(1, &pb.Connect{SessionBlob: []byte("sess")}))
		synctest.Wait()
		changeCookies(f, "1", "2") // while Google decides
		require.Equal(t, []string{"1"}, h.saves())
		close(f.connectGate)
		require.Equal(t, pb.ErrorCode_ERROR_CODE_INTERNAL, h.response(1).GetError().GetCode())
		require.Equal(t, []string{"1", "2"}, h.saves())
		require.NoError(t, h.close())
	})
}

// An older session must not be queued after a newer one.
func TestSessionsAreSentInTheOrderTheyWereTaken(t *testing.T) {
	h, f := connected(t)
	gate := make(chan struct{})
	f.mu.Lock()
	f.blob, f.blobGate = []byte("old"), gate
	f.mu.Unlock()
	refresh := func() chan struct{} {
		done := make(chan struct{})
		go func() {
			defer close(done)
			f.fire(&events.AuthTokenRefreshed{})
		}()
		return done
	}
	first := refresh()
	require.Eventually(t, func() bool {
		calls := f.Calls()
		return calls[len(calls)-1] == "blob"
	}, 5*time.Second, time.Millisecond)
	f.setBlob("new")
	second := refresh()
	select { // without the lock, the second overtakes the first here
	case <-second:
	case <-time.After(200 * time.Millisecond):
	}
	close(gate)
	<-first
	<-second
	isSession := func(e *pb.Event) bool { return e.GetSessionUpdated() != nil }
	require.Equal(t, "old", string(h.event(isSession).GetSessionUpdated().GetSessionBlob()))
	require.Equal(t, "new", string(h.event(isSession).GetSessionUpdated().GetSessionBlob()))
	require.NoError(t, h.close())
}

// UNPAIRED would make Rust delete the session and every message, so a link that keeps failing is
// an ERROR however often it happens, on one client or on several.
func TestALinkThatKeepsFailingIsNeverUnpaired(t *testing.T) {
	for name, cause := range map[string]error{
		"403":      fmt.Errorf("%w: %w", libgm.ErrPairingPermissionDenied, events.ErrCallerNoPermission),
		"error 49": fmt.Errorf("%w: %w", libgm.ErrPairingPermissionDenied, events.ErrAttestationRequired),
		"keys":     fmt.Errorf("%w: 20 in a row", libgm.ErrPairingKeysRejected),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFake()
			h := start(t, func(s []byte) (gmClient, error) {
				f = newFake()
				return f.factory()(s)
			})
			for id := range uint64(3) {
				h.send(req(id+1, &pb.Connect{SessionBlob: []byte("s")}))
				require.NotNil(t, h.response(id+1).GetAck())
				for range 2 {
					f.fire(&events.ListenFatalError{Error: cause})
					st := h.event(func(e *pb.Event) bool { return e.GetConnectionState() != nil }).GetConnectionState()
					require.Equal(t, pb.ConnState_CONN_STATE_ERROR, st.GetState())
					require.Contains(t, st.GetDetail(), "remove this account in Settings and add it again")
				}
			}
			require.NoError(t, h.close())
		})
	}
}
