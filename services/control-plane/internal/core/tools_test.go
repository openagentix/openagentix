package core

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/plan"
)

// toolRuntime is the fake runtime that also reports on the profile's tool server (the optional interface of the core).
type toolRuntime struct {
	*fakeRuntime
	state plan.ToolState
	err   error
	calls atomic.Int32
}

func (r *toolRuntime) ToolsAvailability(context.Context, plan.Plan) (plan.ToolState, error) {
	r.calls.Add(1)
	return r.state, r.err
}

func toolEnv(t *testing.T) (*env, *toolRuntime) {
	t.Helper()
	e, _ := newEnv(t)
	tr := &toolRuntime{fakeRuntime: e.rt, state: plan.ToolState{Status: "True", Reason: "ToolsAvailable"}}
	e.c.cfg.Runtime = tr
	e.c.cfg.Runtimes = map[string]Runtime{api.RuntimeBuiltin: tr}
	return e, tr
}

func TestToolsAvailableIsTrueWhenTheRuntimeSaysSo(t *testing.T) {
	e, _ := toolEnv(t)
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "Ready", "True", "Ready")
	wantCond(t, e.status("a"), "ToolsAvailable", "True", "ToolsAvailable")
}

// Issue 307: the agent is Ready, the profile lists no tool. Ready stays as it is (ADR 0007, Amendment 4); the new condition
// says it, and it recovers on a later pass without the agent being touched.
func TestAReadyAgentWhoseProfileListsNoToolSaysSoAndRecovers(t *testing.T) {
	e, tr := toolEnv(t)
	e.seed("a", nil)
	e.pass(t)
	tr.state = plan.ToolState{Status: "False", Reason: "ToolsMissing", Message: "the runtime lists no tool for the profile's tool server"}
	e.pass(t)
	wantCond(t, e.status("a"), "Ready", "True", "Ready")
	wantCond(t, e.status("a"), "ToolsAvailable", "False", "ToolsMissing")
	if m := e.status("a").Condition("ToolsAvailable").Message; m == "" {
		t.Fatal("the message says what is missing")
	}
	n := len(e.srv.Matching("PATCH", "/agents/")) + len(e.srv.Matching("DELETE", "/"))
	tr.state = plan.ToolState{Status: "True", Reason: "ToolsAvailable"}
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "True", "ToolsAvailable")
	if got := len(e.srv.Matching("PATCH", "/agents/")) + len(e.srv.Matching("DELETE", "/")); got != n {
		t.Fatalf("the runtime objects must not be touched for this: %d then %d requests", n, got)
	}
}

func TestToolsAvailableIsReportedWhileTheAgentIsNotReady(t *testing.T) {
	e, tr := toolEnv(t)
	tr.ready = plan.Readiness{Reason: "RuntimeNotReady", Message: "waiting"}
	tr.state = plan.ToolState{Status: "False", Reason: "ToolServerNotReady", Message: "x"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "Ready", "False", "RuntimeNotReady")
	wantCond(t, e.status("a"), "ToolsAvailable", "False", "ToolServerNotReady")
}

func TestAFailedReadOfTheToolServerIsUnknownNotAGuess(t *testing.T) {
	e, tr := toolEnv(t)
	tr.err = context.DeadlineExceeded
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "Ready", "True", "Ready")
	wantCond(t, e.status("a"), "ToolsAvailable", "Unknown", "ToolsUnknown")
}

func TestAReasonOutsideTheTableBecomesUnknown(t *testing.T) {
	e, tr := toolEnv(t)
	tr.state = plan.ToolState{Status: "False", Reason: "SomethingUpstream", Message: "m"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "Unknown", "ToolsUnknown")
}

func TestNoToolsMeansNoCondition(t *testing.T) {
	e, tr := toolEnv(t)
	e.seed("a", func(s map[string]any) { delete(s, "toolProfile"); delete(s, "tools") })
	e.pass(t)
	if c := e.status("a").Condition("ToolsAvailable"); c.Type != "" {
		t.Fatalf("not applicable: no condition, got %+v", c)
	}
	if tr.calls.Load() != 0 {
		t.Fatal("the runtime is not asked about a server the agent does not use")
	}
}

func TestARuntimeWithoutAToolReportHasNoCondition(t *testing.T) {
	e, _ := newEnv(t) // the plain fake runtime does not implement the optional interface
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "Ready", "True", "Ready")
	if c := e.status("a").Condition("ToolsAvailable"); c.Type != "" {
		t.Fatalf("%+v", c)
	}
}

// M3: no early retry. At thousands of agents on one failing tool server an early retry multiplies the load of every pass; the resync
// is the cadence, and a Ready agent with ToolsAvailable=False is not a failure.
func TestAReadyAgentWithToolsMissingIsNotRetriedEarlyAndIsNotAFailure(t *testing.T) {
	e, tr := toolEnv(t)
	tr.state = plan.ToolState{Status: "False", Reason: "ToolsMissing", Message: "m"}
	e.seed("a", nil)
	e.pass(t)
	if at, ok := e.c.nextRetry(); ok {
		t.Fatalf("no retry is scheduled for a Ready agent whose tools are missing: %v", at)
	}
	if len(e.c.fails) != 0 {
		t.Fatalf("not a failure: %+v", e.c.fails)
	}
}

