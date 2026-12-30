// Package server runs the sidecar protocol: it reads Request frames, answers each with one
// Response, and forwards libgm events as Event frames. Its only state is the current libgm client.
package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/rs/zerolog"
	"go.mau.fi/mautrix-gmessages/pkg/libgm/gmproto"
	"google.golang.org/protobuf/proto"

	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/frame"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/gm"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/pb"
	"github.com/TKIPisalegacycipher/ertext-sidecar/internal/translate"
)

const ProtocolVersion = 1

const (
	requestTimeout  = 2 * time.Minute
	downloadTimeout = 10 * time.Minute
	uploadTimeout   = 10 * time.Minute
	// reReadTimeout bounds reading a group again after an add: the add has already happened, so its
	// answer mustn't wait out requestTimeout on a read that hangs.
	reReadTimeout = 10 * time.Second
)

type Server struct {
	newClient      gm.Factory
	log            zerolog.Logger
	sidecarVersion string
	libgmVersion   string

	// PairSettle is how long to wait after pairing before reporting success, so the phone saves
	// the pairing first (mautrix-gmessages waits 2 s for the same reason).
	PairSettle time.Duration
	// ReReadTimeout is reReadTimeout; tests shorten it.
	ReReadTimeout time.Duration

	ctx        context.Context // work context: canceled at shutdown; libgm long-poll lives on it
	out        chan *pb.Envelope
	writerDone chan struct{} // closed when the writer exits
	outMu      sync.RWMutex  // guards outClosed and closing out
	outClosed  bool

	mu    sync.Mutex
	cli   gm.Client
	phone translate.PhoneState // what cli's phone last said of itself
	// saver sends cli's session changes to Rust; nil while pairing. Guarded by mu.
	saver *sessionSaver

	handlerMu sync.Mutex // guards stopping and handlers.Add, so no handler starts after Wait
	stopping  bool
	handlers  sync.WaitGroup
}

func New(f gm.Factory, log zerolog.Logger, sidecarVersion, libgmVersion string) *Server {
	return &Server{newClient: f, log: log, sidecarVersion: sidecarVersion, libgmVersion: libgmVersion, PairSettle: 2 * time.Second,
		ReReadTimeout: reReadTimeout}
}

// Run serves until r reaches EOF (nil), ctx is canceled (nil), a frame can't be decoded, or w
// fails (error).
//
// Shutdown order on EOF, ctx cancel or a bad frame: cancel the work context (aborts in-flight
// libgm calls), stop starting handlers and wait for running ones, disconnect libgm, then close the
// output queue so the writer drains every queued Response/Event before Run returns. On a write
// failure Run returns at once. After ctx cancel or a write failure the reader goroutine may stay
// blocked on r, which is fine because the process is about to exit.
func (s *Server) Run(ctx context.Context, r io.Reader, w io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.ctx = ctx
	s.out = make(chan *pb.Envelope, 256)
	s.writerDone = make(chan struct{})

	writeErr := make(chan error, 1)
	go func() {
		err := s.writeLoop(w)
		close(s.writerDone)
		writeErr <- err
	}()

	s.emit(&pb.Event{Body: &pb.Event_Hello{Hello: &pb.Hello{
		ProtocolVersion: ProtocolVersion, SidecarVersion: s.sidecarVersion, LibgmVersion: s.libgmVersion,
	}}})

	readDone := make(chan error, 1)
	go func() { readDone <- s.readLoop(r) }()

	shutdown := func(readErr error) error {
		cancel()
		s.stopHandlers()
		s.replace(nil) // disconnect libgm before exiting
		s.closeOut()
		if err := <-writeErr; err != nil {
			return err
		}
		return readErr
	}
	select {
	case err := <-writeErr:
		cancel()
		s.replace(nil)
		return err
	case readErr := <-readDone:
		return shutdown(readErr)
	case <-ctx.Done(): // parent canceled (signal): shut down without waiting for the reader
		return shutdown(nil)
	}
}

// startHandler registers a request handler, or reports false once shutdown has begun.
func (s *Server) startHandler() bool {
	s.handlerMu.Lock()
	defer s.handlerMu.Unlock()
	if s.stopping {
		return false
	}
	s.handlers.Add(1)
	return true
}

// stopHandlers refuses new handlers and waits for the running ones.
func (s *Server) stopHandlers() {
	s.handlerMu.Lock()
	s.stopping = true
	s.handlerMu.Unlock()
	s.handlers.Wait()
}

