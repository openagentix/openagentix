package playground

// Progress of a streamed turn (ADR 0007, Amendment 3, decision 2).
//
// Stream reads the runtime's A2A server-sent events and turns them into the console's own small, closed set of events: started, model,
// tool, text, final and error. This file and playground.go are the adapter side: the words of the runtime (artifact updates, function
// calls, usage metadata) stay here and never reach the browser. The encoder in event.go writes the console's own frames.
//
// What an event may carry: the number of a model call, a tool's name, phase and outcome, a part of the answer, and the final reply.
// Never a tool argument, a tool result, the status text of a working task, or any other runtime field.
//
// Memory of one stream: one 64 KiB read buffer, one frame buffer (at most MaxFrameBytes, reused), one decode of a frame, and, for the final
// event, the reply and its encoded frame. The frame buffer is dropped before the reply is built. See TestStreamMemory for the measured peak.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// Limits of a streamed turn.
const (
	// MaxStreamEvents is the most model, tool and text events one turn sends. Past it the console sends no more of them and still sends final.
	MaxStreamEvents = 2000
	// MaxEventBytes is the most one event of the console's own stream holds, except final (see MaxFinalBytes).
	MaxEventBytes = 64 << 10
	// MaxFinalBytes is the most the final event holds. The final event carries the whole answer (up to 1 MiB of text, as the JSON route does),
	// so it cannot share the limit of a step event.
	MaxFinalBytes = 2 << 20
	// MaxStreamText is the most answer text one turn sends as text events.
	MaxStreamText = 1 << 20
	// MaxStreamTools is the most distinct tools one turn announces, as the JSON route reports.
	MaxStreamTools = maxTools
	// MaxFrameBytes is the largest frame of the runtime's stream the console reads: the same bound as the non-streamed answer.
	MaxFrameBytes = DefaultMaxResponse
	// MaxStreamBytes is the most the console reads from one stream in all.
	MaxStreamBytes = 16 << 20

	textChunk = 8 << 10 // a text part is cut into events of at most this many bytes, so one event stays far below MaxEventBytes
)

// The kinds of event, and the only ones.
const (
	KindStarted = "started"
	KindModel   = "model"
	KindTool    = "tool"
	KindText    = "text"
	KindFinal   = "final"
	KindError   = "error"
)

var (
	// ErrNothingRead means not one byte came from the stream before it ended or failed. The request may not have reached the agent, so the
	// caller MAY fall back to the non-streamed call (decision 6). Nothing was sent to emit.
	ErrNothingRead = errors.New("no byte was read from the stream")
	// ErrNotSupported means the runtime's first frame was a JSON-RPC error that says streaming is not supported (code -32004 or -32601, or those
	// words: see notSupported): the runtime refused the method before it did anything. The caller MAY fall back to the non-streamed call. Nothing
	// was sent to emit. Any other JSON-RPC error as the first frame is NOT this: the runtime may have started work, so it ends the turn with a
	// started and an error event and the caller must not send the turn again.
	ErrNotSupported = errors.New("the runtime says streaming is not supported")
	// ErrNoFirstEvent means bytes were read (headers' body, comments, frames the console does not know) and then the stream ended before the
	// first event. The agent may already be working or have acted, so the caller MUST NOT send the turn again. Stream has sent a started and
	// an error event; the returned error is an *Error that also matches this one with errors.Is.
	ErrNoFirstEvent = errors.New("the stream ended before its first event")
	// ErrEventTooLarge is returned by EncodeEvent for an event over its limit. Nothing is written.
	ErrEventTooLarge = errors.New("the event is larger than its limit")

	errFrameTooLarge  = errors.New("frame too large")
	errStreamTooLarge = errors.New("stream too large")
)

// noFirstEvent is the *Error of a stream that ended before its first event; it matches ErrNoFirstEvent.
type noFirstEvent struct{ inner *Error }

func (e noFirstEvent) Error() string      { return e.inner.Message }
func (noFirstEvent) Is(target error) bool { return target == ErrNoFirstEvent }
func (e noFirstEvent) Unwrap() error      { return e.inner }

