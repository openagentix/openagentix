package access

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
)

const (
	gateNS = "openagentix-governance"
	cmName = "a2a-gate-access"
)

type env struct {
	t   *testing.T
	srv *kubetest.Server
	c   *Controller
}

func newEnv(t *testing.T) *env {
	t.Helper()
	s := kubetest.New()
	t.Cleanup(s.Close)
	s.Seed("configmaps", kubetest.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": kubetest.Object{"name": cmName, "namespace": gateNS}})
	cl := kube.New(s.URL, s.Client(), func() (string, error) { return "tok", nil })
	c := New(Config{Kube: cl, Policy: pol(), AgentsNamespace: "kagent", MinInterval: time.Millisecond, Resync: time.Hour, Backoff: 10 * time.Millisecond})
	return &env{t: t, srv: s, c: c}
}

func (e *env) seed(name, sa string, agents []string, user api.AccessUserID, methods ...string) {
	e.t.Helper()
	user = bind(sa, user)
	ns, n, _ := strings.Cut(sa, "/")
	var as []any
	for _, a := range agents {
		as = append(as, map[string]any{"name": a})
	}
	var ms []any
	for _, m := range methods {
		ms = append(ms, m)
	}
	u := map[string]any{}
	if user.Exact != "" {
		u["exact"] = user.Exact
	}
	if user.Prefix != "" {
		u["prefix"] = user.Prefix
	}
	e.srv.Seed("agentaccesses", kubetest.Object{"apiVersion": "openagentix.io/v1alpha1", "kind": "AgentAccess",
		"metadata": kubetest.Object{"name": name, "namespace": "kagent"},
		"spec":     kubetest.Object{"caller": map[string]any{"serviceAccount": map[string]any{"namespace": ns, "name": n}}, "agents": as, "userId": u, "methods": ms}})
}

func (e *env) pass() {
	e.t.Helper()
	if _, _, err := e.c.pass(context.Background()); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) list() map[string]string {
	cm, _ := e.srv.Get("configmaps", gateNS, cmName)
	out := map[string]string{}
	d, _ := cm["data"].(map[string]any)
	for k, v := range d {
		out[k], _ = v.(string)
	}
	return out
}

func (e *env) status(name string) api.AccessStatus {
	o, ok := e.srv.Get("agentaccesses", "kagent", name)
	if !ok {
		e.t.Fatalf("no %s", name)
	}
	a, err := api.AccessFromObject(o)
	if err != nil {
		e.t.Fatal(err)
	}
	return a.Status
}

func cond(t *testing.T, st api.AccessStatus, typ, status, reason string) {
	t.Helper()
	c := st.Condition(typ)
	if c.Status != status || c.Reason != reason {
		t.Fatalf("%s = %s/%s (%s), want %s/%s", typ, c.Status, c.Reason, c.Message, status, reason)
	}
	if !api.ValidAccessReason(typ, c.Reason) {
		t.Fatalf("reason %q of %s is not in the documented table", c.Reason, typ)
	}
}

func (e *env) writes(plural string) int {
	n := 0
	for _, r := range e.srv.Requests() {
		if r.Method == "PATCH" && strings.Contains(r.Path, "/"+plural) {
			n++
		}
	}
	return n
}

func TestAcceptedRuleIsPublishedAndReady(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	if got := e.list()["smoke.helper"]; got != "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage" || len(e.list()) != 1 {
		t.Fatalf("%v", e.list())
	}
	st := e.status("smoke")
	cond(t, st, "Accepted", "True", "Accepted")
	cond(t, st, "Ready", "True", "Ready")
	cond(t, st, "Synced", "True", "Synced")
	if st.ObservedGeneration != 1 || st.Caller != "serviceaccount:ci/smoke" || len(st.Agents) != 1 || st.Agents[0] != "kagent/helper" || st.Controller.ListHash == "" {
		t.Fatalf("%+v", st)
	}
}

func TestRefusedRuleIsNotPublishedAndSaysWhy(t *testing.T) {
	e := newEnv(t)
	e.seed("bad", "prod/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	if len(e.list()) != 0 {
		t.Fatalf("%v", e.list())
	}
	st := e.status("bad")
	cond(t, st, "Accepted", "False", "PolicyViolation")
	cond(t, st, "Ready", "False", "NotAccepted")
	if len(st.Violations) == 0 || !strings.Contains(st.Violations[0], "callerNamespaces") {
		t.Fatalf("%v", st.Violations)
	}
}

func TestDeletedRuleLeavesTheListAtTheNextPass(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	if len(e.list()) != 1 {
		t.Fatal("setup")
	}
	if err := kube.New(e.srv.URL, e.srv.Client(), func() (string, error) { return "t", nil }).Delete(context.Background(), accessRes, "kagent", "smoke"); err != nil {
		t.Fatal(err)
	}
	e.pass()
	if len(e.list()) != 0 {
		t.Fatalf("a deleted rule must be gone from the list: %v", e.list())
	}
}

func TestPolicyCannotDriftEntriesStayWhatTheRulesSay(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	e.srv.Modify("configmaps", gateNS, cmName, func(o kubetest.Object) {
		d := o["data"].(map[string]any)
		d["smoke.helper"] = "caller=prod/evil user=exact:x methods=SendMessage"
		d["evil.helper"] = "caller=ci/evil user=exact:y methods=SendMessage"
	})
	e.pass()
	got := e.list()
	if len(got) != 1 || got["smoke.helper"] != "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage" {
		t.Fatalf("drift must be written back: %v", got)
	}
}

func TestSecondPassWithNothingNewWritesNothing(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.seed("bad", "prod/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	cm, st := e.writes("configmaps"), e.writes("agentaccesses")
	e.pass()
	if e.writes("configmaps") != cm || e.writes("agentaccesses") != st {
		t.Fatal("an unchanged world must cause no write")
	}
}

func TestNothingIsPublishedWhenTheListCannotBeRead(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	before := len(e.srv.Requests())
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.HasSuffix(r.Path, "/agentaccesses") {
			return 500, map[string]any{"kind": "Status", "reason": "InternalError"}, true
		}
		return 0, nil, false
	}
	if _, _, err := e.c.pass(context.Background()); err == nil {
		t.Fatal("a failed list is an error")
	}
	for _, r := range e.srv.Requests()[before:] {
		if r.Method != "GET" {
			t.Fatalf("a half-read cache must publish nothing, but %s %s was sent", r.Method, r.Path)
		}
	}
	if len(e.list()) != 1 {
		t.Fatal("the published list is left alone")
	}
}

func TestRefusedWriteEndsWithTheEmptyListNeverTheOldOne(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	if len(e.list()) != 1 {
		t.Fatal("setup")
	}
	e.seed("other", "ci/other", []string{"helper"}, ex("ci:other"), "SendMessage")
	// the admission guard refuses any write that has a value, and accepts a write that only removes keys
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && strings.Contains(r.Path, "/configmaps/"+cmName) {
			var p struct {
				Data map[string]any `json:"data"`
			}
			_ = json.Unmarshal(r.Body, &p)
			for _, v := range p.Data {
				if v != nil {
					return 422, map[string]any{"kind": "Status", "reason": "Invalid", "message": "SECRET-API-TEXT"}, true
				}
			}
		}
		return 0, nil, false
	}
	e.pass()
	if len(e.list()) != 0 {
		t.Fatalf("after a refused write the empty list is written: %v", e.list())
	}
	for _, n := range []string{"smoke", "other"} {
		st := e.status(n)
		cond(t, st, "Accepted", "True", "Accepted")
		cond(t, st, "Ready", "False", "PublishFailed")
		if !strings.Contains(st.Condition("Ready").Message, "empty list") || strings.Contains(st.Condition("Ready").Message, "SECRET-API-TEXT") {
			t.Fatalf("message %q", st.Condition("Ready").Message)
		}
	}
}

