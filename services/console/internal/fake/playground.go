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
