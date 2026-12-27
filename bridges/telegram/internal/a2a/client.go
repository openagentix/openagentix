// Package a2a is a minimal A2A 1.0 JSON-RPC client.
package a2a

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/openagentix/openagentix/bridges/telegram/internal/httpx"
	"github.com/openagentix/openagentix/bridges/telegram/internal/identity"
)

type userIDKey struct{}

// WithUserID returns a context whose user id Send passes on: in X-User-Id to the gate, in an identity token to the runtime's
// controller when the gate is off (ADR 0006 Amendment 6). The runtime scopes sessions and long-term memory by that id;
// without it every caller shares one default user.
func WithUserID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, userIDKey{}, id)
}

// UserIDFromContext returns the id set by WithUserID, or "".
func UserIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(userIDKey{}).(string)
	return id
}

type Client struct {
	url       string
	token     string
	tokenFile string
	http      *http.Client
}

// WithTokenFile makes the client send the bearer token found in a file, read again on every request: a projected
// ServiceAccount token is rotated by the kubelet. It wins over a fixed token. A missing or empty file fails the
// request, it is never sent without its token.
func (c *Client) WithTokenFile(path string) *Client {
	c.tokenFile = path
	return c
}

func (c *Client) bearer() (string, error) {
	if c.tokenFile == "" {
		return c.token, nil
	}
	b, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return "", fmt.Errorf("a2a: cannot read the token file named by A2A_TOKEN_FILE: %w", errors.Unwrap(err))
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", errors.New("a2a: the token file named by A2A_TOKEN_FILE is empty")
	}
	return t, nil
}

func NewClient(url, token string, hc *http.Client) *Client {
	return &Client{url: url, token: token, http: hc}
}

type part struct {
	Text string `json:"text,omitempty"`
}

type message struct {
	MessageID string `json:"messageId"`
	ContextID string `json:"contextId,omitempty"`
	Role      string `json:"role"`
	Parts     []part `json:"parts"`
}

func (c *Client) Send(ctx context.Context, contextID, text string) (string, string, error) {
	body, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": "1", "method": "SendMessage",
		"params": map[string]any{"message": message{
			MessageID: newID(), ContextID: contextID, Role: "ROLE_USER", Parts: []part{{Text: text}},
		}},
	})
	token, err := c.bearer()
	if err != nil {
		return "", "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", "1.0")
	id := UserIDFromContext(ctx)
	if token != "" && id != "" {
		req.Header.Set("X-User-Id", id) // a call to the gate: the gate takes the user from this header and the caller from the token
	}
	// W3C trace propagation (traceparent only; baggage is never sent). The caller's trace wins, else this call starts one.
	tc, ok := TraceFromContext(ctx)
	if !ok {
		tc = NewTrace()
	}
	req.Header.Set("traceparent", tc.Traceparent())
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	} else {
		// a call to the runtime's controller (gate off): it reads the user from one identity token and ignores X-User-Id (ADR 0006 Amendment 6)
		if id == "" {
			id = identity.Default
		}
		req.Header.Set("Authorization", "Bearer "+identity.Token(id))
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", "", &HTTPError{Status: resp.StatusCode}
	}
	var out rpcResponse
	raw, err := httpx.ReadBody(resp.Body)
	if err != nil {
		return "", "", fmt.Errorf("a2a: %w", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return "", "", err
	}
	if out.Error != nil {
		return "", "", &RPCError{Code: out.Error.Code, Message: out.Error.Message}
	}
	var texts []string
	var ctxID string
	switch {
	case out.Result.Message != nil:
		m := out.Result.Message
		ctxID = m.ContextID
		texts = partTexts(texts, m.Parts)
	case out.Result.Task != nil:
		t := out.Result.Task
		ctxID = t.ContextID
		switch t.Status.State {
		case "TASK_STATE_COMPLETED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_AUTH_REQUIRED":
			// COMPLETED carries the answer; the other two carry the agent's question.
		default:
			// FAILED, CANCELED, REJECTED and every non-terminal or unknown state
			// (SUBMITTED, WORKING, UNSPECIFIED, ...) is an error. Never relay
			// status text: it is provider/internal detail or a half-done answer.
			// The error holds the state only, never the agent's words: the caller
			// logs it and shows the user a generic reply.
			return "", ctxID, fmt.Errorf("a2a: task ended in %q", t.Status.State)
		}
		for _, a := range t.Artifacts {
			texts = partTexts(texts, a.Parts)
		}
		if t.Status.Message != nil {
			texts = partTexts(texts, t.Status.Message.Parts)
		}
	}
	if len(texts) == 0 {
		return "", ctxID, errors.New("a2a: agent reply contained no text")
	}
	return strings.Join(texts, "\n"), ctxID, nil
}

// HTTPError is a non-2xx answer of the agent (the A2A gate answers 403 for a conversation id it cannot use).
type HTTPError struct{ Status int }

func (e *HTTPError) Error() string { return fmt.Sprintf("a2a: agent returned HTTP %d", e.Status) }

// CodeInputNotAccepted is the A2A error "input was not accepted; retry after the session becomes available". The
// runtime answers it while a session is not ready (for example a sandbox restore after a cold start). The message was
// not accepted, so sending it again cannot duplicate it.
const CodeInputNotAccepted = -32004

// RPCError is a JSON-RPC error answered by the agent.
type RPCError struct {
	Code    int
	Message string
}

// Error holds the code only. Message is the agent's own text and may echo what the user wrote, so it stays out of
// anything that is logged; it is kept in the struct for the callers that read it.
func (e *RPCError) Error() string { return fmt.Sprintf("a2a: agent error %d", e.Code) }

// IsWaking reports whether err is the agent's "input not accepted, retry later" answer (-32004), and nothing else.
func IsWaking(err error) bool {
	var re *RPCError
	return errors.As(err, &re) && re.Code == CodeInputNotAccepted
}

type rpcResponse struct {
	Error *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Result struct {
		Message *message `json:"message"`
		Task    *task    `json:"task"`
	} `json:"result"`
}

type task struct {
	ContextID string `json:"contextId"`
	Status    struct {
		State   string   `json:"state"`
		Message *message `json:"message"`
	} `json:"status"`
	Artifacts []struct {
		Parts []part `json:"parts"`
	} `json:"artifacts"`
}

func partTexts(dst []string, parts []part) []string {
	for _, p := range parts {
		if p.Text != "" {
			dst = append(dst, p.Text)
		}
	}
	return dst
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
