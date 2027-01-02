package registrygw_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

// ADR 0033 Amendment 9: the controller checks a render against the cluster before it writes. Every object of a render is sent as a dry-run apply (dryRun=All:
// authorization, admission and validation run, nothing is stored). The real writes start only when all of them were accepted. A refusal of the check writes
// nothing and deletes nothing.

func chartSentence(t *testing.T, prefix string) string {
	t.Helper()
	for _, s := range kube.ChartDenials() {
		if strings.HasPrefix(s, prefix) {
			return s
		}
	}
	t.Fatalf("the chart has no sentence that starts with %q", prefix)
	return ""
}

// inTools says whether a request is about the tools namespace.
func inTools(r kubetest.Request) bool { return strings.Contains(r.Path, "/namespaces/"+tools+"/") }

// realWrites counts the requests since mark that change something in the tools namespace (a dry run does not).
func (e *env) realWrites(mark int) (n int) {
	for _, r := range e.srv.Requests()[mark:] {
		if inTools(r) && r.Method != "GET" && !r.DryRun() {
			n++
		}
	}
	return n
}

func (e *env) dryRuns(mark int) (n int) {
	for _, r := range e.srv.Requests()[mark:] {
		if inTools(r) && r.Method == "PATCH" && r.DryRun() {
			n++
		}
	}
	return n
}

// refuseKind makes the cluster refuse every write and every dry run of one kind, as the chart's guard would.
func (e *env) refuseKind(plural, sentence string) {
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && strings.Contains(r.Path, "/namespaces/"+tools+"/"+plural+"/") {
			return status(403, "Forbidden", denied("openagentix-control-plane-guard-registry-gateway", sentence))
		}
		return 0, nil, false
	}
}

