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
	"strconv"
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

// Audit outcomes of a streamed turn. The line holds no text, only the outcome and the duration. A fallback that ends in an error is failed.
const (
	outcomeCompleted  = "completed"
	outcomeFailed     = "failed"
	outcomeClientGone = "client_gone"
	outcomeFallback   = "fallback"
	outcomeShutdown   = "server_shutdown" // the turn was sent and cut at the end of the console drain
)

// wantsStream reports whether the request asks for the event stream: an Accept header that lists text/event-stream, in any case, with a quality above 0
// (q=0 says "not this type").
func wantsStream(r *http.Request) bool {
	for _, h := range r.Header.Values("Accept") {
		for _, part := range strings.Split(h, ",") {
			mt, params, err := mime.ParseMediaType(strings.TrimSpace(part))
			if err != nil || mt != "text/event-stream" {
				continue
			}
			if q, ok := params["q"]; ok {
				if f, err := strconv.ParseFloat(q, 64); err == nil && f <= 0 {
					continue
				}
			}
			return true
		}
	}
	return false
}

// OpenStreams is the number of streamed turns open on this replica now.
func (s *Server) OpenStreams() int { return int(s.open.Load()) }

// BeginDrain makes every new turn, streamed or plain, answer 503 shutting_down with a Retry-After. The turns that are already open are NOT touched: they run
// on until they end, and the binary waits for them up to the drain time (console.drainSeconds, ADR 0024 Amendment 2). It is safe to call more than once.
func (s *Server) BeginDrain() { s.drainOnce.Do(func() { close(s.drain) }) }

// CutStreams ends the turns that are still open when the drain time is over: a stream ends with a server_shutdown error event, a plain turn with 503
// shutting_down. The binary calls it at the end of the drain, before the connections are closed. It is safe to call more than once.
func (s *Server) CutStreams() { s.cutOnce.Do(func() { close(s.cut) }) }

// shuttingDown answers a new turn while the console drains.
func shuttingDown(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "5")
	writeErr(w, http.StatusServiceUnavailable, "shutting_down", "The console is restarting. Send the message again in a moment.")
}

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
	_ = e.rc.SetWriteDeadline(time.Now().Add(e.timeout)) // the deadline of the connection moves before the first byte, not only before each event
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

// sessionSlot takes one of the open streamed turns a session may hold; it reports false when the session is at its cap. Until console login a session
// is the console token (the user id is derived from it), so the cap is per replica and per token. release gives the slot back.
func (s *Server) sessionSlot(user string) (release func(), ok bool) {
	limit := s.o.PlaygroundSessionCap
	if limit <= 0 {
		limit = max(1, cap(s.turns)/4)
	}
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	if s.sess[user] >= limit {
		return nil, false
	}
	s.sess[user]++
	return func() {
		s.sessMu.Lock()
		defer s.sessMu.Unlock()
		if s.sess[user]--; s.sess[user] <= 0 {
			delete(s.sess, user)
		}
	}, true
}

const shutdownMessage = "The console is restarting. The agent may still be working. Send the message again in a moment."

