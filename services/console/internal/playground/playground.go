// Package playground sends one message to an agent through the A2A gate, as the console's own caller (ADR 0007, "Playground").
//
// The console holds no key for the gate. It reads its own projected ServiceAccount token (short lived, audience of the gate)
// from a file on every call and sends it as the bearer token. The user id is set by the console (console:<session>); the gate's
// caller rule for "console" decides which agents are reachable and refuses any other user id.
//
// Nothing here logs or keeps the message, the answer, the tool arguments or the tool results. A tool call is reported by name and
// outcome only.
package playground

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"
)

// Limits.
const (
	// MaxMessageBytes is the longest message the console sends to an agent.
	MaxMessageBytes = 16 << 10
	// DefaultMaxResponse is the largest gate response the console reads.
	DefaultMaxResponse = 1 << 20
	maxTools           = 50
	maxErrorText       = 300
)

// Request is one turn.
type Request struct {
	Namespace string
	Agent     string
	UserID    string // console:<session>
	Text      string
	ContextID string // empty on the first turn: the agent's answer carries the id to continue with
}

// ToolCall is a tool the agent used. Outcome is ok, error or unknown (a call whose result the response does not carry).
// Arguments and results are never copied.
type ToolCall struct {
	Name    string `json:"name"`
	Outcome string `json:"outcome"`
}

// Tokens are the token counts the runtime reports for a turn.
type Tokens struct {
	Input       int64 `json:"input"`
	Output      int64 `json:"output"`
	CachedInput int64 `json:"cachedInput"`
	Reasoning   int64 `json:"reasoning"`
	Total       int64 `json:"total"`
}

// Reply is what the browser gets back for one turn.
type Reply struct {
	// State is the task state without its prefix: completed, failed, rejected, canceled, input_required, auth_required.
	State     string     `json:"state"`
	Answer    string     `json:"answer"`
	Error     string     `json:"error,omitempty"` // for a task that did not complete: the agent's own short reason
	ContextID string     `json:"contextId,omitempty"`
	TraceID   string     `json:"traceId,omitempty"`
	Tools     []ToolCall `json:"tools"`
	// Tokens is what the agent runtime reports for the turn (usage in the task metadata). Nil when it reports none. There is no cost: the
	// console has no price for a model.
	Tokens *Tokens `json:"tokens,omitempty"`
	// DurationMs is measured by the console around the call to the gate.
	DurationMs int64 `json:"durationMs"`
}

// Error carries the HTTP status and code the API answers with, and one plain sentence for the person.
type Error struct {
	Status  int
	Code    string
	Message string
	// Detail is for the log only: a status code, never text from the gate or the agent.
	Detail string
}

func (e *Error) Error() string { return e.Message }

func fail(status int, code, msg, detail string) *Error {
	return &Error{Status: status, Code: code, Message: msg, Detail: detail}
}

// Sender is what the HTTP layer needs. Gate is the real one; the demo mode has a fake.
type Sender interface {
	Send(ctx context.Context, r Request) (Reply, error)
}

// Gate calls the A2A gate over HTTP.
type Gate struct {
	URL         string        // http://a2a-gate.<namespace>.svc.cluster.local:8080
	TokenFile   string        // the projected ServiceAccount token, read on every call
	Timeout     time.Duration // the whole call
	MaxResponse int64         // 0: DefaultMaxResponse
	HTTP        *http.Client  // optional; a redirect is never followed
	Log         *slog.Logger
}

type part struct {
	Text     string          `json:"text"`
	Data     json.RawMessage `json:"data"`
	Metadata map[string]any  `json:"metadata"`
}

type msg struct {
	Parts []part `json:"parts"`
}

type rpcResponse struct {
	Error  json.RawMessage `json:"error"`
	Result rpcResult       `json:"result"`
}

// rpcResult is the result of one JSON-RPC answer, or of one frame of a stream. A non-streamed answer has a message or a task; a stream's
// frames may also hold a status or an artifact update. One decode reads all of them.
type rpcResult struct {
	Message *msg `json:"message"`
	Task    *struct {
		ID        string `json:"id"`
		ContextID string `json:"contextId"`
		Status    struct {
			State   string `json:"state"`
			Message *msg   `json:"message"`
		} `json:"status"`
		Artifacts []struct {
			Parts []part `json:"parts"`
		} `json:"artifacts"`
		// History is read for tool calls only (data parts): its text is not decoded, so a long history is not held twice.
		History []struct {
			Parts []struct {
				Data json.RawMessage `json:"data"`
			} `json:"parts"`
		} `json:"history"`
		Metadata map[string]any `json:"metadata"`
	} `json:"task"`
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
}

