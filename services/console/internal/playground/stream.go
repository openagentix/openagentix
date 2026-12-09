package playground

// Progress of a streamed turn (ADR 0007, Amendment 3, decision 2).
//
// Stream reads the runtime's A2A server-sent events and turns them into the console's own small, closed set of events: started, model,
// tool, text, final and error. This file and playground.go are the adapter side: the words of the runtime (artifact updates, function
// calls, usage metadata) stay here and never reach the browser. The encoder in event.go writes the console's own frames.
//
// What an event may carry: the number of a model call, a tool's name, phase and outcome, a part of the answer, and the final reply.
// Never a tool argument, a tool result, the status text of a working task, or any other runtime field.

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
	// ErrNoEvents means the stream ended, or failed to read, before its first event. Nothing was sent to emit. The caller can fall back to
	// the non-streamed call (decision 6).
	ErrNoEvents = errors.New("the stream ended before its first event")
	// ErrRefused means the runtime's first frame was a JSON-RPC error (for example "not supported"). Nothing was sent to emit. The caller
	// can fall back to the non-streamed call.
	ErrRefused = errors.New("the runtime refused the streamed call")
	// ErrEventTooLarge is returned by EncodeEvent for an event over its limit. Nothing is written.
	ErrEventTooLarge = errors.New("the event is larger than its limit")

	errFrameTooLarge  = errors.New("frame too large")
	errStreamTooLarge = errors.New("stream too large")
)

// Event is one event of the console's stream. Which fields are set depends on Kind; EncodeEvent writes only the fields of that kind.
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
// It returns nil after it sent final. After it sent an error event it returns the same *Error. It returns ErrNoEvents or ErrRefused, having
// sent nothing, when the stream gives the caller a reason to fall back. When the context ends it returns the context's error without
// sending an event, except for a deadline, which is sent as a timeout error. If r is an io.Closer, Stream closes it when the context ends,
// so a blocked read returns at once.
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
	m := &mapper{o: o, emit: emit, calls: map[string]int{}}
	fr := &frameReader{br: bufio.NewReaderSize(&limitedReader{r: r, left: MaxStreamBytes}, 64<<10)}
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
	}
}

type mapper struct {
	o    StreamOptions
	emit func(Event) error

	started   bool
	events    int // model, tool and text events sent
	model     int
	textBytes int
	tools     int
	calls     map[string]int // tool call id -> number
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
	return m.send(Event{Kind: KindStarted, TraceID: m.o.TraceID, ContextID: contextID})
}

// fail sends the error event and returns the error.
func (m *mapper) fail(e *Error) error {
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
	case !m.started:
		return ErrNoEvents
	}
	return m.fail(fail(502, "gate_unreachable", "The connection to the A2A gate broke while the answer was coming.", "stream ended"))
}

type updates struct {
	Result struct {
		StatusUpdate *struct {
			ContextID string `json:"contextId"`
		} `json:"statusUpdate"`
		ArtifactUpdate *struct {
			ContextID string `json:"contextId"`
			Artifact  struct {
				Metadata map[string]any `json:"metadata"`
				Parts    []part         `json:"parts"`
			} `json:"artifact"`
		} `json:"artifactUpdate"`
	} `json:"result"`
}

// finalStates are the task states after which no more events come: the task ended, or waits for the person.
var finalStates = map[string]bool{"completed": true, "failed": true, "rejected": true, "canceled": true, "input_required": true, "auth_required": true}