func (s *Server) readLoop(r io.Reader) error {
	for {
		buf, err := frame.Read(r)
		if errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("read frame: %w", err)
		}
		var env pb.Envelope
		if err := proto.Unmarshal(buf, &env); err != nil {
			return fmt.Errorf("decode frame: %w", err)
		}
		req := env.GetRequest()
		if req == nil {
			s.log.Warn().Msg("ignoring non-request frame")
			continue
		}
		if !s.startHandler() {
			return nil // shutting down
		}
		go func() {
			defer s.handlers.Done()
			res := s.safeHandle(req)
			s.respond(req, res)
		}()
	}
}

// respond queues res as req's answer, or an error when no frame can hold it: the writer would fail
// on it, which ends Run.
func (s *Server) respond(req *pb.Request, res *pb.Response) {
	res.Id = req.GetId()
	env := &pb.Envelope{Kind: &pb.Envelope_Response{Response: res}}
	if size := proto.Size(env); size > frame.MaxSize {
		s.log.Error().Int("size", size).Uint64("request_id", req.GetId()).
			Str("request", fmt.Sprintf("%T", req.GetBody())).Msg("response too large for a frame")
		res = errResp(errTooLarge)
		res.Id = req.GetId()
		env = &pb.Envelope{Kind: &pb.Envelope_Response{Response: res}}
	}
	s.send(env)
}

// safeHandle runs handle, turning a panic into an INTERNAL error for this request. Only the panic
// value's type is logged: its contents could include message data.
func (s *Server) safeHandle(req *pb.Request) (res *pb.Response) {
	defer func() {
		if p := recover(); p != nil {
			s.log.Error().Str("panic_type", fmt.Sprintf("%T", p)).Uint64("request_id", req.GetId()).
				Str("request", fmt.Sprintf("%T", req.GetBody())).Msg("request handler panicked")
			res = errResp(errInternal)
		}
	}()
	return s.handle(req)
}

// writeLoop writes queued envelopes until s.out is closed and drained, or a write fails.
func (s *Server) writeLoop(w io.Writer) error {
	for env := range s.out {
		b, err := proto.Marshal(env)
		if err == nil {
			err = frame.Write(w, b)
		}
		if err != nil {
			return fmt.Errorf("write frame: %w", err)
		}
	}
	return nil
}

// send queues env for the writer. It deliberately ignores s.ctx so responses produced during
// shutdown are still written; it gives up only when the writer has exited or the queue is closed.
func (s *Server) send(env *pb.Envelope) {
	s.outMu.RLock()
	defer s.outMu.RUnlock()
	if s.outClosed {
		return
	}
	select {
	case s.out <- env:
	case <-s.writerDone:
	}
}

// closeOut stops accepting envelopes; the writer drains what is queued and exits.
func (s *Server) closeOut() {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if !s.outClosed {
		s.outClosed = true
		close(s.out)
	}
}

func (s *Server) emit(e *pb.Event) { s.send(&pb.Envelope{Kind: &pb.Envelope_Event{Event: e}}) }

func (s *Server) current() gm.Client {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cli
}

// replace makes c the current client and disconnects the previous one.
func (s *Server) replace(c gm.Client) { s.replaceWith(c, nil) }

// replaceWith is replace for a client whose session changes saver sends. Without a new client
// (Disconnect, shutdown), the old one's waiting cookie save is made first. With one it is dropped:
// Rust has already chosen the session it connects with.
func (s *Server) replaceWith(c gm.Client, saver *sessionSaver) {
	s.mu.Lock()
	last := s.saver
	s.mu.Unlock()
	if c == nil && last != nil {
		last.flush()
	}
	s.mu.Lock()
	old := s.cli
	s.cli, s.saver = c, saver
	s.phone = translate.PhoneState{}
	s.mu.Unlock()
	if old != nil && old != c {
		old.Disconnect()
	}
}

// phoneState is what the current client's phone last said of itself.
func (s *Server) phoneState() translate.PhoneState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.phone
}

// updatePhone takes a settings event of c's, unless c was superseded.
func (s *Server) updatePhone(c gm.Client, settings *gmproto.Settings) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cli == c {
		s.phone = s.phone.Update(settings)
	}
}

// dropIf clears the slot if c is still current; false means c was superseded.
func (s *Server) dropIf(c gm.Client) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cli != c {
		return false
	}
	s.cli, s.saver = nil, nil
	return true
}

// withClient runs fn against the current client under a request timeout.
func (s *Server) withClient(timeout time.Duration, fn func(context.Context, gm.Client) *pb.Response) *pb.Response {
	c := s.current()
	if c == nil {
		return errResp(errNotConnected)
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	return fn(ctx, c)
}
