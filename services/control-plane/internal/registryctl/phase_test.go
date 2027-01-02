package registryctl

import (
	"fmt"
	"math/rand"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// Tests of the phase read (ADR 0033 Amendment 6, point 6): an answer counts only when it was read after the last deletion the controller saw in the
// namespace, and a namespace whose phase was never read is not evaluated.

// getsOf is the GET requests of the Namespace object of one namespace.
func getsOf(e *env, ns string) int {
	n := 0
	for _, r := range nsGets(e) {
		if r.Path == "/api/v1/namespaces/"+ns {
			n++
		}
	}
	return n
}

// failNamespaceGets answers a GET of the Namespace object of ns with code while on is true.
func failNamespaceGets(e *env, ns string, code int, on *atomic.Bool) {
	prev := e.srv.Intercept
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if on.Load() && r.Method == "GET" && r.Path == "/api/v1/namespaces/"+ns {
			return code, map[string]any{"kind": "Status", "code": code, "reason": "Forbidden"}, true
		}
		if prev != nil {
			return prev(r)
		}
		return 0, nil, false
	}
}

// laterScene: an item with a version that has an Approved and a stopping approval, and a second item with a Lapsed version, so that the controller has
// read the phase of the namespace as Active before the namespace starts to terminate.
func laterScene(e *env, stop string) (version string) {
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	if stop == api.StateDeprecated {
		e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateDeprecated, "alice")
	} else {
		e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	}
	e.item("toolservers", team, "other")
	o, oh := e.serverVersion(team, "other", "1", "alice")
	e.approve(team, "ook", api.ToolServerVersionKind, o, oh, api.StateApproved, "alice")
	return n
}