// A render that the cluster refuses is found by the check: the version is held with RenderRefused and the chart's own sentence, and the controller wrote
// nothing and deleted nothing, at any time.
func TestARenderTheClusterRefusesIsFoundByTheCheckAndNothingIsWrittenOrDeleted(t *testing.T) {
	sentence := chartSentence(t, "NetworkPolicy: ingress only")
	e := newEnv(t, bigCaps)
	e.refuseKind("networkpolicies", sentence)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	mark := len(e.srv.Requests())
	e.start()
	until(t, "the reason is RenderRefused", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
	_, msg := e.reason()
	if !strings.Contains(msg, sentence) {
		t.Errorf("the message lacks the chart's sentence: %q", msg)
	}
	if strings.Contains(msg, "NameCollision") || strings.Contains(msg, "removed first") {
		t.Errorf("the message says something that did not happen: %q", msg)
	}
	stays(t, "nothing is written or deleted", 600*time.Millisecond, func() bool { return e.realWrites(mark) == 0 })
	if e.dryRuns(mark) == 0 {
		t.Error("no dry run was sent: the control shows nothing (the render is not checked)")
	}
	if n := len(e.gateways()); n != 0 {
		t.Errorf("%d gateways exist", n)
	}
	for _, plural := range []string{"serviceaccounts", "rolebindings", "networkpolicies", "mcpgroups", "mcpserverentries", "mcpexternalauthconfigs"} {
		if n := len(e.srv.List(plural, tools)); n != 0 {
			t.Errorf("%d %s exist", n, plural)
		}
	}
}

// Control: with nothing refused, the same render is written, and every write was preceded by the dry runs of all seven kinds.
func TestTheRealWritesStartOnlyAfterEveryObjectOfTheRenderWasAcceptedByADryRun(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	mark := len(e.srv.Requests())
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
	reqs := e.srv.Requests()[mark:]
	firstReal, lastDry := -1, -1
	dryKinds := map[string]bool{}
	for i, r := range reqs {
		if !inTools(r) || r.Method != "PATCH" {
			continue
		}
		if r.DryRun() {
			lastDry = i
			dryKinds[kindOfPath(r.Path)] = true
		} else if firstReal < 0 {
			firstReal = i
		}
	}
	if firstReal < 0 || lastDry < 0 {
		t.Fatalf("first real write at %d, last dry run at %d", firstReal, lastDry)
	}
	if lastDry > firstReal {
		t.Errorf("a dry run (request %d) came after the first real write (request %d)", lastDry, firstReal)
	}
	for _, k := range []string{"virtualmcpservers", "mcpgroups", "mcpserverentries", "mcpexternalauthconfigs", "serviceaccounts", "rolebindings", "networkpolicies"} {
		if !dryKinds[k] {
			t.Errorf("no dry run of %s", k)
		}
	}
	// every dry run names an owner for the children (the gateway has none yet), the real writes name the uid the API server gave
	real, _ := e.srv.Get("virtualmcpservers", tools, gw)
	realUID := kube.Meta(real).String("uid")
	for _, r := range reqs {
		if !inTools(r) || r.Method != "PATCH" || kindOfPath(r.Path) == "virtualmcpservers" {
			continue
		}
		var o map[string]any
		_ = json.Unmarshal(r.Body, &o)
		refs, _ := kube.Meta(o)["ownerReferences"].([]any)
		if len(refs) != 1 {
			t.Errorf("%s (dry run %v): %d owner references", r.Path, r.DryRun(), len(refs))
			continue
		}
		uid, _ := refs[0].(map[string]any)["uid"].(string)
		switch {
		case r.DryRun() && (uid == "" || uid == realUID):
			t.Errorf("%s: a dry run names the owner %q (a placeholder that is not the uid of a real object is expected, the gateway does not exist yet)", r.Path, uid)
		case !r.DryRun() && uid != realUID:
			t.Errorf("%s: a real write names the owner %q, not the gateway's uid %q", r.Path, uid, realUID)
		}
	}
	// the dry run stored nothing: one of each kind
	if n := len(e.srv.List("serviceaccounts", tools)); n != 1 {
		t.Errorf("%d accounts", n)
	}
}

func kindOfPath(p string) string {
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i, s := range parts {
		if s == "namespaces" && i+2 < len(parts) {
			return parts[i+2]
		}
	}
	return ""
}

// The check stops at the first refusal, and the later objects are not sent: a refused render costs a few requests, not one for each object.
func TestTheCheckStopsAtTheFirstRefusal(t *testing.T) {
	sentence := chartSentence(t, "MCPGroup: only a description")
	e := newEnv(t, bigCaps)
	e.refuseKind("mcpgroups", sentence)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	until(t, "the reason is RenderRefused", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
	var seq []string
	for _, r := range e.srv.Requests() {
		if inTools(r) && r.Method == "PATCH" && r.DryRun() {
			seq = append(seq, kindOfPath(r.Path))
		}
	}
	cut := -1
	for i, k := range seq {
		if k == "mcpgroups" {
			cut = i
			break
		}
	}
	if cut < 0 {
		t.Fatalf("the group was never checked: %v", seq)
	}
	// the renderer lists the group before the entries and the auth configs, and the first attempt stops at the group; a later attempt starts again from the
	// gateway, so entries and auth configs never appear in the log at all
	for _, k := range seq {
		if k == "mcpserverentries" || k == "mcpexternalauthconfigs" {
			t.Errorf("%s was checked after the group was refused: %v", k, seq)
		}
	}
}

// The retries of a refused render wait longer each time, up to a cap, and the number of requests in a period is bounded by that schedule.
// Backoff 20 ms doubling to 160 ms (testMaxBackoff): the attempts are at 0, 20, 60, 140, 300, 460 ms and so on.
func TestTheRetriesOfARefusedRenderWaitLongerEachTimeAndTheRequestsOfOneVersionAreBounded(t *testing.T) {
	sentence := chartSentence(t, "NetworkPolicy: ingress only")
	e := newEnv(t, bigCaps)
	var gwChecks atomic.Int32
	gwn := ""
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && gwn != "" && strings.HasSuffix(r.Path, "/virtualmcpservers/"+gwn) && r.DryRun() {
			gwChecks.Add(1)
		}
		if r.Method == "PATCH" && strings.Contains(r.Path, "/namespaces/"+tools+"/networkpolicies/") {
			return status(403, "Forbidden", denied("openagentix-control-plane-guard-registry-gateway", sentence))
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	gwn = e.gateway("lookup", "1")
	mark := len(e.srv.Requests())
	began := time.Now()
	e.start()
	until(t, "the reason is RenderRefused", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
	time.Sleep(1700*time.Millisecond - time.Since(began))
	elapsed := time.Since(began)
	bound := attemptsIn(elapsed)
	got := int(gwChecks.Load())
	if got < 4 {
		t.Errorf("only %d attempts in %v: the render is not tried again", got, elapsed)
	}
	if got > bound {
		t.Errorf("%d attempts in %v, the schedule allows %d (a wait that does not grow sends far more: %d at 20 ms)", got, elapsed, bound, int(elapsed/(20*time.Millisecond)))
	}
	if n := e.realWrites(mark); n != 0 {
		t.Errorf("%d real writes", n)
	}
	// the most requests one attempt sends is one for each object of the render
	if n := e.dryRuns(mark); n > bound*8 {
		t.Errorf("%d dry runs in %d attempts", n, got)
	}
}

// attemptsIn is the most attempts the schedule of the tests allows in a time: one at the start, then after 20 ms, 40 ms, 80 ms and every 160 ms
// (testMaxBackoff), with 2 more for the timers and the first pass.
func attemptsIn(elapsed time.Duration) int {
	n, at, wait := 1, time.Duration(0), 20*time.Millisecond
	for {
		at += wait
		if at > elapsed {
			break
		}
		n++
		wait = min(wait*2, testMaxBackoff)
	}
	return n + 2
}

// A pass that fails for another reason than a refusal (here the API server answers 500 to the check) also waits longer each time: a persistent fault of the
// cluster costs one request for each wait, and nothing is written.
func TestAFailingCheckIsTriedAgainAtAGrowingWaitAndWritesNothing(t *testing.T) {
	e := newEnv(t, bigCaps)
	var checks atomic.Int32
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && r.DryRun() && strings.Contains(r.Path, "/namespaces/"+tools+"/virtualmcpservers/") {
			checks.Add(1)
			return status(500, "InternalError", "x")
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	began := time.Now()
	e.start()
	until(t, "the check was sent", func() bool { return checks.Load() > 0 })
	time.Sleep(1500 * time.Millisecond)
	elapsed := time.Since(began)
	if got, bound := int(checks.Load()), attemptsIn(elapsed); got < 4 || got > bound {
		t.Errorf("%d checks in %v: want from 4 to %d (a fixed wait of 20 ms gives about %d)", got, elapsed, bound, int(elapsed/(20*time.Millisecond)))
	}
	if n := e.realWrites(0); n != 0 {
		t.Errorf("%d real writes", n)
	}
}

// A child that was deleted by hand is written again only when the check accepts it: a guard that refuses it now leaves the gateway and the other children as
// they are, and nothing is written.
func TestAMissingChildIsNotWrittenWhileTheCheckRefusesIt(t *testing.T) {
	sentence := chartSentence(t, "NetworkPolicy: ingress only")
	e := newEnv(t, bigCaps)
	var refuse atomic.Bool
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if refuse.Load() && r.Method == "PATCH" && strings.Contains(r.Path, "/namespaces/"+tools+"/networkpolicies/") {
			return status(403, "Forbidden", denied("openagentix-control-plane-guard-registry-gateway", sentence))
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed with the network policy", func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		return sealed(o) && len(e.srv.List("networkpolicies", tools)) == 1
	})
	e.quiet(300 * time.Millisecond)
	first, _ := e.srv.Get("virtualmcpservers", tools, gw)
	refuse.Store(true)
	if err := e.cl.Delete(context.Background(), policyKind, tools, gw); err != nil {
		t.Fatal(err)
	}
	mark := len(e.srv.Requests())
	until(t, "the refusal is reported", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
	stays(t, "nothing is written, and the gateway stays", 400*time.Millisecond, func() bool {
		o, ok := e.srv.Get("virtualmcpservers", tools, gw)
		return ok && kube.Meta(o)["uid"] == kube.Meta(first)["uid"] && e.realWrites(mark) == 0
	})
}

// The cases that used to make a loop: a URL that the schema of an older release allowed and the gateway guard refuses. The server version is not accepted, its
// status says why, the profile that pins it is held, and the controller sends nothing to the tools namespace: not a dry run, not a write, not a delete.
func TestAServerVersionWithAUrlTheGuardRefusesIsNotAcceptedAndCostsNoRequestToTheToolsNamespace(t *testing.T) {
	for name, url := range map[string]string{
		"a URL of 1100 characters":           "https://mcp.vuln.example/mcp?q=" + strings.Repeat("a", 1100),
		"a private host in upper case":       "http://Records.team.svc.cluster.local:8080/mcp",
		"a private host with a trailing dot": "http://records.team.svc.cluster.local.:8080/mcp",
	} {
		url := url
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			e.item("toolservers", team, "vuln")
			e.item("toolprofiles", team, "lookup")
			server, h := e.serverVersion(team, "vuln", "1", url)
			e.publishApproved("lookup", "1", server, h)
			e.start()
			until(t, "the server version says why it is not accepted", func() bool {
				c := cond(e.status("toolserverversions", team, server), "Accepted")
				return c != nil && c["status"] == "False" && c["reason"] == "PolicyViolation"
			})
			c := cond(e.status("toolserverversions", team, server), "Accepted")
			if msg, _ := c["message"].(string); !strings.Contains(msg, "URL") {
				t.Errorf("the sentence does not say that it is the URL: %q", msg)
			}
			until(t, "the profile is not served", func() bool { s, _, _ := e.ready("lookup"); return s == "False" })
			stays(t, "no request goes to the tools namespace for writing or checking", 400*time.Millisecond, func() bool {
				for _, r := range e.srv.Requests() {
					if inTools(r) && r.Method != "GET" {
						return false
					}
				}
				return true
			})
			if e.served("lookup") != "" || len(e.gateways()) != 0 {
				t.Errorf("served %q, gateways %v", e.served("lookup"), e.gateways())
			}
		})
	}
}

// A gateway that an earlier attempt left incomplete (the process stopped before the seal) is not removed by a refusal of the check: the check wrote nothing, so
// there is nothing of this attempt to take back (ADR 0033 Amendment 9, point 1). It is completed when the check is accepted.
func TestARefusedCheckKeepsAnIncompleteGatewayAsItIs(t *testing.T) {
	sentence := chartSentence(t, "NetworkPolicy: ingress only")
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	gwn := e.gateway("lookup", "1")
	// first process: the draft and the children are written and the seal fails every time, so the gateway stays incomplete
	var real atomic.Int32
	var sealFailed atomic.Bool
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && !r.DryRun() && strings.HasSuffix(r.Path, "/virtualmcpservers/"+gwn) && real.Add(1) >= 2 {
			sealFailed.Store(true)
			return status(500, "InternalError", "x")
		}
		return 0, nil, false
	}
	e.start()
	until(t, "the seal was refused with a server error", sealFailed.Load)
	e.stop()
	obj, ok := e.srv.Get("virtualmcpservers", tools, gwn)
	if !ok {
		t.Fatal("control: the incomplete gateway is there")
	}
	uid := kube.Meta(obj).String("uid")
	// second process: the cluster refuses the render at the check
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && r.DryRun() && strings.Contains(r.Path, "/namespaces/"+tools+"/networkpolicies/") {
			return status(403, "Forbidden", denied("openagentix-control-plane-guard-registry-gateway", sentence))
		}
		return 0, nil, false
	}
	mark := len(e.srv.Requests())
	e.restart(e.cl, nil)
	e.start()
	until(t, "the reason is RenderRefused", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
	time.Sleep(300 * time.Millisecond)
	if n := e.realWrites(mark); n != 0 {
		t.Errorf("%d real writes (a write or a delete) after a refused check", n)
	}
	now, ok := e.srv.Get("virtualmcpservers", tools, gwn)
	if !ok || kube.Meta(now).String("uid") != uid {
		t.Errorf("the incomplete gateway was removed or replaced by a refused check (there: %v)", ok)
	}
}

// After a start every version that was refused before is checked once, and with no spread they would all be checked in the same instant. The first check of
// each version that has no gateway is put off by a random part of Config.StartSpread, in the window of the start only (ADR 0033 Amendment 9, point 4).
func TestTheFirstChecksAfterAStartAreSpreadOverTheStartWindow(t *testing.T) {
	const profiles = 12
	const spread = 480 * time.Millisecond
	e := newEnv(t, registrygw.Caps{PerNamespace: 40, Total: 200})
	var mu sync.Mutex
	first := map[string]time.Time{}
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && r.DryRun() && strings.Contains(r.Path, "/namespaces/"+tools+"/virtualmcpservers/") {
			mu.Lock()
			if _, ok := first[r.Path]; !ok {
				first[r.Path] = time.Now()
			}
			mu.Unlock()
		}
		return 0, nil, false
	}
	server, h := e.scene("p0")
	e.publishApproved("p0", "1", server, h)
	for i := 1; i < profiles; i++ {
		name := fmt.Sprintf("p%d", i)
		e.item("toolprofiles", team, name)
		e.publishApproved(name, "1", server, h)
	}
	var calls atomic.Int32
	e.tweak = func(c *registrygw.Config) {
		c.StartSpread = spread
		c.Jitter = func() float64 { return float64(calls.Add(1)-1) / profiles } // 0, 1/12 ... 11/12: a fixed draw
	}
	e.restart(e.cl, nil)
	e.start()
	until(t, "every version was checked", func() bool { mu.Lock(); defer mu.Unlock(); return len(first) == profiles })
	mu.Lock()
	defer mu.Unlock()
	lo, hi := time.Now(), time.Time{}
	for _, at := range first {
		if at.Before(lo) {
			lo = at
		}
		if at.After(hi) {
			hi = at
		}
	}
	if d := hi.Sub(lo); d < spread/2 {
		t.Errorf("the first checks of %d versions came within %v of each other, want them spread over more than %v", profiles, d, spread/2)
	}
}

// The controller's own cache of the children is filled by a list and a watch, and it can be behind the gateway's. A child that the cache does not know yet
// but that the read of its name finds as the controller's own is not missing: nothing is checked and nothing is written for it. (Without this, a pass that a
// fast machine starts between two events sends a check and a write for an object that is there.)
func TestAChildThatTheCacheDoesNotKnowYetButTheReadFindsIsNotWrittenAgain(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	gwn := e.gateway("lookup", "1")
	e.start()
	until(t, "the gateway", func() bool { return e.has(gwn) })
	e.report(gwn, true)
	until(t, "ready", func() bool { s, _, _ := e.ready("lookup"); return s == "True" })
	e.stop()
	// a new process whose list of the network policies is behind: it is empty, and so is the watch
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+tools+"/networkpolicies") && !strings.Contains(r.Query, "fieldSelector") {
			if strings.Contains(r.Query, "watch=true") {
				return 200, map[string]any{}, true
			}
			return 200, map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicyList", "metadata": map[string]any{"resourceVersion": "1"}, "items": []any{}}, true
		}
		return 0, nil, false
	}
	mark := len(e.srv.Requests())
	e.restart(e.cl, nil)
	e.start()
	until(t, "ready again", func() bool { s, _, _ := e.ready("lookup"); return s == "True" })
	time.Sleep(300 * time.Millisecond)
	for _, r := range e.srv.Requests()[mark:] {
		if inTools(r) && r.Method != "GET" && strings.Contains(r.Path, "/networkpolicies/") {
			t.Errorf("a network policy that is there was checked or written again: %s %s dry=%v", r.Method, r.Path, r.DryRun())
		}
	}
}