// Event is one event of the console's own stream. Which fields are set depends on Kind; EncodeEvent writes only the fields of that kind.
type Event struct {
	Kind string

	TraceID   string // started
	ContextID string // started

	N       int    // model: the number of the model call; tool: the number of the tool call, both from 1
	Name    string // tool
	Phase   string // tool: called or done
	Outcome string // tool, with done: ok, error or unknown

	Delta string // text

	Final any // final: a Reply, or what StreamOptions.WrapFinal made of it
	// Encoded is set by Stream on a final event: the whole frame, already encoded, so the route writes it and does not encode the reply a
	// second time. EncodeEvent writes it as it is.
	Encoded []byte

	Code    string // error
	Message string // error
}

// StreamOptions are what the caller knows about the turn.
type StreamOptions struct {
	// TraceID is the trace id the console sent to the gate. It goes in the started event and in the Reply.
	TraceID string
	// Start is when the call to the gate began; it sets Reply.DurationMs. Zero: when Stream was called.
	Start time.Time
	// Now is the clock, for tests. Nil: time.Now.
	Now func() time.Time
	// WrapFinal makes the value of the final event from the Reply (the route wraps it as it does for the JSON answer). Nil: the Reply.
	WrapFinal func(Reply) any
}

// Stream reads the runtime's stream from r and calls emit for each event, in order. emit is called from the calling goroutine and Stream
// waits for it, so a slow reader slows the read and nothing is queued. An error from emit stops the stream and is returned.
//
// It returns nil after it sent final. After it sent an error event it returns the same *Error; the first event is always a started event
// (with what is known), so a page has one state machine.
//
// Fallback to the non-streamed call is safe only when the agent cannot have received the turn. Stream tells the two cases apart:
//   - ErrNothingRead or ErrNotSupported: nothing was sent to emit and the caller MAY fall back;
//   - ErrNoFirstEvent: bytes were read but no event came. The caller MUST NOT send the turn again (the agent may already have acted). The
//     error event has been sent.
//
// When the context ends Stream returns the context's error without sending an event, except for a deadline, which is sent as a timeout error.
// If r is an io.Closer, Stream closes it when the context ends, so a blocked read returns at once.
func Stream(ctx context.Context, r io.Reader, o StreamOptions, emit func(Event) error) error {
	if c, ok := r.(io.Closer); ok {
		stop := context.AfterFunc(ctx, func() { _ = c.Close() })
		defer stop()
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Start.IsZero() {
		o.Start = o.Now()
	}
	lr := &limitedReader{r: r, left: MaxStreamBytes}
	fr := &frameReader{br: bufio.NewReaderSize(lr, 64<<10)}
	m := &mapper{o: o, emit: emit, fr: fr, lr: lr, calls: map[string]*toolState{}, pending: map[string]pendingResult{}}
	for {
		if err := ctx.Err(); err != nil {
			return m.ctxErr(err)
		}
		data, err := fr.next()
		if err != nil {
			return m.readErr(ctx, err)
		}
		if done, err := m.frame(data); err != nil || done {
			return err
		}
		if cap(fr.data) > 256<<10 {
			fr.data = nil // a big frame's buffer is not kept for the rest of the turn
		}
	}
}

// toolState is one announced tool call.
type toolState struct {
	n    int
	name string
	done bool
}

// pendingResult is a tool result that came before its call.
type pendingResult struct{ name, outcome string }

type mapper struct {
	o    StreamOptions
	emit func(Event) error
	fr   *frameReader
	lr   *limitedReader

	started   bool
	events    int // model, tool and text events sent
	model     int
	textBytes int
	tools     int
	calls     map[string]*toolState // by tool call id
	open      []*toolState          // announced calls with no result yet, in order
	anon      []*toolState          // calls without an id: no result can match them
	pending   map[string]pendingResult
	pendOrder []string
}

func (m *mapper) send(e Event) error { return m.emit(e) }

// step sends a model, tool or text event unless the turn is past its cap.
func (m *mapper) step(e Event) error {
	if m.events >= MaxStreamEvents {
		return nil
	}
	m.events++
	return m.send(e)
}

func (m *mapper) ensureStarted(contextID string) error {
	if m.started {
		return nil
	}
	m.started = true
	return m.send(Event{Kind: KindStarted, TraceID: m.o.TraceID, ContextID: safeContextID(contextID)})
}

// fail sends the error event, after a started event if none was sent, and returns the error.
func (m *mapper) fail(e *Error) error {
	if err := m.ensureStarted(""); err != nil {
		return err
	}
	if err := m.send(Event{Kind: KindError, Code: e.Code, Message: e.Message}); err != nil {
		return err
	}
	return e
}

func (m *mapper) ctxErr(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return m.fail(timeoutErr())
	}
	return err
}