// holds waits a little and checks that the state of a version is the wanted one on every look.
func holds(t *testing.T, e *env, name, want string) {
	t.Helper()
	for i := 0; i < 30; i++ {
		if got := e.status("toolserverversions", team, name)["state"]; got != want {
			t.Fatalf("state %v, want %v", got, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestAStopIsNotLiftedByAnAnswerThatWasReadBeforeTheDeletion(t *testing.T) {
	for _, order := range []string{"stop first", "approval too"} {
		t.Run(order, func(t *testing.T) {
			clk := newClock()
			e := newEnv(t, policy(), func(c *Config) { c.Now = clk.Now })
			n := laterScene(e, api.StateRetired)
			e.start()
			e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
			// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
			e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
			// another item loses its approval: the controller has read the namespace as Active, a moment ago
			e.deleteObj(api.RegistryApprovalKind, team, "ook")
			e.waitStatus("toolserverversions", team, "other.1", stateIs("Lapsed"))
			e.quiet()
			// the namespace starts to terminate and its approvals are deleted with it
			e.srv.SeedNamespace(team, "Terminating")
			e.deleteObj(api.RegistryApprovalKind, team, "stop")
			if order == "approval too" {
				e.deleteObj(api.RegistryApprovalKind, team, "ok")
			}
			e.quiet()
			holds(t, e, n, "Retired")
			// after the time of an answer that was kept, and a new evaluation: still stopped
			clk.Add(11 * time.Second)
			e.serverVersion(team, "vuln", "2", "alice")
			e.quiet()
			holds(t, e, n, "Retired")
			clk.Add(11 * time.Second)
			if order == "stop first" {
				e.deleteObj(api.RegistryApprovalKind, team, "ok")
			}
			e.quiet()
			holds(t, e, n, "Retired")
			theControllerNeverListsOrWatchesNamespaces(t, e)
		})
	}
}

func TestADeprecatedVersionIsNotGivenBackItsNewUseWhileThePhaseIsUnknown(t *testing.T) {
	clk := newClock()
	e := newEnv(t, policy(), func(c *Config) { c.Now = clk.Now })
	n := laterScene(e, api.StateDeprecated)
	var deny atomic.Bool
	failNamespaceGets(e, team, 500, &deny)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Deprecated"))
	e.quiet()
	deny.Store(true) // the phase can no longer be read
	clk.Add(11 * time.Second)
	e.deleteObj(api.RegistryApprovalKind, team, "stop")
	e.quiet()
	holds(t, e, n, "Deprecated")
}

// With the phase known to be terminating no version is served, gets new use or is kept running, and a Retired version stays Retired.
func TestWithATerminatingNamespaceNoVersionIsServedAndARetiredOneStaysRetired(t *testing.T) {
	e := newEnv(t, policy())
	n := laterScene(e, api.StateRetired)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
	e.quiet()
	e.srv.SeedNamespace(team, "Terminating")
	e.deleteObj(api.RegistryApprovalKind, team, "stop") // a deletion: the next evaluation reads the phase
	e.deleteObj(api.RegistryApprovalKind, team, "ook")
	st := e.waitStatus("toolserverversions", team, "other.1", stateIs("Draft"))
	if c, _ := st["controller"].(map[string]any); c["stateCode"] != "NamespaceTerminating" {
		t.Fatalf("%v", st)
	}
	holds(t, e, n, "Retired")
	it := e.status("toolservers", team, "other")
	if cond(it, "Ready")["status"] == "True" {
		t.Fatalf("nothing is served from a namespace that is being deleted: %v", it)
	}
}

// A restart on a namespace that is being deleted, whose Retired approval is already gone: the phase is read first, and nothing is Approved or served.
func TestARestartOnATerminatingNamespaceShowsNoApprovedVersion(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *env, deny *atomic.Bool)
	}{
		{"terminating", func(e *env, deny *atomic.Bool) { e.srv.SeedNamespace(team, "Terminating") }},
		{"404", func(e *env, deny *atomic.Bool) { e.srv.DeleteNamespaceObject(team) }},
		{"403 then ok", func(e *env, deny *atomic.Bool) { e.srv.SeedNamespace(team, "Terminating"); deny.Store(true) }},
		{"500 then ok", func(e *env, deny *atomic.Bool) { e.srv.SeedNamespace(team, "Terminating"); deny.Store(true) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, policy())
			server, _, pv := profileScene(e)
			o, _ := e.srv.Get("toolprofileversions", team, pv)
			e.approve(team, "pok", api.ToolProfileVersionKind, pv, hashOfSpec(o["spec"].(map[string]any)), api.StateApproved, "alice")
			var deny atomic.Bool
			code := 403
			if c.name == "500 then ok" {
				code = 500
			}
			failNamespaceGets(e, team, code, &deny)
			c.setup(e, &deny)
			e.start()
			if deny.Load() {
				time.Sleep(200 * time.Millisecond)
				if len(e.srv.Matching("PATCH", "/namespaces/"+team+"/")) != 0 {
					t.Fatal("a status was written before the phase was read")
				}
				deny.Store(false)
			}
			st := e.waitStatus("toolserverversions", team, server, stateIs("Draft"))
			if c, _ := st["controller"].(map[string]any); c["stateCode"] != "NamespaceTerminating" {
				t.Fatalf("%v", st)
			}
			e.quiet()
			until(t, "loaded", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
			if r, _ := e.ctl.Profile(team, "lookup"); r.Served != "" {
				t.Fatalf("Profile served %q", r.Served)
			}
			e.waitStatus("toolprofileversions", team, pv, stateIs("Draft"))
		})
	}
}

// A namespace that is not terminating is unchanged, and one that was deleted and made again is evaluated normally after the kept answer expires.
func TestANamespaceThatIsMadeAgainIsEvaluatedNormally(t *testing.T) {
	clk := newClock()
	e := newEnv(t, policy(), func(c *Config) { c.Now = clk.Now })
	e.srv.SeedNamespace(team, "Terminating")
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Draft"))
	e.quiet()
	e.srv.SeedNamespace(team, "Active") // made again
	clk.Add(11 * time.Second)
	e.serverVersion(team, "vuln", "2", "alice") // an evaluation
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
}

// The platform namespace being deleted: the same rule, in that namespace only (the install is being removed).
func TestAPlatformNamespaceThatIsBeingDeletedServesNothing(t *testing.T) {
	e := newEnv(t, policy())
	e.srv.SeedNamespace(plat, "Terminating")
	e.item("toolservers", plat, "shared")
	n, h := e.serverVersion(plat, "shared", "1", "alice")
	e.approve(plat, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	tn := laterScene(e, api.StateRetired)
	e.start()
	st := e.waitStatus("toolserverversions", plat, n, stateIs("Draft"))
	if c, _ := st["controller"].(map[string]any); c["stateCode"] != "NamespaceTerminating" {
		t.Fatalf("%v", st)
	}
	e.waitStatus("toolserverversions", team, tn, stateIs("Retired"))
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved")) // the team namespace has its own phase
}

// A read of the Namespace that was made before a deletion was applied does not count for a copy of the caches that holds the deletion.
func TestAnAnswerReadBeforeADeletionDoesNotCountForACopyThatHoldsIt(t *testing.T) {
	e := newEnv(t, policy())
	n := laterScene(e, api.StateRetired)
	gate := make(chan struct{})
	var armed, blocked atomic.Bool
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if armed.Load() && r.Method == "GET" && r.Path == "/api/v1/namespaces/"+team && blocked.CompareAndSwap(false, true) {
			<-gate
			// the answer of a read that was made before the namespace began to be deleted
			return 200, map[string]any{"apiVersion": "v1", "kind": "Namespace", "metadata": map[string]any{"name": team}, "status": map[string]any{"phase": "Active"}}, true
		}
		return 0, nil, false
	}
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
	e.quiet()
	armed.Store(true)
	e.deleteObj(api.RegistryApprovalKind, team, "ook") // the evaluation that follows reads the phase, and the read waits
	until(t, "a read waits", func() bool { return blocked.Load() })
	e.ctl.mu.Lock()
	before := e.ctl.dels[team]
	e.ctl.mu.Unlock()
	e.srv.SeedNamespace(team, "Terminating")
	e.deleteObj(api.RegistryApprovalKind, team, "stop") // applied to the cache while the read waits
	until(t, "the deletion is in the cache", func() bool {
		e.ctl.mu.Lock()
		defer e.ctl.mu.Unlock()
		return e.ctl.dels[team] > before
	})
	close(gate)
	e.quiet()
	holds(t, e, n, "Retired")
	if got := getsOf(e, team); got < 2 {
		t.Fatalf("the late answer was used for a copy that holds the deletion: %d reads", got)
	}
}

// The first read of the phase of a namespace comes after the lists of that namespace.
func TestTheFirstPhaseReadComesAfterTheListsOfTheNamespace(t *testing.T) {
	e := newEnv(t, policy())
	laterScene(e, api.StateRetired)
	e.start()
	e.waitReady()
	until(t, "read", func() bool { return getsOf(e, team) > 0 })
	for _, ns := range []string{plat, team, team2} {
		firstGet, lastList := -1, -1
		for i, r := range e.srv.Requests() {
			if r.Method != "GET" {
				continue
			}
			if firstGet < 0 && r.Path == "/api/v1/namespaces/"+ns {
				firstGet = i
			}
			if strings.Contains(r.Path, "/namespaces/"+ns+"/") && !strings.Contains(r.Query, "watch=true") {
				lastList = i
			}
		}
		if firstGet >= 0 && firstGet < lastList {
			t.Fatalf("%s: the phase was read (request %d) before the last list (request %d)", ns, firstGet, lastList)
		}
	}
}

// A break-glass deletion of a Retired approval in a namespace that is not terminating lifts the stop, with one read of the namespace after it.
func TestABreakGlassDeletionInANamespaceThatIsNotTerminatingLiftsTheStopWithOneRead(t *testing.T) {
	e := newEnv(t, policy())
	n := laterScene(e, api.StateRetired)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
	e.quiet()
	before := getsOf(e, team)
	e.deleteObj(api.RegistryApprovalKind, team, "stop")
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	if got := getsOf(e, team) - before; got != 1 {
		t.Fatalf("%d reads of the namespace after the deletion, want 1", got)
	}
}

// Many evaluations and no deletion: one read for each namespace in all, whatever the clock does.
func TestManyEvaluationsAndNoDeletionReadEachNamespaceOnce(t *testing.T) {
	clk := newClock()
	e := newEnv(t, policy(), func(c *Config) { c.Now = clk.Now })
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
	const evaluations = 30
	for i := 0; i < evaluations; i++ {
		clk.Add(11 * time.Second)
		e.serverVersion(team, "vuln", fmt.Sprintf("%d", i+2), "alice")
		e.item("toolprofiles", team2, fmt.Sprintf("p%d", i))
		e.quiet()
	}
	for _, ns := range []string{plat, team, team2} {
		if got := getsOf(e, ns); got != 1 {
			t.Fatalf("%s: %d reads of the namespace for %d evaluations, want 1", ns, got, evaluations)
		}
	}
	t.Logf("measured: %d evaluations in 2 namespaces, the clock moved %v, %d reads of the Namespace objects (platform, team, team2: %d, %d, %d)",
		2*evaluations, time.Duration(evaluations)*11*time.Second, len(nsGets(e)), getsOf(e, plat), getsOf(e, team), getsOf(e, team2))
	theControllerNeverListsOrWatchesNamespaces(t, e)
}

// While the namespace is terminating, the reads are at most one in PhaseTTL, whatever the number of evaluations.
func TestATerminatingNamespaceIsReadAtMostOnceInTheTimeToKeepAnAnswer(t *testing.T) {
	clk := newClock()
	e := newEnv(t, policy(), func(c *Config) { c.Now = clk.Now })
	e.srv.SeedNamespace(team, "Terminating")
	n := laterScene(e, api.StateRetired)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
	e.quiet()
	base := getsOf(e, team)
	for i := 0; i < 20; i++ {
		e.deleteObj(api.RegistryApprovalKind, team, "ook")
		e.quiet()
		e.approve(team, "ook", api.ToolServerVersionKind, "other.1", hashOfSpec(serverSpec("other", "1", "alice", "https://mcp.other.example/mcp")), api.StateApproved, "alice")
		e.quiet()
	}
	if got := getsOf(e, team) - base; got > 1 {
		t.Fatalf("%d reads inside the time an answer is kept, want at most 1", got)
	}
	clk.Add(11 * time.Second)
	e.deleteObj(api.RegistryApprovalKind, team, "ook")
	e.quiet()
	if got := getsOf(e, team) - base; got < 1 || got > 2 {
		t.Fatalf("%d reads after the time passed", got)
	}
}

// A namespace whose phase was never read is not evaluated, is named by readyz, and is loaded when the read works.
func TestANamespaceWhosePhaseWasNeverReadIsNotEvaluated(t *testing.T) {
	e := newEnv(t, policy())
	n := laterScene(e, api.StateRetired)
	var deny atomic.Bool
	deny.Store(true)
	failNamespaceGets(e, team, 403, &deny)
	e.start()
	time.Sleep(500 * time.Millisecond)
	for _, k := range e.trace() {
		if k.NS == team {
			t.Fatalf("%v was evaluated before the phase of its namespace was read", k)
		}
	}
	if len(e.srv.Matching("PATCH", "/namespaces/"+team+"/")) != 0 {
		t.Fatal("a status was written in a namespace whose phase was never read")
	}
	s, ok := notInSync(e, team)
	if !ok || !s.PhaseNotRead || len(s.Kinds) != 0 {
		t.Fatalf("the namespace must be named with the phase, not a cache: %+v %v", s, ok)
	}
	if got := e.ctl.Lookup(team, api.ToolServerKind, "vuln"); got != NotLoaded {
		t.Errorf("Lookup: %v", got)
	}
	if res, got := e.ctl.Profile(team, "lookup"); res != nil || got != NotLoaded {
		t.Errorf("Profile: %v %v", res, got)
	}
	if !e.ctl.Ready() {
		// the platform namespace is read: the controller is ready, one namespace is not
		t.Error("only the team namespace cannot be read: the controller stays ready")
	}
	deny.Store(false)
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
	until(t, "loaded", func() bool { _, ok := notInSync(e, team); return !ok })
	theControllerNeverListsOrWatchesNamespaces(t, e)
}

// The platform namespace: when its phase was never read, no namespace is evaluated and the controller is not ready.
func TestThePlatformNamespaceWhosePhaseWasNeverReadStopsEveryNamespace(t *testing.T) {
	e := newEnv(t, policy())
	n := laterScene(e, api.StateRetired)
	var deny atomic.Bool
	deny.Store(true)
	failNamespaceGets(e, plat, 403, &deny)
	e.start()
	time.Sleep(500 * time.Millisecond)
	if len(e.trace()) != 0 || e.ctl.Ready() {
		t.Fatalf("evaluated %v, ready %v", e.trace(), e.ctl.Ready())
	}
	if s, ok := notInSync(e, plat); !ok || !s.PhaseNotRead {
		t.Fatalf("%+v %v", s, ok)
	}
	deny.Store(false)
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
	e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
}

// A restart: a controller that starts on a terminating namespace reads the phase before it writes anything, and a status of an earlier run is rewritten.
func TestAControllerThatStartsOnATerminatingNamespaceReadsItBeforeItWrites(t *testing.T) {
	e := newEnv(t, policy())
	e.srv.SeedNamespace(team, "Terminating")
	e.item("toolservers", team, "vuln")
	n, _ := e.serverVersion(team, "vuln", "1", "alice") // the approvals went with the namespace
	e.srv.Modify("toolserverversions", team, n, func(o kubetest.Object) {
		o["status"] = map[string]any{"state": "Approved", "controller": map[string]any{"stateCode": "Accepted"}}
	})
	e.start()
	e.waitStatus("toolserverversions", team, n, func(m map[string]any) bool { return m["state"] != "Approved" && m["state"] != nil })
	e.quiet()
	firstGet, firstPatch := -1, -1
	for i, r := range e.srv.Requests() {
		if firstGet < 0 && r.Method == "GET" && r.Path == "/api/v1/namespaces/"+team {
			firstGet = i
		}
		if firstPatch < 0 && r.Method == "PATCH" && strings.Contains(r.Path, "/namespaces/"+team+"/") {
			firstPatch = i
		}
	}
	if firstGet < 0 || firstPatch < 0 || firstGet > firstPatch {
		t.Fatalf("the namespace must be read before the first status write: get %d, patch %d", firstGet, firstPatch)
	}
	if got := e.status("toolserverversions", team, n)["state"]; got == "Approved" {
		t.Fatalf("state %v", got)
	}
}

// An unreadable phase after the first good read: evaluations go on, a new stop is written, and Profile holds what was stopped.
func TestAnUnreadablePhaseHoldsAStopInTheStatusPathAndInProfile(t *testing.T) {
	clk := newClock()
	e := newEnv(t, policy(), func(c *Config) { c.Now = clk.Now })
	e.item("toolservers", team, "vuln")
	e.item("toolprofiles", team, "lookup")
	sv, sh := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice")
	e.approve(team, "stop", api.ToolServerVersionKind, sv, "", api.StateRetired, "alice")
	pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{team, sv, sh})
	pvh := ""
	if o, ok := e.srv.Get("toolprofileversions", team, pv); ok {
		pvh = hashOfSpec(o["spec"].(map[string]any))
	}
	e.approve(team, "pok", api.ToolProfileVersionKind, pv, pvh, api.StateApproved, "alice")
	var deny atomic.Bool
	failNamespaceGets(e, team, 500, &deny)
	e.start()
	e.waitStatus("toolserverversions", team, sv, stateIs("Retired"))
	e.quiet()
	deny.Store(true) // the phase can no longer be read
	e.deleteObj(api.RegistryApprovalKind, team, "stop")
	e.quiet()
	holds(t, e, sv, "Retired")
	until(t, "profile answers", func() bool { r, got := e.ctl.Profile(team, "lookup"); return got == Present && r != nil })
	for i := 0; i < 10; i++ {
		if r, _ := e.ctl.Profile(team, "lookup"); r.Served != "" {
			t.Fatalf("Profile served %q over a version the status path holds stopped", r.Served)
		}
	}
	// the kept error is old and nothing valid is kept: Profile makes no request, so the phase is unknown for it and the stop holds
	clk.Add(11 * time.Second)
	for i := 0; i < 3; i++ {
		if r, got := e.ctl.Profile(team, "lookup"); got != Present || r.Served != "" {
			t.Fatalf("Profile with no valid answer: %v %v", got, r)
		}
	}
	// a new stop is still written while the phase cannot be read
	e.approve(team, "stop2", api.ToolProfileVersionKind, pv, "", api.StateRetired, "alice")
	e.waitStatus("toolprofileversions", team, pv, stateIs("Retired"))
}

// The status path and Profile give the same states for the same state of the caches.
func TestTheStatusPathAndProfileAgreeOnTheSameState(t *testing.T) {
	scenes := []struct {
		name  string
		setup func(e *env, sv, pv string)
	}{
		{"approved", func(e *env, sv, pv string) {}},
		{"server retired", func(e *env, sv, pv string) {
			e.approve(team, "stop", api.ToolServerVersionKind, sv, "", api.StateRetired, "alice")
		}},
		{"server lapsed", func(e *env, sv, pv string) { e.deleteObj(api.RegistryApprovalKind, team, "sok") }},
		{"terminating, stop deleted", func(e *env, sv, pv string) {
			e.approve(team, "stop", api.ToolServerVersionKind, sv, "", api.StateRetired, "alice")
			e.waitStatus("toolserverversions", team, sv, stateIs("Retired"))
			e.srv.SeedNamespace(team, "Terminating")
			e.deleteObj(api.RegistryApprovalKind, team, "stop")
		}},
		{"terminating, approvals deleted", func(e *env, sv, pv string) {
			e.srv.SeedNamespace(team, "Terminating")
			e.deleteObj(api.RegistryApprovalKind, team, "sok")
		}},
	}
	for _, sc := range scenes {
		t.Run(sc.name, func(t *testing.T) {
			e := newEnv(t, policy())
			e.item("toolservers", team, "vuln")
			e.item("toolprofiles", team, "lookup")
			sv, sh := e.serverVersion(team, "vuln", "1", "alice")
			e.approve(team, "sok", api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice")
			pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{team, sv, sh})
			o, _ := e.srv.Get("toolprofileversions", team, pv)
			e.approve(team, "pok", api.ToolProfileVersionKind, pv, hashOfSpec(o["spec"].(map[string]any)), api.StateApproved, "alice")
			e.start()
			e.waitStatus("toolprofileversions", team, pv, stateIs("Approved"))
			e.quiet()
			sc.setup(e, sv, pv)
			e.quiet()
			time.Sleep(100 * time.Millisecond)
			e.quiet()
			res, got := e.ctl.Profile(team, "lookup")
			if got != Present || res == nil {
				t.Fatalf("%v %v", got, res)
			}
			st := e.status("toolprofileversions", team, pv)
			if len(res.Versions) != 1 || res.Versions[0].State != st["state"] {
				t.Fatalf("Profile says %v, the status says %v", res.Versions[0].State, st["state"])
			}
			if served, _ := e.status("toolprofiles", team, "lookup")["servedVersion"].(string); res.Served != served {
				t.Fatalf("Profile serves %q, the status %q", res.Served, served)
			}
			if got, want := res.Versions[0].Pins[0].Code, ""; got == want {
				t.Fatalf("a pin has a code")
			}
			// the server version Profile read through the pin is the one the status path wrote
			ss := e.status("toolserverversions", team, sv)["state"]
			if res.Versions[0].Pins[0].OK != (ss == "Approved" || ss == "Deprecated") {
				t.Fatalf("the pin says ok=%v, the server version is %v", res.Versions[0].Pins[0].OK, ss)
			}
		})
	}
}

// The kept answers of Profile are bounded.
func TestTheKeptProfileAnswersAreBounded(t *testing.T) {
	e := newEnv(t, policy())
	profileScene(e)
	e.start()
	e.waitReady()
	until(t, "loaded", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
	for i := 0; i < 5000; i++ {
		e.ctl.Profile(team, fmt.Sprintf("absent-%d", i))
	}
	e.ctl.mu.Lock()
	n := len(e.ctl.memo)
	e.ctl.mu.Unlock()
	if n > 1024 {
		t.Fatalf("%d kept answers after 5000 different names", n)
	}
}

// A callback of OnChange that panics does not take the controller down.
func TestAPanicInAnOnChangeCallbackIsRecoveredAndLoggedOnce(t *testing.T) {
	e := newEnv(t, policy())
	e.ctl.OnChange(func(Key) { panic("boom") })
	server, _, _ := profileScene(e)
	e.start()
	e.waitReady()
	e.quiet()
	e.approve(team, "rs", api.ToolServerVersionKind, server, "", api.StateRetired, "alice")
	e.waitStatus("toolserverversions", team, server, stateIs("Retired"))
	e.quiet()
	if !e.ctl.Ready() {
		t.Fatal("the controller is down")
	}
	if n := strings.Count(e.log.String(), "an OnChange callback panicked"); n < 1 {
		t.Fatalf("%d log lines", n)
	}
	if !strings.Contains(e.log.String(), `"name":"lookup"`) {
		t.Fatal("the line must name the key")
	}
}

// A namespace that is terminating: a version that has lost its approval is reported as NamespaceTerminating, not Lapsed.
func TestATerminatingNamespaceIsNotLapsed(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.srv.SeedNamespace(team, "Terminating")
	e.deleteObj(api.RegistryApprovalKind, team, "ok")
	st := e.waitStatus("toolserverversions", team, n, func(s map[string]any) bool {
		p, _ := s["controller"].(map[string]any)
		return p != nil && p["stateCode"] == registry.CodeNamespaceTerminating
	})
	if st["state"] == "Lapsed" {
		t.Fatalf("a terminating namespace is not Lapsed: %v", st["state"])
	}
	theControllerNeverListsOrWatchesNamespaces(t, e)
}

// The must-never: with the answer of the Namespace read unknown or terminating, no state goes from a stop to a yes. With an answer that says the
// namespace is there, a break-glass deletion of the Retired approval is an authority and the approvals decide.
func TestWithAnUnknownOrTerminatingNamespaceNoStopBecomesAYes(t *testing.T) {
	cases := []struct {
		name  string
		setup func(e *env, deny *atomic.Bool) // runs after the first good read
		want  string                          // the state after the Retired approval is gone
	}{
		{"active", func(e *env, deny *atomic.Bool) {}, "Approved"},
		{"terminating", func(e *env, deny *atomic.Bool) { e.srv.SeedNamespace(team, "Terminating") }, "Retired"},
		{"the read fails", func(e *env, deny *atomic.Bool) { deny.Store(true) }, "Retired"},
		{"not found", func(e *env, deny *atomic.Bool) { e.srv.DeleteNamespaceObject(team) }, "Retired"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clk := newClock()
			e := newEnv(t, policy(), func(cf *Config) { cf.Now = clk.Now })
			e.item("toolservers", team, "vuln")
			n, h := e.serverVersion(team, "vuln", "1", "alice")
			e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
			e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
			var deny atomic.Bool
			failNamespaceGets(e, team, 500, &deny)
			e.start()
			e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
			// the controller has read the approval of the other item, or its deletion would never be seen as a lapse
			e.waitStatus("toolserverversions", team, "other.1", stateIs("Approved"))
			e.quiet()
			c.setup(e, &deny)
			clk.Add(11 * time.Second)
			e.deleteObj(api.RegistryApprovalKind, team, "stop")
			if c.want == "Approved" {
				e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
			}
			e.quiet()
			if got := e.status("toolserverversions", team, n)["state"]; got != c.want {
				t.Fatalf("state %v, want %v", got, c.want)
			}
			if c.want == "Retired" {
				it := e.status("toolservers", team, "vuln")
				if cond(it, "Ready")["status"] == "True" {
					t.Fatalf("a held stop must not serve: %v", it)
				}
				if p := e.status("toolserverversions", team, n)["controller"].(map[string]any); p["stateCode"] != "Retired" {
					t.Fatalf("%v", p)
				}
			}
			theControllerNeverListsOrWatchesNamespaces(t, e)
		})
	}
}

// The list of approvals that is cut for the status is the same for the same input, whatever the order the input comes in and however many
// approvals have the same creation second.
func TestTheCutListOfApprovalsIsTheSameForTheSameInput(t *testing.T) {
	same := time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)
	var all []registry.ApprovalResult
	aobj := map[string]*obj{}
	for i := 0; i < maxStatusApprovals+6; i++ {
		name := fmt.Sprintf("ok-%02d", i)
		all = append(all, registry.ApprovalResult{Name: name, Decision: api.StateApproved, Accepted: true})
		aobj[name] = &obj{Name: name, Created: same}
	}
	all = append(all, registry.ApprovalResult{Name: "dep", Decision: api.StateDeprecated, Accepted: true})
	aobj["dep"] = &obj{Name: "dep", Created: same}
	var want []string
	rnd := rand.New(rand.NewSource(7))
	for i := 0; i < 20; i++ {
		in := append([]registry.ApprovalResult(nil), all...)
		rnd.Shuffle(len(in), func(a, b int) { in[a], in[b] = in[b], in[a] })
		var names []string
		for _, a := range in {
			names = append(names, a.Name)
		}
		got, left := capApprovals(registry.VersionResult{Approvals: in, ApprovalNames: names}, aobj)
		if left != 7 || len(got) != maxStatusApprovals {
			t.Fatalf("%d kept, %d left out", len(got), left)
		}
		if want == nil {
			want = got
			continue
		}
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("the list depends on the order of the input:\n%v\n%v", want, got)
		}
	}
}