// Send sends one message and returns the answer. An *Error is returned for everything that stops the turn before there is a task.
func (g *Gate) Send(ctx context.Context, r Request) (Reply, error) {
	var rep Reply
	ctx, cancel := context.WithTimeout(ctx, g.Timeout)
	defer cancel()
	hreq, hc, traceID, err := g.newCall(ctx, r, "SendMessage")
	rep.TraceID = traceID
	if err != nil {
		return rep, err
	}
	start := time.Now()
	resp, err := hc.Do(hreq)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return rep, timeoutErr()
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return rep, fail(499, "canceled", "The request was canceled.", "")
		}
		return rep, fail(http.StatusBadGateway, "gate_unreachable",
			"The console cannot reach the A2A gate. Check that the gate is running and that the console's network policy allows it (console.playground in chart values).", "connect")
	}
	defer resp.Body.Close()
	if e := statusErr(resp.StatusCode, resp.Header); e != nil {
		return rep, e
	}
	limit := g.MaxResponse
	if limit <= 0 {
		limit = DefaultMaxResponse
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return rep, timeoutErr()
		}
		return rep, fail(http.StatusBadGateway, "gate_unreachable", "The connection to the A2A gate broke while the answer was coming.", "read")
	}
	rep.DurationMs = time.Since(start).Milliseconds()
	if int64(len(raw)) > limit {
		return rep, fail(http.StatusBadGateway, "response_too_large", "The agent's answer is larger than the console reads.", "too large")
	}
	var out rpcResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return rep, fail(http.StatusBadGateway, "agent_error", "The agent's answer was not in the expected form.", "malformed")
	}
	return buildReply(out, rep)
}

// newCall builds the request to the gate for one method of one turn (SendMessage, or SendStreamingMessage) and the client to send it with. The
// header set is the same for both, so a streamed turn and a plain one reach the gate as the same caller. The trace id is returned even on an error.
func (g *Gate) newCall(ctx context.Context, r Request, method string) (*http.Request, http.Client, string, error) {
	var hc http.Client
	token, err := g.token()
	if err != nil {
		return nil, hc, "", err
	}
	m := map[string]any{"messageId": newID(), "role": "ROLE_USER", "parts": []map[string]string{{"text": r.Text}}}
	if r.ContextID != "" {
		m["contextId"] = r.ContextID
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "method": method, "params": map[string]any{"message": m}})
	if err != nil {
		return nil, hc, "", fail(http.StatusInternalServerError, "internal", "The console could not build the message.", err.Error())
	}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(g.URL, "/")+"/agents/"+r.Namespace+"/"+r.Agent, bytes.NewReader(body))
	if err != nil {
		return nil, hc, "", fail(http.StatusInternalServerError, "internal", "The console could not build the request to the gate.", "bad url")
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("A2A-Version", "1.0")
	hreq.Header.Set("X-User-Id", r.UserID)
	hreq.Header.Set("Authorization", "Bearer "+token)
	tp, traceID := newTraceparent()
	hreq.Header.Set("traceparent", tp) // traceparent only: no baggage, so no id rides on to a model provider
	if g.HTTP != nil {
		hc = *g.HTTP
	}
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return hreq, hc, traceID, nil
}

