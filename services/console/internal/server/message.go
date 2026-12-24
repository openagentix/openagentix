package server

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/openagentix/openagentix/services/console/internal/model"
	"github.com/openagentix/openagentix/services/console/internal/playground"
)

// The Playground (ADR 0007, UI-SPEC 6.4): one message to one agent through the A2A gate, as the console's own caller.
// The console never logs or keeps the message or the answer. The audit line names who, which agent and the outcome.
const (
	// PlaygroundCaller is the gate caller the console acts as (rule "console" in the gate's rules).
	PlaygroundCaller = "console"
	userIDPrefix     = "console:"
	maxTurns         = 4
	// maxMessageBody is the largest request body: the message at its limit, JSON escaping and a context id.
	maxMessageBody = playground.MaxMessageBytes*2 + 1<<10
)

var contextIDRE = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

func isMessage(r *http.Request) bool {
	return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/agents/") && strings.HasSuffix(r.URL.Path, "/messages")
}

type playgroundInfo struct {
	Enabled bool   `json:"enabled"`
	Caller  string `json:"caller,omitempty"`
	UserID  string `json:"userId,omitempty"`
	// Agents are the agents (namespace/name) the gate lets the console call. Absent: not known.
	Agents []string `json:"agents,omitempty"`
	// Stream is true only when the console answers a message request with Accept: text/event-stream as a stream (ADR 0007 Amendment 3).
	Stream bool `json:"stream,omitempty"`
}

// userSuffix is the <session> of the user id console:<session>. It is an HMAC-SHA-256 of the trimmed console token, cut to 8 bytes. The key is derived from the
// console token file (Options.SessionKey, ADR 0024), so every replica that mounts the same token gives it the same id, an id survives a restart, and a rotated token
// gives a new id; without a token file (the demo mode) it is 32 random bytes made when the server starts. The key is never logged or sent. Spaces around the token in
// the header make no difference. The id does not show the token. One console token is one user id: everyone who signs in with it is the same user to the agent.
func (s *Server) userSuffix(r *http.Request, c *call) string {
	key := "subject:" + c.ID.Subject
	if h := r.Header.Get("Authorization"); len(h) > len("Bearer ") && strings.EqualFold(h[:len("Bearer ")], "Bearer ") {
		key = "token:" + strings.TrimSpace(h[len("Bearer "):])
	}
	k := s.sidKey
	if s.o.SessionKey != nil {
		if d := s.o.SessionKey(); len(d) > 0 {
			k = d
		}
	}
	m := hmac.New(sha256.New, k)
	m.Write([]byte(key))
	return hex.EncodeToString(m.Sum(nil)[:8])
}

// streams reports whether the streamed turn is available: the feature is on and the sender can stream.
func (s *Server) streams() bool {
	_, ok := s.o.Playground.(playground.Streamer)
	return s.o.PlaygroundStream && ok
}

func (s *Server) playgroundInfo(r *http.Request, c *call, allowed bool) playgroundInfo {
	if s.o.Playground == nil || !allowed {
		return playgroundInfo{}
	}
	return playgroundInfo{Enabled: true, Caller: PlaygroundCaller, UserID: userIDPrefix + s.userSuffix(r, c), Agents: s.playgroundAgents(r), Stream: s.streams()}
}