func TestUnreachableWriteLeavesTheOldListAndSaysSo(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	e.seed("other", "ci/other", []string{"helper"}, ex("ci:other"), "SendMessage")
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && strings.Contains(r.Path, "/configmaps/") {
			return 503, map[string]any{"kind": "Status", "reason": "ServiceUnavailable"}, true
		}
		return 0, nil, false
	}
	e.pass()
	if len(e.list()) != 1 {
		t.Fatalf("when nothing can be written the old list stays: %v", e.list())
	}
	st := e.status("other")
	cond(t, st, "Ready", "False", "PublishFailed")
	if strings.Contains(st.Condition("Ready").Message, "empty list") {
		t.Fatalf("it must not claim to have written the empty list: %q", st.Condition("Ready").Message)
	}
}

func TestMissingConfigMapIsPublishFailedAndTransient(t *testing.T) {
	e := newEnv(t)
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.HasSuffix(r.Path, "/configmaps/"+cmName) {
			return 404, map[string]any{"kind": "Status", "reason": "NotFound"}, true
		}
		return 0, nil, false
	}
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	st := e.status("smoke")
	cond(t, st, "Ready", "False", "PublishFailed")
	cond(t, st, "Synced", "False", "TransientError")
}

func TestTheControllerNeverTouchesSecrets(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	for _, r := range e.srv.Requests() {
		if strings.Contains(r.Path, "/secrets") {
			t.Fatalf("%s %s", r.Method, r.Path)
		}
		if r.Method == "PUT" || r.Method == "POST" || r.Method == "DELETE" {
			t.Fatalf("only reads and merge patches are sent: %s %s", r.Method, r.Path)
		}
		if r.Method == "PATCH" && !strings.Contains(r.Path, "/configmaps/"+cmName) && !strings.HasSuffix(r.Path, "/status") {
			t.Fatalf("a patch outside the list and the status: %s", r.Path)
		}
	}
}

