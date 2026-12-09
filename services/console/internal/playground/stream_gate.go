package playground

// The streamed call to the gate (ADR 0007, Amendment 3, decisions 1, 2 and 6).

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"time"
)

// ErrFallback means the streamed call did not start and the agent cannot have received the turn, so the caller MAY send it again with Send.
// It is returned only when nothing was passed to Emit and no byte of an event was read. The cases (decision 6): the gate refused the method
// (403), the answer is not an event stream, the runtime refused the call at the protocol level (ErrRefused), or the stream ended with no byte
// at all (ErrNothingRead). It is never returned once a byte was read and no event came (ErrNoFirstEvent): the agent may have acted.
var ErrFallback = errors.New("the streamed call did not start; the turn may be sent without streaming")

// fallback is the error of a streamed call that did not start. It matches ErrFallback and, for the log, says which case it was.
type fallback struct{ why string }

func (f fallback) Error() string      { return ErrFallback.Error() + " (" + f.why + ")" }
func (fallback) Is(target error) bool { return target == ErrFallback }

// FallbackReason names why a streamed call did not start: "method_refused", "not_event_stream", "runtime_refused" or "no_byte". It is "" for any other error.
func FallbackReason(err error) string {
	var f fallback
	if errors.As(err, &f) {
		return f.why
	}
	return ""
}

// NewFallback returns an error that matches ErrFallback, for a Streamer that cannot stream a turn (the demo mode's). reason is for the log.
func NewFallback(reason string) error { return fallback{reason} }

// Streamer is a Sender that can also stream a turn. The route uses it only when the feature is on.
type Streamer interface {
	Sender
	SendStream(ctx context.Context, r Request, h StreamHooks) error
}

// StreamHooks are what the route gives SendStream.
type StreamHooks struct {
	// Opened is called once, when the gate has answered with an event stream and before the first event is read. The route commits its response
	// headers there, so a proxy sees the stream start. It is not called when the call is refused before that (those are plain errors or ErrFallback).
	Opened func()
	// Emit receives each event, in order, from the calling goroutine. An error from it stops the stream.
	Emit func(Event) error
	// WrapFinal makes the value of the final event from the Reply, as StreamOptions.WrapFinal does.
	WrapFinal func(Reply) any
}

// SendStream sends one message with SendStreamingMessage and passes the console's events to h.Emit.
//
// Errors:
//   - an *Error before Opened (the gate's status, no route to the gate, a timeout): nothing was emitted; the route answers it as JSON;
//   - an error that matches ErrFallback: nothing was emitted; the route may call Send;
//   - anything after the first event, or ErrNoFirstEvent: an error event has been emitted already; the route must not send again.
//
// When ctx ends the upstream body is closed at once, so the gate sees its caller go and the read returns.
func (g *Gate) SendStream(ctx context.Context, r Request, h StreamHooks) error {
	ctx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	start := time.Now()
	hreq, hc, traceID, err := g.newCall(ctx, r, "SendStreamingMessage")
	if err != nil {
		return err
	}
	hreq.Header.Set("Accept", "text/event-stream")
	resp, err := hc.Do(hreq)
	if err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return timeoutErr()
		case errors.Is(ctx.Err(), context.Canceled):
			return fail(499, "canceled", "The request was canceled.", "")
		}
		return fail(http.StatusBadGateway, "gate_unreachable",
			"The console cannot reach the A2A gate. Check that the gate is running and that the console's network policy allows it (console.playground in chart values).", "connect")
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		return fallback{"method_refused"} // the gate has no rule for the method: SendMessage may still be allowed. The body is never read.
	}
	if e := statusErr(resp.StatusCode); e != nil {
		return e
	}
	if mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); mt != "text/event-stream" {
		return fallback{"not_event_stream"}
	}
	if h.Opened != nil {
		h.Opened()
	}
	err = Stream(ctx, resp.Body, StreamOptions{TraceID: traceID, Start: start, WrapFinal: h.WrapFinal}, h.Emit)
	switch {
	case errors.Is(err, ErrRefused):
		return fallback{"runtime_refused"}
	case errors.Is(err, ErrNothingRead):
		return fallback{"no_byte"}
	}
	return err
}