// playgroundAgents is the chart's list plus what AgentAccess resources grant the console's caller. nil stays nil (not known: the page offers every
// Ready agent and the gate decides), so a grant never turns "unknown" into a short list.
func (s *Server) playgroundAgents(r *http.Request) []string {
	if s.o.PlaygroundAgents == nil || s.o.PlaygroundGrants == nil {
		return s.o.PlaygroundAgents
	}
	out := slices.Clone(s.o.PlaygroundAgents)
	for _, a := range s.o.PlaygroundGrants(r.Context()) {
		if !slices.Contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

type messageIn struct {
	Message   string `json:"message"`
	ContextID string `json:"contextId"`
}

type messageOut struct {
	playground.Reply
	Agent  string `json:"agent"`
	Caller string `json:"caller"`
	UserID string `json:"userId"`
	Demo   bool   `json:"demo,omitempty"`
}

// message is POST /api/v1/agents/{name}/messages.
func (s *Server) message(w http.ResponseWriter, r *http.Request, c *call) {
	if s.o.Playground == nil {
		writeErr(w, http.StatusServiceUnavailable, "playground_unavailable",
			"The playground is off. Turn on console.playground.enabled in chart values (it needs governance.a2a.enabled).")
		return
	}
	name := r.PathValue("name")
	if !model.NameRE.MatchString(name) || len(name) > model.MaxName {
		writeErr(w, http.StatusBadRequest, "invalid", "That is not an agent name.")
		return
	}
	var in messageIn
	if !decodeMax(w, r, &in, maxMessageBody) {
		return
	}
	switch {
	case strings.TrimSpace(in.Message) == "":
		writeErr(w, http.StatusBadRequest, "invalid", "Write a message first.")
		return
	case !utf8.ValidString(in.Message) || strings.ContainsRune(in.Message, utf8.RuneError) || strings.ContainsRune(in.Message, 0):
		writeErr(w, http.StatusBadRequest, "invalid", "The message is not valid text.")
		return
	case len(in.Message) > playground.MaxMessageBytes:
		writeErr(w, http.StatusRequestEntityTooLarge, "too_large", "The message is longer than 16 KiB. Send a shorter one.")
		return
	case in.ContextID != "" && !contextIDRE.MatchString(in.ContextID):
		writeErr(w, http.StatusBadRequest, "invalid", "The conversation id is not valid. Start a new conversation.")
		return
	}
	if !s.preWrite(w, r, c) {
		return
	}
	d, err := s.o.Backend.Get(r.Context(), name)
	if err != nil {
		s.backendErr(w, r, err)
		return
	}
	if d.State != model.StateReady {
		why := d.StateReason
		if why == "" {
			why = string(d.State)
		}
		writeErr(w, http.StatusConflict, "not_ready", name+" is not Ready ("+why+"). Messages are sent once it is.")
		return
	}
	if s.draining() {
		shuttingDown(w)
		return
	}
	select {
	case s.turns <- struct{}{}:
		defer func() { <-s.turns }()
	default:
		tooMany(w, "busy", "Several messages are waiting for agents. Wait for one to finish.", 5*time.Second)
		return
	}
	user := userIDPrefix + s.userSuffix(r, c)
	if st, ok := s.o.Playground.(playground.Streamer); ok && s.o.PlaygroundStream && wantsStream(r) {
		s.streamTurn(w, r, c, st, playground.Request{Namespace: s.o.Namespace, Agent: name, UserID: user, Text: in.Message, ContextID: in.ContextID}, name, user)
		return
	}
	// a plain turn that was sent ends with 503 server_shutdown when CutStreams is called (the end of the drain)
	ctx, cancel := context.WithCancelCause(r.Context())
	defer cancel(nil)
	go func() {
		select {
		case <-s.cut:
			cancel(errDraining)
		case <-ctx.Done():
		}
	}()
	rep, err := s.o.Playground.Send(ctx, playground.Request{Namespace: s.o.Namespace, Agent: name, UserID: user, Text: in.Message, ContextID: in.ContextID})
	if err != nil {
		if context.Cause(ctx) == errDraining {
			// the turn was sent: the agent may have acted, so this is not the answer for a turn that was never sent (shutting_down)
			c.outcome = outcomeShutdown
			writeErr(w, http.StatusServiceUnavailable, "server_shutdown", shutdownMessage)
			return
		}
		s.playgroundErr(w, r, c, err)
		return
	}
	if rep.Tools == nil {
		rep.Tools = []playground.ToolCall{}
	}
	writeJSON(w, http.StatusOK, messageOut{Reply: rep, Agent: name, Caller: PlaygroundCaller, UserID: user, Demo: s.o.Demo})
}

// playgroundErr answers with the sentence of the error. What is logged is the request id and a status code, never text of the
// message, the answer or the gate.
func (s *Server) playgroundErr(w http.ResponseWriter, r *http.Request, c *call, err error) {
	var pe *playground.Error
	switch {
	case errors.As(err, &pe):
		if pe.Detail != "" {
			s.o.Log.Warn("playground", "request_id", c.RID, "code", pe.Code, "detail", pe.Detail)
		}
		writeErr(w, pe.Status, pe.Code, pe.Message)
	case errors.Is(err, context.DeadlineExceeded):
		writeErr(w, http.StatusGatewayTimeout, "timeout", "The agent did not answer in time. Try again, or ask for something smaller.")
	case errors.Is(err, context.Canceled):
		writeErr(w, 499, "canceled", "The request was canceled.")
	default:
		s.o.Log.Error("playground", "request_id", c.RID)
		writeErr(w, http.StatusInternalServerError, "internal", "The console failed to send the message. Check the console log for the request id "+c.RID+".")
	}
}