func TestRunPublishesWhenARuleIsCreatedAndWhenTheListDrifts(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- e.c.Run(ctx) }()
	wait := func(what string, f func() bool) {
		t.Helper()
		for i := 0; i < 400; i++ {
			if f() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out: %s", what)
	}
	wait("ready", e.c.Ready)
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	wait("published", func() bool { return len(e.list()) == 1 })
	e.srv.Modify("configmaps", gateNS, cmName, func(o kubetest.Object) {
		o["data"].(map[string]any)["evil.helper"] = "caller=ci/evil user=exact:y methods=SendMessage"
	})
	wait("drift removed", func() bool { return len(e.list()) == 1 })
	cancel()
	<-done
}

func TestEveryReasonTheControllerSetsIsDocumented(t *testing.T) {
	e := newEnv(t)
	e.seed("ok", "ci/ok", []string{"a"}, ex("ci:ok"), "SendMessage")
	e.seed("bad", "prod/x", []string{"a"}, ex("x"), "SendMessage")
	e.seed("dup", "ci/ok", []string{"a"}, ex("ci:ok"), "SendMessage")
	e.pass()
	for _, n := range []string{"ok", "bad", "dup"} {
		for _, c := range e.status(n).Conditions {
			if !api.ValidAccessReason(c.Type, c.Reason) {
				t.Errorf("%s: %s reason %q is not documented", n, c.Type, c.Reason)
			}
		}
	}
}

// A grant names an agent. The controller remembers which object (uid) stood behind the name when the grant was taken up, and does
// not keep the grant in force for another object under the same name.
func (e *env) agent(name string) {
	e.srv.Seed("agentdefinitions", kubetest.Object{"apiVersion": "openagentix.io/v1alpha1", "kind": "AgentDefinition", "metadata": kubetest.Object{"name": name, "namespace": "kagent"}, "spec": kubetest.Object{}})
}

func (e *env) replaceAgent(name string) {
	e.srv.Modify("agentdefinitions", "kagent", name, func(o kubetest.Object) {
		o["metadata"].(kubetest.Object)["uid"] = "00000000-0000-4000-8000-0000000000ff"
	})
}