func (m *mapper) readErr(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return m.ctxErr(cerr)
	}
	switch {
	case errors.Is(err, errFrameTooLarge), errors.Is(err, errStreamTooLarge):
		return m.fail(fail(502, "response_too_large", "The agent's answer is larger than the console reads.", "stream too large"))
	case !m.started && m.lr.read == 0:
		return ErrNothingRead
	case !m.started:
		e := fail(502, "gate_unreachable", "The connection to the A2A gate broke before the agent's first event. The agent may still be working.", "no first event")
		err := m.fail(e)
		var pe *Error
		if errors.As(err, &pe) {
			return noFirstEvent{pe}
		}
		return err // emit failed
	}
	return m.fail(fail(502, "gate_unreachable", "The connection to the A2A gate broke while the answer was coming.", "stream ended"))
}

// finalStates are the task states after which no more events come: the task ended, or waits for the person.
var finalStates = map[string]bool{"completed": true, "failed": true, "rejected": true, "canceled": true, "input_required": true, "auth_required": true}

// frame handles one frame of the runtime's stream. It reports done after final.
func (m *mapper) frame(data []byte) (done bool, err error) {
	var out rpcResponse
	jerr := json.Unmarshal(data, &out) // the one decode of the frame
	if jerr != nil {
		return false, m.fail(fail(502, "agent_error", "The agent's answer was not in the expected form.", "malformed"))
	}
	if len(out.Error) > 0 && string(out.Error) != "null" {
		if !m.started && notSupported(out.Error) {
			return false, ErrNotSupported
		}
		return false, m.fail(fail(502, "agent_error", "The agent returned an error and no answer.", "rpc error"))
	}
	res := out.Result
	switch {
	case res.Task != nil:
		if err := m.ensureStarted(res.Task.ContextID); err != nil {
			return false, err
		}
		state := strings.ToLower(strings.TrimPrefix(res.Task.Status.State, "TASK_STATE_"))
		if !finalStates[state] {
			return false, nil
		}
		return true, m.final(out)
	case res.Message != nil:
		if err := m.ensureStarted(""); err != nil {
			return false, err
		}
		return true, m.final(out)
	case res.ArtifactUpdate != nil:
		u := res.ArtifactUpdate
		if err := m.ensureStarted(u.ContextID); err != nil {
			return false, err
		}
		return false, m.parts(u.Artifact.Metadata, u.Artifact.Parts)
	case res.StatusUpdate != nil:
		// the status text of a working task is never passed on
		return false, m.ensureStarted(res.StatusUpdate.ContextID)
	}
	return false, nil // an event kind the console does not know
}

func (m *mapper) final(out rpcResponse) error {
	m.fr.data = nil // the frame buffer is not needed any more: do not hold it while the reply and its frame are built
	if err := m.flushTools(); err != nil {
		return err
	}
	rep, err := buildReply(out, Reply{TraceID: m.o.TraceID, DurationMs: m.o.Now().Sub(m.o.Start).Milliseconds()})
	out = rpcResponse{} // the decoded frame is not needed either
	if err != nil {
		var pe *Error
		if errors.As(err, &pe) {
			return m.fail(pe)
		}
		return err
	}
	var v any = rep
	if m.o.WrapFinal != nil {
		v = m.o.WrapFinal(rep)
	}
	e := Event{Kind: KindFinal, Final: v}
	frame, err := marshalEvent(e)
	if err != nil {
		return m.fail(fail(502, "response_too_large", "The agent's answer is larger than the console reads.", "final too large"))
	}
	e.Encoded = frame
	return m.send(e)
}