// buildReply turns one decoded JSON-RPC answer (the answer of SendMessage, or the final task of a stream) into the Reply. The streamed path
// uses it too, so a streamed final event and a non-streamed answer cannot drift. rep carries what the caller measured (trace id, duration).
func buildReply(out rpcResponse, rep Reply) (Reply, error) {
	if len(out.Error) > 0 && string(out.Error) != "null" {
		return rep, fail(http.StatusBadGateway, "agent_error", "The agent returned an error and no answer.", "rpc error")
	}
	if out.Result.Message != nil && out.Result.Task == nil {
		rep.State, rep.Answer, rep.Tools = "completed", texts(out.Result.Message.Parts), []ToolCall{}
		return rep, nil
	}
	t := out.Result.Task
	if t == nil {
		return rep, fail(http.StatusBadGateway, "agent_error", "The agent's answer has no task and no message.", "no task")
	}
	rep.ContextID = safeContextID(t.ContextID)
	rep.State = strings.ToLower(strings.TrimPrefix(t.Status.State, "TASK_STATE_"))
	var calls []part
	for _, h := range t.History {
		for _, p := range h.Parts {
			calls = append(calls, part{Data: p.Data})
		}
	}
	var statusText string
	if t.Status.Message != nil {
		calls = append(calls, t.Status.Message.Parts...)
		statusText = texts(t.Status.Message.Parts)
	}
	var artText []string
	for _, a := range t.Artifacts {
		calls = append(calls, a.Parts...)
		if s := texts(a.Parts); s != "" {
			artText = append(artText, s)
		}
	}
	rep.Tools = toolCalls(calls)
	rep.Tokens = usage(t.Metadata)
	switch rep.State {
	case "completed":
		rep.Answer = strings.Join(artText, "\n")
		if rep.Answer == "" {
			rep.Answer = statusText
		}
	case "input_required", "auth_required":
		rep.Answer = statusText
	default:
		rep.Error = clip(statusText)
		if l := strings.ToLower(rep.Error); strings.Contains(l, "429") || strings.Contains(l, "budget") || strings.Contains(l, "rate limit") {
			rep.Error = "The model gateway refused the call: the agent is over its budget or its rate limit. " + rep.Error
		}
		if rep.Error == "" {
			rep.Error = "The agent ended the task without a reason."
		}
	}
	return rep, nil
}

// token reads the projected token. A missing or empty file stops the call: it is never sent without the token.
func (g *Gate) token() (string, error) {
	b, err := os.ReadFile(g.TokenFile)
	t := strings.TrimSpace(string(b))
	if err != nil || t == "" {
		return "", fail(http.StatusServiceUnavailable, "token_unavailable",
			"The console has no token for the A2A gate. Check that console.playground.enabled is true in chart values and that the console pod has the projected token volume.", "token file")
	}
	return t, nil
}

func timeoutErr() *Error {
	return fail(http.StatusGatewayTimeout, "timeout", "The agent did not answer in time. Try again, or ask for something smaller.", "deadline")
}

// gateReasonHeader is set by the A2A gate on a 403 that refuses the conversation id. ConversationEnded is the error code the page reads.
const (
	gateReasonHeader  = "X-A2A-Gate-Reason"
	ConversationEnded = "conversation_ended"
)

// statusErr maps the gate's HTTP status to a sentence. nil for a 2xx. The gate's body is never read for this: it can echo input.
func statusErr(code int, h http.Header) *Error {
	d := fmt.Sprintf("gate status %d", code)
	switch {
	case code >= 200 && code < 300:
		return nil
	case code == http.StatusUnauthorized:
		return fail(http.StatusBadGateway, "gate_rejected_token", "The A2A gate did not accept the console's token. Check that the gate's audience matches the projected token (governance.a2a.audience).", d)
	case code == http.StatusForbidden && h.Get(gateReasonHeader) == "context":
		// the gate refused the conversation id: it was not made for this sender (a restart without the key, a key change, an old id).
		// Nothing reached the agent. The page forgets the id and gives the text back.
		return fail(http.StatusConflict, ConversationEnded, "This conversation can no longer be continued. A new one was started; send the message again.", d)
	case code == http.StatusForbidden:
		return fail(http.StatusForbidden, "gate_forbidden", "The gate has no rule that lets the console call this agent. An operator adds the agent to console.playground.agents in chart values.", d)
	case code == http.StatusNotFound:
		return fail(http.StatusNotFound, "agent_not_found", "The gate says this agent was not found. It may have been deleted.", d)
	case code == http.StatusTooManyRequests:
		return fail(http.StatusTooManyRequests, "budget_or_rate_limit", "The agent is over its budget or its rate limit. Wait a while, or ask an operator to raise the budget.", d)
	case code == http.StatusServiceUnavailable:
		return fail(http.StatusServiceUnavailable, "gate_busy", "The A2A gate is busy or the agent is starting. Try again in a moment.", d)
	case code == http.StatusRequestEntityTooLarge:
		return fail(http.StatusRequestEntityTooLarge, "too_large", "The gate refused the message as too large.", d)
	}
	return fail(http.StatusBadGateway, "agent_error", "The agent or the gate failed to answer.", d)
}