// streamTurn answers one turn as an event stream. The caller holds the turn slot and has run every check of the JSON route. What can still be refused
// with a plain JSON error and its status is decided here before the gate is called: the drain and the session cap. From then on the stream is open
// (headers and a first comment line are sent at once, so no proxy sees a silent connection) and every failure is an event.
func (s *Server) streamTurn(w http.ResponseWriter, r *http.Request, c *call, st playground.Streamer, req playground.Request, name, user string) {
	start := time.Now()
	if s.draining() {
		shuttingDown(w)
		return
	}
	release, ok := s.sessionSlot(user)
	if !ok {
		tooMany(w, "busy", "You already have several turns running. Wait for one to finish.", 5*time.Second)
		return
	}
	// deferred calls run last in, first out: the stream is counted as closed only after its session slot is free, so a client
	// (or a test) that sees OpenStreams drop can send its next turn at once and is not refused as busy
	s.open.Add(1)
	defer s.open.Add(-1)
	defer release()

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
			case <-s.cut:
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

	// the stream starts now, before the wait for the gate
	if sw.begin() == nil {
		sw.heartbeat()
	}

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

	err := st.SendStream(ctx, req, playground.StreamHooks{Emit: emit, WrapFinal: wrap})
	cause := context.Cause(ctx)
	outcome := outcomeCompleted
	switch {
	case errors.Is(err, playground.ErrFallback):
		outcome = outcomeFallback
		s.streamFallback(ctx, sw, &t, emit, req, playground.FallbackReason(err), c.RID)
	case err == nil:
	case cause == errDraining:
		outcome = outcomeShutdown
		s.endWith(sw, &t, emit, "server_shutdown", shutdownMessage)
	case sw.err() != nil || cause == errClientGone || errors.Is(r.Context().Err(), context.Canceled):
		outcome = outcomeClientGone
	default:
		// an error before the first event (the gate's status, no route to the gate, a timeout): the stream is open, so it is an event
		code, msg := errorEventOf(err)
		if !t.errSet {
			s.endWith(sw, &t, emit, code, msg)
		}
	}
	switch {
	case outcome == outcomeClientGone || sw.err() != nil:
		outcome = outcomeClientGone
	case outcome == outcomeShutdown:
	case t.errSet || !t.finalSet:
		outcome = outcomeFailed
	}
	c.outcome, c.duration = outcome, time.Since(start)
	s.o.Log.LogAttrs(r.Context(), slog.LevelInfo, "playground stream", slog.String("request_id", c.RID), slog.String("outcome", outcome),
		slog.Int64("duration_ms", c.duration.Milliseconds()), slog.Int("events", t.events), slog.Int("open_streams", s.OpenStreams()-1))
}

// errorEventOf is the code and the sentence of an error that stopped a turn: the sentence of the *Error, or a fixed one. Never text of the gate.
func errorEventOf(err error) (code, msg string) {
	var pe *playground.Error
	switch {
	case errors.As(err, &pe):
		return pe.Code, pe.Message
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout", "The agent did not answer in time. Try again, or ask for something smaller."
	}
	return "internal", "The console failed to send the message."
}

// streamFallback sends the turn without streaming (decision 6) and answers in the stream format: one started event, then final. The call runs inside the
// time left of the turn (ctx carries the turn's deadline, so it never starts a fresh full timeout) and the heartbeat goes on while it runs. A failure is an
// error event, and the audit line of that turn says failed.
func (s *Server) streamFallback(ctx context.Context, sw *sseWriter, t *turn, emit func(playground.Event) error, req playground.Request, reason, rid string) {
	s.o.Log.Info("playground stream fell back", "request_id", rid, "reason", reason)
	rep, err := s.o.Playground.Send(ctx, req)
	if err != nil {
		switch context.Cause(ctx) {
		case errClientGone:
			return
		case errDraining:
			s.endWith(sw, t, emit, "server_shutdown", shutdownMessage)
			return
		}
		var pe *playground.Error
		if errors.As(err, &pe) && pe.Detail != "" {
			s.o.Log.Warn("playground", "request_id", rid, "code", pe.Code, "detail", pe.Detail)
		}
		code, msg := errorEventOf(err)
		s.endWith(sw, t, emit, code, msg)
		return
	}
	if rep.Tools == nil {
		rep.Tools = []playground.ToolCall{}
	}
	if !t.started {
		if emit(playground.Event{Kind: playground.KindStarted, TraceID: rep.TraceID, ContextID: rep.ContextID}) != nil {
			return
		}
	}
	_ = emit(playground.Event{Kind: playground.KindFinal, Final: messageOut{Reply: rep, Agent: req.Agent, Caller: PlaygroundCaller, UserID: req.UserID, Demo: s.o.Demo}})
}

// endWith sends the closing error event, after a started event when none was sent. A failed write is ignored: the browser is gone.
func (s *Server) endWith(sw *sseWriter, t *turn, emit func(playground.Event) error, code, msg string) {
	if !t.started {
		if emit(playground.Event{Kind: playground.KindStarted}) != nil {
			return
		}
	}
	_ = emit(playground.Event{Kind: playground.KindError, Code: code, Message: msg})
}

var _ io.Writer = (*sseWriter)(nil)
