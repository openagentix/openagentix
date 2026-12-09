package fake

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/playground"
)

// Playground answers the demo mode's messages. It never calls anything. Every answer says it is demo data, so a screenshot of it
// cannot be mistaken for a real agent. The text "demo:budget" makes a budget refusal and "demo:failed" a failed task, so the
// error states of the page can be shown.
type Playground struct {
	// Delay is how long a turn takes. 0: 700 ms.
	Delay time.Duration
}

// Send implements playground.Sender.
func (p *Playground) Send(ctx context.Context, r playground.Request) (playground.Reply, error) {
	d := p.Delay
	if d == 0 {
		d = 700 * time.Millisecond
	}
	start := time.Now()
	select {
	case <-time.After(d):
	case <-ctx.Done():
		return playground.Reply{}, ctx.Err()
	}
	return p.reply(r, start)
}

// reply is the answer of a turn, without the wait.
func (p *Playground) reply(r playground.Request, start time.Time) (playground.Reply, error) {
	ctxID := r.ContextID
	if ctxID == "" {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		ctxID = "demo-" + hex.EncodeToString(b)
	}
	rep := playground.Reply{State: "completed", ContextID: ctxID, Tools: []playground.ToolCall{}, DurationMs: max(time.Since(start).Milliseconds(), 1)}
	switch {
	case strings.Contains(r.Text, "demo:budget"):
		return playground.Reply{}, &playground.Error{Status: http.StatusTooManyRequests, Code: "budget_or_rate_limit",
			Message: "The agent is over its budget or its rate limit. Wait a while, or ask an operator to raise the budget."}
	case strings.Contains(r.Text, "demo:failed"):
		rep.State, rep.Error = "failed", "The model gateway refused the call (demo data)."
		return rep, nil
	}
	rep.Tokens = &playground.Tokens{Input: 1840, Output: 96, CachedInput: 920, Total: 1936}
	rep.Answer = "Demo data, not a real agent. " + r.Agent + " would answer here. lodash 4.17.20 has 3 known vulnerabilities; the most severe is GHSA-35jh-r3h4-6jhm. Move to 4.17.21."
	if r.Agent == "researcher" || r.Agent == "profile-demo" {
		rep.Tools = []playground.ToolCall{{Name: "osv_query_vulnerability", Outcome: "ok"}, {Name: "knowledge_kb_search", Outcome: "ok"}}
	}
	return rep, nil
}

// SendStream implements playground.Streamer: the same turn as Send, as the events of a stream, with a pause between the steps so the page can be seen
// to progress. The steps are invented (demo data): two model calls and the tools of the agent. "demo:nostream" falls back to Send, "demo:broken" ends
// after some steps with an error and "demo:budget" with the budget refusal; "demo:failed" ends with a failed task as Send does.
func (p *Playground) SendStream(ctx context.Context, r playground.Request, h playground.StreamHooks) error {
	if strings.Contains(r.Text, "demo:nostream") {
		return playground.NewFallback("demo")
	}
	total := p.Delay
	if total == 0 {
		total = 2400 * time.Millisecond
	}
	pause := func() error {
		select {
		case <-time.After(total / 8):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	start := time.Now()
	if h.Opened != nil {
		h.Opened()
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	ctxID := r.ContextID
	if ctxID == "" {
		ctxID = "demo-" + hex.EncodeToString(b[:6])
	}
	emit := func(e playground.Event) error {
		if err := h.Emit(e); err != nil {
			return err
		}
		return pause()
	}
	tools := []string{"osv_query_vulnerability", "knowledge_kb_search"}
	if r.Agent != "researcher" && r.Agent != "profile-demo" {
		tools = nil
	}
	steps := []playground.Event{{Kind: playground.KindStarted, TraceID: hex.EncodeToString(b), ContextID: ctxID}, {Kind: playground.KindModel, N: 1}}
	for i, name := range tools {
		steps = append(steps, playground.Event{Kind: playground.KindTool, N: i + 1, Name: name, Phase: "called"})
	}
	for i, name := range tools {
		steps = append(steps, playground.Event{Kind: playground.KindTool, N: i + 1, Name: name, Phase: "done", Outcome: "ok"})
	}
	steps = append(steps, playground.Event{Kind: playground.KindModel, N: 2}, playground.Event{Kind: playground.KindText, Delta: "Demo data: putting the findings together."})
	broken := strings.Contains(r.Text, "demo:broken")
	if broken {
		steps = steps[:min(len(steps), 4)]
	}
	for _, e := range steps {
		if err := emit(e); err != nil {
			return err
		}
	}
	switch {
	case broken:
		e := &playground.Error{Status: http.StatusBadGateway, Code: "gate_unreachable", Message: "The connection to the A2A gate broke while the answer was coming."}
		if err := h.Emit(playground.Event{Kind: playground.KindError, Code: e.Code, Message: e.Message}); err != nil {
			return err
		}
		return e
	case strings.Contains(r.Text, "demo:budget"):
		e := &playground.Error{Status: http.StatusTooManyRequests, Code: "budget_or_rate_limit",
			Message: "The agent is over its budget or its rate limit. Wait a while, or ask an operator to raise the budget."}
		if err := h.Emit(playground.Event{Kind: playground.KindError, Code: e.Code, Message: e.Message}); err != nil {
			return err
		}
		return e
	}
	rep, err := p.reply(r, start)
	if err != nil {
		return err
	}
	rep.ContextID = ctxID
	var v any = rep
	if h.WrapFinal != nil {
		v = h.WrapFinal(rep)
	}
	return h.Emit(playground.Event{Kind: playground.KindFinal, Final: v})
}