// flushTools runs before final: a result that never found its call is announced as called and done, and a call that never got a result is
// done with the outcome unknown (as the final reply says), so a page leaves no step running.
func (m *mapper) flushTools() error {
	for _, id := range m.pendOrder {
		p, ok := m.pending[id]
		if !ok || m.tools >= MaxStreamTools {
			continue
		}
		m.tools++
		if err := m.step(Event{Kind: KindTool, N: m.tools, Name: p.name, Phase: "called"}); err != nil {
			return err
		}
		if err := m.step(Event{Kind: KindTool, N: m.tools, Name: p.name, Phase: "done", Outcome: p.outcome}); err != nil {
			return err
		}
	}
	m.pending, m.pendOrder = map[string]pendingResult{}, nil
	for _, t := range append(m.open, m.anon...) {
		if t.done {
			continue
		}
		t.done = true
		if err := m.step(Event{Kind: KindTool, N: t.n, Name: t.name, Phase: "done", Outcome: "unknown"}); err != nil {
			return err
		}
	}
	return nil
}

// parts maps the parts of one artifact update. A model call is an update that carries usage, text or a tool call; an update with only
// tool results is not one.
func (m *mapper) parts(meta map[string]any, ps []part) error {
	_, usageSeen := meta[artifactUsageKey]
	model := usageSeen
	for _, p := range ps {
		if p.Text != "" {
			model = true
		}
		if d, hasArgs, _, ok := parseCall(p); ok && hasArgs && d.Name != "" {
			model = true
		}
	}
	if model {
		m.model++
		if err := m.step(Event{Kind: KindModel, N: m.model}); err != nil {
			return err
		}
	}
	for _, p := range ps {
		if err := m.text(p.Text); err != nil {
			return err
		}
		d, hasArgs, resp, ok := parseCall(p)
		if !ok {
			continue
		}
		name := safeName(d.Name)
		if hasArgs {
			if err := m.call(d.ID, name); err != nil {
				return err
			}
		}
		if resp != nil {
			if err := m.result(d.ID, name, outcome(resp)); err != nil {
				return err
			}
		}
	}
	return nil
}

// call announces a tool call once. A result that came first is announced right after it.
func (m *mapper) call(id, name string) error {
	if id != "" && m.calls[id] != nil {
		return nil // announced already
	}
	if m.tools >= MaxStreamTools {
		return nil
	}
	m.tools++
	t := &toolState{n: m.tools, name: name}
	if id != "" {
		m.calls[id] = t
		m.open = append(m.open, t)
	} else {
		m.anon = append(m.anon, t)
	}
	if err := m.step(Event{Kind: KindTool, N: t.n, Name: name, Phase: "called"}); err != nil {
		return err
	}
	if p, ok := m.pending[id]; ok && id != "" {
		delete(m.pending, id)
		t.done = true
		return m.step(Event{Kind: KindTool, N: t.n, Name: name, Phase: "done", Outcome: p.outcome})
	}
	return nil
}

// result announces the end of a tool call, once for each call. A result for an id not seen yet is kept (at most MaxStreamTools of them).
func (m *mapper) result(id, name, outcome string) error {
	if id == "" {
		return nil // nothing to match it with
	}
	if t := m.calls[id]; t != nil {
		if t.done {
			return nil
		}
		t.done = true
		return m.step(Event{Kind: KindTool, N: t.n, Name: t.name, Phase: "done", Outcome: outcome})
	}
	if _, dup := m.pending[id]; dup || len(m.pending) >= MaxStreamTools {
		return nil
	}
	m.pending[id] = pendingResult{name: name, outcome: outcome}
	m.pendOrder = append(m.pendOrder, id)
	return nil
}

func (m *mapper) text(s string) error {
	for s != "" && m.textBytes < MaxStreamText {
		n := min(len(s), textChunk, MaxStreamText-m.textBytes)
		for n < len(s) && n > 0 && !utf8.RuneStart(s[n]) {
			n--
		}
		if n == 0 {
			return nil
		}
		m.textBytes += n
		if err := m.step(Event{Kind: KindText, Delta: s[:n]}); err != nil {
			return err
		}
		s = s[n:]
	}
	return nil
}

// artifactUsageKey marks the update of a model call in the artifact metadata.
const artifactUsageKey = "kagent.dev/a2a/usage"