// L2: the status holds a fixed message for a failed read; the error text goes to the log, so a changing error text does not
// rewrite the status on every pass.
func TestAChangingReadErrorDoesNotRewriteTheStatus(t *testing.T) {
	e, tr := toolEnv(t)
	tr.err = errors.New("first error text 111")
	e.seed("a", nil)
	e.pass(t)
	c := e.status("a").Condition("ToolsAvailable")
	if c.Status != "Unknown" || strings.Contains(c.Message, "111") || c.Message == "" {
		t.Fatalf("%+v", c)
	}
	n := len(e.srv.Matching("PATCH", "/agentdefinitions/a/status"))
	tr.err = errors.New("second, different error text 222")
	e.pass(t)
	if got := len(e.srv.Matching("PATCH", "/agentdefinitions/a/status")); got != n {
		t.Fatalf("status written again: %d then %d", n, got)
	}
}

// toolsWithState is the tools adapter that also reads its own tool server object (the optional interface of the core, issue 389).
type toolsWithState struct {
	catalog.ToolResolver
	state plan.ToolState
	has   bool
	err   error
	calls atomic.Int32
}

func (t *toolsWithState) ToolServerState(context.Context, string) (plan.ToolState, bool, error) {
	t.calls.Add(1)
	return t.state, t.has, t.err
}

func stateEnv(t *testing.T) (*env, *toolRuntime, *toolsWithState) {
	t.Helper()
	e, tr := toolEnv(t)
	ts := &toolsWithState{ToolResolver: e.c.cfg.Tools, has: true, state: plan.ToolState{Status: "True", Reason: "ToolsAvailable"}}
	e.c.cfg.Tools = ts
	return e, tr, ts
}

// Issue 389: the runtime lists no discovered tools for the profile's server, so its report is Unknown. The tools adapter knows the
// profile's own tool server, and that verdict is used.
func TestTheToolsAdapterAnswersWhenTheRuntimeCannot(t *testing.T) {
	e, tr, _ := stateEnv(t)
	tr.state = plan.ToolState{Status: "Unknown", Reason: "ToolsUnknown", Message: "no list"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "True", "ToolsAvailable")
	wantCond(t, e.status("a"), "Ready", "True", "Ready")
}

func TestTheToolsAdapterFalseIsUsedAndReadyStaysAsItIs(t *testing.T) {
	e, _, ts := stateEnv(t)
	ts.state = plan.ToolState{Status: "False", Reason: "ToolsMissing", Message: "backends not ready: osv"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "False", "ToolsMissing")
	wantCond(t, e.status("a"), "Ready", "True", "Ready")
}

func TestTheToolsAdapterUnknownFallsBackToTheRuntime(t *testing.T) {
	e, tr, ts := stateEnv(t)
	ts.state = plan.ToolState{Status: "Unknown", Reason: "ToolsUnknown", Message: "x"}
	tr.state = plan.ToolState{Status: "False", Reason: "ToolsMissing", Message: "m"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "False", "ToolsMissing")
}

func TestAFailedReadByTheToolsAdapterFallsBackToTheRuntime(t *testing.T) {
	e, _, ts := stateEnv(t)
	ts.err = context.DeadlineExceeded
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "True", "ToolsAvailable") // the runtime says True
}

func TestWithNoSourceInTheToolsAdapterTheRuntimeIsAsked(t *testing.T) {
	e, tr, ts := stateEnv(t)
	ts.has = false
	tr.state = plan.ToolState{Status: "False", Reason: "ToolServerNotReady", Message: "x"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "False", "ToolServerNotReady")
}

func TestARuntimeWithoutAReportStillGetsTheToolsAdapterVerdict(t *testing.T) {
	e, _ := newEnv(t) // the plain fake runtime has no tool report
	ts := &toolsWithState{ToolResolver: e.c.cfg.Tools, has: true, state: plan.ToolState{Status: "True", Reason: "ToolsAvailable"}}
	e.c.cfg.Tools = ts
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "True", "ToolsAvailable")
}

func TestTheToolsAdapterReasonOutsideTheTableBecomesUnknown(t *testing.T) {
	e, _, ts := stateEnv(t)
	ts.state = plan.ToolState{Status: "False", Reason: "Upstream", Message: "m"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "Unknown", "ToolsUnknown")
}

func TestNoToolsAskNobody(t *testing.T) {
	e, tr, ts := stateEnv(t)
	e.seed("a", func(s map[string]any) { delete(s, "toolProfile"); delete(s, "tools") })
	e.pass(t)
	if ts.calls.Load() != 0 || tr.calls.Load() != 0 {
		t.Fatal("neither is asked about a server the agent does not use")
	}
}

// When both sources are Unknown, the tools adapter's reason is the more specific one (a status that is not current), so it is the one shown.
func TestBothUnknownShowsTheToolsAdapterReason(t *testing.T) {
	e, tr, ts := stateEnv(t)
	ts.state = plan.ToolState{Status: "Unknown", Reason: "ToolServerStatusStale", Message: "stale"}
	tr.state = plan.ToolState{Status: "Unknown", Reason: "ToolsUnknown", Message: "no list"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "Unknown", "ToolServerStatusStale")
}

func TestARuntimeVerdictStillBeatsAnAdapterUnknown(t *testing.T) {
	e, tr, ts := stateEnv(t)
	ts.state = plan.ToolState{Status: "Unknown", Reason: "ToolServerStatusStale", Message: "stale"}
	tr.state = plan.ToolState{Status: "False", Reason: "ToolsMissing", Message: "m"}
	e.seed("a", nil)
	e.pass(t)
	wantCond(t, e.status("a"), "ToolsAvailable", "False", "ToolsMissing")
}