func (e *env) uidOf(name string) string {
	o, _ := e.srv.Get("agentdefinitions", "kagent", name)
	return o["metadata"].(map[string]any)["uid"].(string)
}

func TestAnAgentReplacedUnderTheSameNameLosesItsGrantsUntilTheRuleIsEdited(t *testing.T) {
	e := newEnv(t)
	e.agent("helper")
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	if len(e.list()) != 1 {
		t.Fatalf("the grant is published while the agent is the one it was given for: %v", e.list())
	}
	st := e.status("smoke")
	cond(t, st, "Ready", "True", "Ready")
	if len(st.Controller.AgentUIDs) != 1 || st.Controller.AgentUIDs[0].Name != "helper" || st.Controller.AgentUIDs[0].UID != e.uidOf("helper") {
		t.Fatalf("the uid is remembered: %+v", st.Controller)
	}

	e.replaceAgent("helper") // deleted and created again: same name, another object
	e.pass()
	if len(e.list()) != 0 {
		t.Fatalf("a grant must not follow the name to another agent: %v", e.list())
	}
	st = e.status("smoke")
	cond(t, st, "Accepted", "True", "Accepted")
	cond(t, st, "Ready", "False", "AgentChanged")
	if !strings.Contains(st.Condition("Ready").Message, "helper") {
		t.Fatalf("the message names the agent: %s", st.Condition("Ready").Message)
	}

	// an edit of the rule is the access admin's decision to keep the grant for the agent that stands there now
	e.srv.Modify("agentaccesses", "kagent", "smoke", func(o kubetest.Object) {
		o["metadata"].(kubetest.Object)["generation"] = float64(2)
		o["spec"].(kubetest.Object)["methods"] = []any{"SendMessage", "GetTask"}
	})
	e.pass()
	if len(e.list()) != 1 {
		t.Fatalf("an edit of the rule confirms the agent: %v", e.list())
	}
	cond(t, e.status("smoke"), "Ready", "True", "Ready")
	if e.status("smoke").Controller.AgentUIDs[0].UID != "00000000-0000-4000-8000-0000000000ff" {
		t.Fatalf("the new uid is remembered: %+v", e.status("smoke").Controller)
	}
}

func TestAGrantForAnAgentThatDoesNotExistYetTakesTheFirstOneThatAppears(t *testing.T) {
	e := newEnv(t)
	e.seed("smoke", "ci/smoke", []string{"later"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	cond(t, e.status("smoke"), "Ready", "True", "Ready")
	if len(e.status("smoke").Controller.AgentUIDs) != 0 {
		t.Fatalf("nothing to remember yet: %+v", e.status("smoke").Controller)
	}
	e.agent("later")
	e.pass()
	if len(e.status("smoke").Controller.AgentUIDs) != 1 {
		t.Fatalf("the agent that appears is remembered: %+v", e.status("smoke").Controller)
	}
	e.replaceAgent("later")
	e.pass()
	cond(t, e.status("smoke"), "Ready", "False", "AgentChanged")
}

func TestADeletedAgentKeepsItsGrantEntryAndAReplacementIsHeldBack(t *testing.T) {
	e := newEnv(t)
	e.agent("helper")
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	e.replaceAgent("helper")
	e.pass()
	cond(t, e.status("smoke"), "Ready", "False", "AgentChanged")
	// still held back on the next pass: the verdict does not wear off
	e.pass()
	if len(e.list()) != 0 {
		t.Fatalf("%v", e.list())
	}
	cond(t, e.status("smoke"), "Ready", "False", "AgentChanged")
}

// A failed read of the agents must not block a revoke: removals are applied, additions wait, and the status says what happened.
func TestFailedAgentListStillAppliesRemovals(t *testing.T) {
	e := newEnv(t)
	e.agent("helper")
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.seed("keep", "ci/keep", []string{"helper"}, ex("ci:keep"), "SendMessage")
	e.pass()
	if len(e.list()) != 2 {
		t.Fatalf("setup: %v", e.list())
	}
	if err := kube.New(e.srv.URL, e.srv.Client(), func() (string, error) { return "t", nil }).Delete(context.Background(), accessRes, "kagent", "smoke"); err != nil {
		t.Fatal(err)
	}
	e.seed("late", "ci/late", []string{"helper"}, ex("ci:late"), "SendMessage")
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/agentdefinitions") {
			return 500, map[string]any{"kind": "Status", "reason": "InternalError"}, true
		}
		return 0, nil, false
	}
	e.pass()
	l := e.list()
	if _, ok := l["smoke.helper"]; ok {
		t.Fatalf("the deleted rule must leave the list although the agents cannot be listed: %v", l)
	}
	if _, ok := l["late.helper"]; ok {
		t.Fatalf("an entry that cannot be confirmed must not be added: %v", l)
	}
	if _, ok := l["keep.helper"]; !ok {
		t.Fatalf("an entry that stands must stay: %v", l)
	}
	st := e.status("keep")
	cond(t, st, "Synced", "False", "TransientError")
	cond(t, e.status("late"), "Synced", "False", "TransientError")
	if !e.c.retry {
		t.Fatal("the pass must be retried soon")
	}
	// the agents come back: the new rule is confirmed and added
	e.srv.Intercept = nil
	e.pass()
	if _, ok := e.list()["late.helper"]; !ok {
		t.Fatalf("%v", e.list())
	}
	cond(t, e.status("late"), "Synced", "True", "Synced")
}

