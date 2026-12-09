package server

// The streamed answer of the message route (ADR 0007, Amendment 3).
//
// The same POST /api/v1/agents/{name}/messages answers text/event-stream when the request asks for it (Accept) and the feature is on. Every check of the
// JSON route runs first, so a refusal is the JSON route's own refusal. From the first byte on the answer is a stream of the console's own events
// (playground.EncodeEvent): the page never gets a byte of the runtime's. No state is kept between requests: the stream lives on this request only.
//
// Bounds of one stream: one handler goroutine, one helper goroutine (heartbeat and shutdown), the reader's 64 KiB buffer inside playground.Stream, and
// the answer it collects for the final event. Nothing is queued: an event is written before the next frame is read, so a slow browser slows the read,
// and each write has a deadline (StreamWriteTimeout, 10 s). A browser that does not read for that long loses the stream and its turn slot.

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/playground"
)

const (
	// defaultHeartbeat is how often a comment line goes out, so an ingress or load balancer with an idle timeout above this keeps the connection.
	defaultHeartbeat = 15 * time.Second
	// defaultStreamWriteTimeout is the deadline of each write to the browser.
	defaultStreamWriteTimeout = 10 * time.Second
)

// The causes a stream's context ends with.
var (
	errClientGone = errors.New("the browser went away or does not read")
	errDraining   = errors.New("the console is shutting down")
)

// Audit outcomes of a streamed turn. The line holds no text, only the outcome and the duration.
const (
	outcomeCompleted  = "completed"
	outcomeFailed     = "failed"
	outcomeClientGone = "client_gone"
	outcomeFallback   = "fallback"
)

// wantsStream reports whether the request asks for the event stream: an Accept header that names text/event-stream.
func wantsStream(r *http.Request) bool {
	for _, h := range r.Header.Values("Accept") {
		for _, part := range strings.Split(h, ",") {
			if mt, _, err := mime.ParseMediaType(strings.TrimSpace(part)); err == nil && mt == "text/event-stream" {
				return true
			}
		}
	}
	return false
}

// OpenStreams is the number of streamed turns open on this replica now.
func (s *Server) OpenStreams() int { return int(s.open.Load()) }

// BeginDrain tells every open stream to end with a server_shutdown error event, and makes new streamed turns answer 503. The binary calls it when it
// gets SIGTERM, before http.Server.Shutdown, so the streams end inside the drain time (ADR 0024: 10 s). It is safe to call more than once.
func (s *Server) BeginDrain() { s.drainOnce.Do(func() { close(s.drain) }) }

func (s *Server) draining() bool {
	select {
	case <-s.drain:
		return true
	default:
		return false
	}
}

// sseWriter writes events to the browser. One mutex orders the event writes and the heartbeat; each write has its own deadline and is flushed.
type sseWriter struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	timeout time.Duration
	onFail  func()

	mu     sync.Mutex
	begun  bool
	failed error
}

// begin commits the response: the headers of an event stream, flushed at once so a proxy sees the stream start. It is idempotent.
func (e *sseWriter) begin() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.begun {
		return e.failed
	}
	e.begun = true
	h := e.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	e.w.WriteHeader(http.StatusOK)
	return e.flushLocked()
}

func (e *sseWriter) flushLocked() error {
	if err := e.rc.Flush(); err != nil {
		e.fail(err)
	}
	return e.failed
}

func (e *sseWriter) fail(err error) {
	if e.failed == nil {
		e.failed = err
		e.onFail()
	}
}

// Write is one write with its deadline. It implements io.Writer for playground.EncodeEvent, which writes a whole frame in one call.
func (e *sseWriter) Write(b []byte) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.begun {
		return 0, errors.New("event written before the stream began")
	}
	if e.failed != nil {
		return 0, e.failed
	}
	_ = e.rc.SetWriteDeadline(time.Now().Add(e.timeout))
	n, err := e.w.Write(b)
	if err != nil {
		e.fail(err)
		return n, err
	}
	return n, e.flushLocked()
}

func (e *sseWriter) isBegun() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.begun
}

func (e *sseWriter) err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.failed
}

// heartbeat writes a comment line, only once the stream has begun.
func (e *sseWriter) heartbeat() {
	e.mu.Lock()
	begun := e.begun
	e.mu.Unlock()
	if begun {
		_ = playground.WriteHeartbeat(e)
	}
}

// turn is the state of one streamed turn, for its audit line and its log line.
type turn struct {
	events   int
	started  bool
	finalSet bool
	errSet   bool
}