// A team profile that pins a server version of the platform namespace, while the platform namespace is being deleted: the profile version does not keep
// running and is not served, in the status and through Profile (ADR 0033 Amendment 6, point 8).
func TestATeamProfileThatPinsAServerOfATerminatingPlatformNamespaceMustStop(t *testing.T) {
	e := newEnv(t, policy())
	e.srv.SeedNamespace(plat, "Terminating")
	e.item("toolservers", plat, "shared")
	e.item("toolprofiles", team, "lookup")
	sv, sh := e.serverVersion(plat, "shared", "1", "alice")
	e.approve(plat, "ok", api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice")
	pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{plat, sv, sh})
	o, _ := e.srv.Get("toolprofileversions", team, pv)
	e.approve(team, "pok", api.ToolProfileVersionKind, pv, hashOfSpec(o["spec"].(map[string]any)), api.StateApproved, "alice")
	e.start()
	e.waitStatus("toolserverversions", plat, sv, stateIs("Draft"))
	e.waitStatus("toolprofileversions", team, pv, func(m map[string]any) bool {
		c, _ := m["controller"].(map[string]any)
		return c != nil && c["stateCode"] != nil && m["state"] != nil
	})
	e.quiet()
	until(t, "loaded", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
	r, _ := e.ctl.Profile(team, "lookup")
	v := r.Versions[0]
	if v.KeepRunning.Allowed || v.NewUse.Allowed || r.Served != "" {
		t.Fatalf("a profile version over a server version that must stop: keep=%v new=%v served=%q (%s)", v.KeepRunning.Allowed, v.NewUse.Allowed, r.Served, v.KeepRunning.Code)
	}
	if v.KeepRunning.Code != "NamespaceTerminating" {
		t.Fatalf("the reason of the server version comes through: %s", v.KeepRunning.Code)
	}
}