func TestADeletedAgentLeavesTheListAtOnce(t *testing.T) {
	e := newEnv(t)
	e.agent("helper")
	e.seed("smoke", "ci/smoke", []string{"helper"}, ex("ci:smoke"), "SendMessage")
	e.pass()
	if len(e.list()) != 1 {
		t.Fatal("setup")
	}
	if err := kube.New(e.srv.URL, e.srv.Client(), func() (string, error) { return "t", nil }).Delete(context.Background(), agentRes, "kagent", "helper"); err != nil {
		t.Fatal(err)
	}
	e.pass()
	if len(e.list()) != 0 {
		t.Fatalf("an agent that is gone is not confirmed, so its entry is held back: %v", e.list())
	}
	cond(t, e.status("smoke"), "Ready", "False", "AgentChanged")
}

// waitReturns runs wait in the background and says whether it returned within d.
func (e *env) waitReturns(rv, cmRV string, d time.Duration) bool {
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { e.c.wait(ctx, rv, cmRV, time.Hour); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(d):
		return false
	}
}

func TestAnAgentThatARuleNamesTriggersAPassWhenItIsDeletedOrCreated(t *testing.T) {
	e := newEnv(t)
	e.agent("helper")
	e.seed("smoke", "ci/smoke", []string{"helper", "later"}, ex("ci:smoke"), "SendMessage")
	rv, cmRV, err := e.c.pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// start the watches, then change things that no rule names: no pass
	done := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { e.c.wait(ctx, rv, cmRV, time.Hour); close(done) }()
	time.Sleep(200 * time.Millisecond)
	e.agent("unrelated")
	select {
	case <-done:
		t.Fatal("an agent that no rule names must not start a pass")
	case <-time.After(300 * time.Millisecond):
	}
	e.agent("later") // a named agent appears
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("a named agent that appears must start a pass")
	}
	// and a named agent that is deleted
	rv, cmRV, err = e.c.pass(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if e.waitReturns(rv, cmRV, 300*time.Millisecond) {
		t.Fatal("nothing changed")
	}
	del := make(chan bool)
	go func() { del <- e.waitReturns(rv, cmRV, 3*time.Second) }()
	time.Sleep(200 * time.Millisecond)
	if err := kube.New(e.srv.URL, e.srv.Client(), func() (string, error) { return "t", nil }).Delete(context.Background(), agentRes, "kagent", "helper"); err != nil {
		t.Fatal(err)
	}
	if !<-del {
		t.Fatal("a named agent that is deleted must start a pass")
	}
}