// streamTurn answers one turn as an event stream. The caller holds the turn slot and has run every check of the JSON route.
func (s *Server) streamTurn(w http.ResponseWriter, r *http.Request, c *call, st playground.Streamer, req playground.Request, name, user string) {
	start := time.Now()
	if s.draining() {
		writeErr(w, http.StatusServiceUnavailable, "shutting_down", "The console is restarting. Send the message again in a moment.")
		return
	}
	s.open.Add(1)
	defer s.open.Add(-1)

	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	wt := s.o.StreamWriteTimeout
	if wt <= 0 {
		wt = defaultStreamWriteTimeout
	}
	hb := s.o.StreamHeartbeat
	if hb <= 0 {
		hb = defaultHeartbeat
	}
	sw := &sseWriter{w: w, rc: http.NewResponseController(w), timeout: wt, onFail: func() { cancel(errClientGone) }}

	// one helper goroutine: the heartbeat, and the end of the stream when the console is told to shut down
	helperDone := make(chan struct{})
	stopHelper := make(chan struct{})
	go func() {
		defer close(helperDone)
		tick := time.NewTicker(hb)
		defer tick.Stop()
		for {
			select {
			case <-tick.C:
				sw.heartbeat()
			case <-s.drain:
				cancel(errDraining)
				return
			case <-stopHelper:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	defer func() { close(stopHelper); <-helperDone }()

	var t turn
	wrap := func(rep playground.Reply) any {
		if rep.Tools == nil {
			rep.Tools = []playground.ToolCall{}
		}
		return messageOut{Reply: rep, Agent: name, Caller: PlaygroundCaller, UserID: user, Demo: s.o.Demo}
	}
	emit := func(e playground.Event) error {
		if err := sw.begin(); err != nil {
			return err
		}
		switch e.Kind {
		case playground.KindStarted:
			t.started = true
		case playground.KindFinal:
			t.finalSet = true
		case playground.KindError:
			t.errSet = true
		}
		t.events++
		return playground.EncodeEvent(sw, e)
	}
	opened := func() { _ = sw.begin() } // the gate answered with a stream: the headers go out now

	err := st.SendStream(ctx, req, playground.StreamHooks{Opened: opened, Emit: emit, WrapFinal: wrap})
	cause := context.Cause(ctx)
	outcome := outcomeCompleted
	switch {
	case errors.Is(err, playground.ErrFallback):
		outcome = outcomeFallback
		if !s.streamFallback(ctx, w, r, c, sw, &t, emit, req, playground.FallbackReason(err)) {
			outcome = "" // a JSON error was sent: the audit line says what the status says
		}
		if cause == errClientGone || sw.err() != nil {
			outcome = outcomeClientGone
		}
	case err == nil:
	case cause == errDraining:
		s.endWith(sw, &t, emit, "server_shutdown", "The console is restarting. The agent may still be working. Send the message again in a moment.")
		outcome = outcomeFailed
	case sw.err() != nil || cause == errClientGone || errors.Is(r.Context().Err(), context.Canceled):
		outcome = outcomeClientGone
	case !sw.isBegun():
		s.playgroundErr(w, r, c, err) // before the first byte: the JSON route's own answer, with its status
		outcome = ""
	default:
		outcome = outcomeFailed // an error event was sent
	}
	if outcome == outcomeCompleted && !t.finalSet {
		outcome = outcomeFailed
	}
	c.outcome, c.duration = outcome, time.Since(start)
	s.o.Log.LogAttrs(r.Context(), slog.LevelInfo, "playground stream", slog.String("request_id", c.RID), slog.String("outcome", outcome),
		slog.Int64("duration_ms", c.duration.Milliseconds()), slog.Int("events", t.events), slog.Int("open_streams", s.OpenStreams()-1))
}

// streamFallback sends the turn without streaming (decision 6) and answers in the stream format: one started event, then final. It reports whether it
// answered as a stream (false: a JSON error was sent instead, before any byte).
func (s *Server) streamFallback(ctx context.Context, w http.ResponseWriter, r *http.Request, c *call, sw *sseWriter, t *turn, emit func(playground.Event) error, req playground.Request, reason string) bool {
	s.o.Log.Info("playground stream fell back", "request_id", c.RID, "reason", reason)
	rep, err := s.o.Playground.Send(ctx, req)
	if err != nil {
		if !sw.isBegun() && context.Cause(ctx) != errDraining {
			s.playgroundErr(w, r, c, err) // nothing was sent: the JSON route's answer, with its status
			return false
		}
		switch context.Cause(ctx) {
		case errClientGone:
			return true
		case errDraining:
			s.endWith(sw, t, emit, "server_shutdown", "The console is restarting. The agent may still be working. Send the message again in a moment.")
			return true
		}
		var pe *playground.Error
		code, msg := "internal", "The console failed to send the message."
		if errors.As(err, &pe) {
			code, msg = pe.Code, pe.Message
		} else if errors.Is(err, context.DeadlineExceeded) {
			code, msg = "timeout", "The agent did not answer in time. Try again, or ask for something smaller."
		}
		s.endWith(sw, t, emit, code, msg)
		return true
	}
	user := req.UserID
	if rep.Tools == nil {
		rep.Tools = []playground.ToolCall{}
	}
	_ = sw.begin()
	if !t.started {
		_ = emit(playground.Event{Kind: playground.KindStarted, TraceID: rep.TraceID, ContextID: rep.ContextID})
	}
	_ = emit(playground.Event{Kind: playground.KindFinal, Final: messageOut{Reply: rep, Agent: req.Agent, Caller: PlaygroundCaller, UserID: user, Demo: s.o.Demo}})
	return true
}

// endWith sends the closing error event, after a started event when none was sent. A failed write is ignored: the browser is gone.
func (s *Server) endWith(sw *sseWriter, t *turn, emit func(playground.Event) error, code, msg string) {
	_ = sw.begin()
	if !t.started {
		if emit(playground.Event{Kind: playground.KindStarted}) != nil {
			return
		}
	}
	_ = emit(playground.Event{Kind: playground.KindError, Code: code, Message: msg})
}

var _ io.Writer = (*sseWriter)(nil)