// frame handles one frame of the runtime's stream. It reports done after final.
func (m *mapper) frame(data []byte) (done bool, err error) {
	var out rpcResponse
	var up updates
	if json.Unmarshal(data, &out) != nil || json.Unmarshal(data, &up) != nil {
		return false, m.fail(fail(502, "agent_error", "The agent's answer was not in the expected form.", "malformed"))
	}
	if len(out.Error) > 0 && string(out.Error) != "null" {
		if !m.started {
			return false, ErrRefused
		}
		return false, m.fail(fail(502, "agent_error", "The agent returned an error and no answer.", "rpc error"))
	}
	switch {
	case out.Result.Task != nil:
		if err := m.ensureStarted(out.Result.Task.ContextID); err != nil {
			return false, err
		}
		state := strings.ToLower(strings.TrimPrefix(out.Result.Task.Status.State, "TASK_STATE_"))
		if !finalStates[state] {
			return false, nil
		}
		return true, m.final(out)
	case out.Result.Message != nil:
		if err := m.ensureStarted(""); err != nil {
			return false, err
		}
		return true, m.final(out)
	case up.Result.ArtifactUpdate != nil:
		u := up.Result.ArtifactUpdate
		if err := m.ensureStarted(u.ContextID); err != nil {
			return false, err
		}
		return false, m.parts(u.Artifact.Metadata, u.Artifact.Parts)
	case up.Result.StatusUpdate != nil:
		// the status text of a working task is never passed on
		return false, m.ensureStarted(up.Result.StatusUpdate.ContextID)
	}
	return false, nil // an event kind the console does not know
}

func (m *mapper) final(out rpcResponse) error {
	rep, err := buildReply(out, Reply{TraceID: m.o.TraceID, DurationMs: m.o.Now().Sub(m.o.Start).Milliseconds()})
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
	if _, err := marshalEvent(e); err != nil {
		return m.fail(fail(502, "response_too_large", "The agent's answer is larger than the console reads.", "final too large"))
	}
	return m.send(e)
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
		name := cutName(d.Name)
		n, seen := m.calls[d.ID]
		if hasArgs && (!seen || d.ID == "") {
			if m.tools >= MaxStreamTools {
				continue
			}
			m.tools++
			n = m.tools
			if d.ID != "" {
				m.calls[d.ID] = n
			}
			seen = true
			if err := m.step(Event{Kind: KindTool, N: n, Name: name, Phase: "called"}); err != nil {
				return err
			}
		}
		if resp != nil && seen && d.ID != "" {
			if err := m.step(Event{Kind: KindTool, N: n, Name: name, Phase: "done", Outcome: outcome(resp)}); err != nil {
				return err
			}
		}
	}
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
type frameReader struct {
	br   *bufio.Reader
	line []byte
}

// next returns the data of the next frame that has data, joined with newlines as the SSE rule says. A frame cut by the end of the stream is
// dropped. Comment lines, other fields (event, id, retry) and frames without data are skipped; the runtime's own kind of event is read from
// the JSON.
func (f *frameReader) next() ([]byte, error) {
	var data []byte
	have := false
	for {
		line, err := f.readLine()
		if err != nil {
			return nil, err
		}
		if len(line) == 0 {
			if have {
				return data, nil
			}
			continue
		}
		if line[0] == ':' {
			continue
		}
		field, value, _ := bytes.Cut(line, []byte{':'})
		if len(value) > 0 && value[0] == ' ' {
			value = value[1:]
		}
		if string(field) != "data" {
			continue
		}
		if have {
			data = append(data, '\n')
		}
		data = append(data, value...)
		have = true
		if len(data) > MaxFrameBytes {
			return nil, errFrameTooLarge
		}
	}
}

// readLine returns one line without its CRLF or LF. A line that ends with the stream is incomplete and returns io.EOF.
func (f *frameReader) readLine() ([]byte, error) {
	f.line = f.line[:0]
	for {
		chunk, err := f.br.ReadSlice('\n')
		if len(f.line)+len(chunk) > MaxFrameBytes+16 {
			return nil, errFrameTooLarge
		}
		f.line = append(f.line, chunk...)
		switch {
		case err == nil:
			l := bytes.TrimSuffix(f.line, []byte{'\n'})
			l = bytes.TrimSuffix(l, []byte{'\r'})
			return bytes.TrimPrefix(l, []byte("\xef\xbb\xbf")), nil
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return nil, io.EOF
		default:
			return nil, err
		}
	}
}

// limitedReader stops a stream after MaxStreamBytes.
type limitedReader struct {
	r    io.Reader
	left int64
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
	return n, err
}