// parseCall reads a data part of a tool call (arguments) or a tool result (response), by its fields as toolCalls does. The arguments and the
// response are never copied: only whether they are there, and the response for the outcome.
func parseCall(p part) (d callData, hasArgs bool, resp json.RawMessage, ok bool) {
	if len(p.Data) == 0 {
		return d, false, nil, false
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(p.Data, &raw) != nil || json.Unmarshal(p.Data, &d) != nil || d.Name == "" {
		return d, false, nil, false
	}
	_, hasArgs = raw["args"]
	resp, hasResp := raw["response"]
	if !hasArgs && !hasResp {
		return d, false, nil, false
	}
	if !hasResp {
		resp = nil
	}
	return d, hasArgs, resp, true
}

// frameReader reads server-sent-event frames with bounded memory: a frame over MaxFrameBytes is an error, and the stream is never held whole.
// The data of a frame is read straight into one buffer that is reused for the next frame.
type frameReader struct {
	br   *bufio.Reader
	data []byte
}

// next returns the data of the next frame that has data, the data lines joined with newlines as the SSE rule says. The slice is valid until
// the next call. A frame cut by the end of the stream is dropped. Comment lines, other fields (event, id, retry) and frames without data are
// skipped; the runtime's own kind of event is read from the JSON.
func (f *frameReader) next() ([]byte, error) {
	f.data = f.data[:0]
	have := false
	for {
		isData, empty, err := f.readLine(have)
		if err != nil {
			return nil, err
		}
		if isData {
			have = true
			continue
		}
		if empty && have {
			return f.data, nil
		}
	}
}

// readLine reads one line. A data line is appended to f.data (after a newline when it is not the first); every other line is dropped without
// being held. It reports whether the line was a data line, or an empty line. A line that ends with the stream is incomplete: io.EOF.
func (f *frameReader) readLine(have bool) (isData, empty bool, err error) {
	start := len(f.data)
	first, blank := true, false
	lineLen := 0
	skip := 0
	for {
		chunk, err := f.br.ReadSlice('\n')
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return false, false, err // io.EOF here: the line is incomplete
		}
		if first {
			first = false
			chunk = bytes.TrimPrefix(chunk, []byte("\xef\xbb\xbf"))
			blank = bytes.Equal(chunk, []byte("\n")) || bytes.Equal(chunk, []byte("\r\n"))
			switch {
			case len(chunk) > 0 && chunk[0] == ':':
				// a comment
			case bytes.HasPrefix(chunk, []byte("data:")):
				isData = true
				skip = len("data:")
				if len(chunk) > skip && chunk[skip] == ' ' {
					skip++
				}
				if have {
					f.data = append(f.data, '\n')
					start++
				}
			}
		}
		lineLen += len(chunk)
		if lineLen > MaxFrameBytes+16 || len(f.data)+len(chunk) > MaxFrameBytes+16 {
			return false, false, errFrameTooLarge
		}
		if isData {
			if len(chunk) >= bigChunk && cap(f.data)-len(f.data) < len(chunk) && cap(f.data) < MaxFrameBytes+16 {
				// a long line: take the room for a whole frame once, instead of doubling many times and leaving the old buffers behind
				f.data = append(make([]byte, 0, MaxFrameBytes+16), f.data...)
			}
			f.data = append(f.data, chunk[skip:]...)
			skip = 0
		}
		if err == nil {
			break
		}
	}
	if isData {
		f.data = bytes.TrimSuffix(f.data, []byte{'\n'})
		if len(f.data) > start {
			f.data = bytes.TrimSuffix(f.data, []byte{'\r'})
		}
		if len(f.data) > MaxFrameBytes {
			return false, false, errFrameTooLarge
		}
		return true, false, nil
	}
	return false, blank, nil // a line that is not data is not held
}

// limitedReader stops a stream after MaxStreamBytes and counts what was read.
type limitedReader struct {
	r    io.Reader
	left int64
	read int64
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if l.left <= 0 {
		return 0, errStreamTooLarge
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	l.read += int64(n)
	return n, err
}

// bigChunk is the size of a read chunk that tells a long line from a short one.
const bigChunk = 32 << 10