func texts(ps []part) string {
	var s []string
	for _, p := range ps {
		if p.Text != "" {
			s = append(s, p.Text)
		}
	}
	return strings.Join(s, "\n")
}

type callData struct {
	Name     string          `json:"name"`
	ID       string          `json:"id"`
	Response json.RawMessage `json:"response"`
}

// toolCalls lists the tools the agent used, in order, with the outcome of each. The kagent runtime puts a tool call in an artifact as a data
// part with the tool's name, an id and its arguments, and the result as a data part with the same id and a response (or both in one part).
// The parts are told apart by their fields, not by a type word. A call without a result is "unknown". Arguments and results are not copied.
func toolCalls(ps []part) []ToolCall {
	out := []ToolCall{}
	idx := map[string]int{}
	for _, p := range ps {
		if len(p.Data) == 0 {
			continue
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal(p.Data, &raw) != nil {
			continue
		}
		var d callData
		if json.Unmarshal(p.Data, &d) != nil || d.Name == "" {
			continue
		}
		_, hasArgs := raw["args"]
		resp, hasResp := raw["response"]
		if !hasArgs && !hasResp {
			continue
		}
		name := safeName(d.Name)
		i, seen := idx[d.ID]
		if !seen || d.ID == "" {
			if len(out) >= maxTools {
				continue
			}
			i = len(out)
			if d.ID != "" {
				idx[d.ID] = i
			}
			out = append(out, ToolCall{Name: name, Outcome: "unknown"})
		}
		if hasResp {
			out[i].Outcome = outcome(resp)
		}
	}
	return out
}

const usagePrefix = "https://kagent.dev/extensions/usage/v1."

// usageKey is the task metadata key of the token counts. The runtime writes an object under it ({"inputTokens": ...}); older text of this code
// and its tests used one flat key per count (usagePrefix + name). Both forms are read.
const usageKey = "https://kagent.dev/extensions/usage/v1"

// usage reads the token counts the runtime writes into the task metadata. nil when there are none or all are zero.
func usage(m map[string]any) *Tokens {
	// one source: the object the runtime sends, else the flat keys of older text
	nested, _ := m[usageKey].(map[string]any)
	n := func(k string) int64 {
		v := m[usagePrefix+k]
		if nested != nil {
			v = nested[k]
		}
		if f, ok := v.(float64); ok && f > 0 && f < 1e12 {
			return int64(f)
		}
		return 0
	}
	t := Tokens{Input: n("inputTokens"), Output: n("outputTokens"), CachedInput: n("cachedInputTokens"), Reasoning: n("reasoningTokens"), Total: n("totalTokens")}
	if t == (Tokens{}) {
		return nil
	}
	t.Total = max(t.Total, t.Input+t.Output)
	return &t
}

func outcome(resp json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(resp, &m) != nil {
		return "ok"
	}
	if e, has := m["error"]; has && e != nil && e != "" {
		return "error"
	}
	if b, _ := m["isError"].(bool); b {
		return "error"
	}
	if o, _ := m["output"].(map[string]any); o != nil {
		if b, _ := o["isError"].(bool); b {
			return "error"
		}
	}
	return "ok"
}

const (
	maxNameChars    = 100
	maxContextChars = 128
)

func safeChar(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_.:/-", r)
}

// safeName makes a tool name safe to show: only letters, digits and _ . : / -, every other character becomes _, at most 100 characters.
// A name with control or bidirectional characters cannot reach the page as it is.
func safeName(s string) string {
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == maxNameChars {
			break
		}
		if !safeChar(r) {
			r = '_'
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// safeContextID returns the context id when it is short and made of safe characters, else "": a turn is not failed for it, the page just has
// no id to continue with.
func safeContextID(s string) string {
	if len(s) > maxContextChars {
		return ""
	}
	for _, r := range s {
		if !safeChar(r) {
			return ""
		}
	}
	return s
}

func clip(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxErrorText {
		return s[:maxErrorText] + "..."
	}
	return s
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newTraceparent() (header, traceID string) {
	t, s := make([]byte, 16), make([]byte, 8)
	for {
		_, _ = rand.Read(t)
		_, _ = rand.Read(s)
		if !allZero(t) && !allZero(s) {
			break
		}
	}
	traceID = hex.EncodeToString(t)
	return "00-" + traceID + "-" + hex.EncodeToString(s) + "-01", traceID
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}
