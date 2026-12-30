package server

import (
	"bytes"
	"sync"
	"time"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
)

// cookieSaveInterval is the least time between a save and one for changed cookies alone. Google
// can change cookies on any answer, and each save rewrites Rust's session file.
const cookieSaveInterval = time.Minute

// sessionSaver sends one client's session to Rust as SessionUpdated.
type sessionSaver struct {
	s *Server
	c gm.Client

	// Held from taking the blob to queueing it: libgm fires events from several goroutines, and an
	// older blob must never follow a newer one.
	mu      sync.Mutex
	last    []byte      // what Rust has
	savedAt time.Time   // zero before the first save
	pending *time.Timer // a cookie save waiting for its turn; nil when there is none
}

// save sends the session now, for a new token.
func (v *sessionSaver) save() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.sendLocked()
}

// cookiesChanged saves now if the last save is cookieSaveInterval old, else once it is.
func (v *sessionSaver) cookiesChanged() {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pending != nil {
		return // that save takes these cookies too
	}
	if wait := cookieSaveInterval - time.Since(v.savedAt); !v.savedAt.IsZero() && wait > 0 {
		v.pending = time.AfterFunc(wait, v.flush)
		return
	}
	v.sendLocked()
}

// flush makes a waiting cookie save now. Nothing happens when none is waiting.
func (v *sessionSaver) flush() {
	defer v.s.logPanic("cookie save")
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pending != nil {
		v.sendLocked()
	}
}

// sendLocked sends the session unless Rust has it already or the client was replaced, and settles a
// waiting cookie save.
func (v *sessionSaver) sendLocked() {
	if v.pending != nil {
		v.pending.Stop()
		v.pending = nil
	}
	if v.s.current() != v.c {
		return
	}
	blob, err := v.c.SessionBlob()
	if err != nil {
		v.s.log.Error().Err(err).Msg("marshal refreshed session")
		return
	}
	if bytes.Equal(blob, v.last) {
		return
	}
	v.last, v.savedAt = blob, time.Now()
	v.s.emit(&pb.Event{Body: &pb.Event_SessionUpdated{SessionUpdated: &pb.SessionUpdated{SessionBlob: blob}}})
}
