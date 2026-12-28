package registryctl

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// Tests of the inputs for resolution (ADR 0033 Amendment 6, points 5 and 6): Served, Profile, OnChange and the Namespace read.

// clock is the controller's clock in a test.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Now()} }
func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}
func (c *clock) Add(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// nsGets is the GET requests of a Namespace object, and nsOther every other request whose path is the namespaces collection or a watch of it.
func nsGets(e *env) []kubetest.Request {
	var out []kubetest.Request
	for _, r := range e.srv.Requests() {
		if strings.HasPrefix(r.Path, "/api/v1/namespaces/") && strings.Count(strings.Trim(r.Path, "/"), "/") == 3 {
			out = append(out, r)
		}
	}
	return out
}

// theControllerNeverListsOrWatchesNamespaces is a must-never of ADR 0033 Amendment 6: the only request about a Namespace is a GET by name.
func theControllerNeverListsOrWatchesNamespaces(t *testing.T, e *env) {
	t.Helper()
	for _, r := range e.srv.Requests() {
		p := strings.Trim(r.Path, "/")
		isNsPath := strings.HasPrefix(p, "api/v1/namespaces") && (p == "api/v1/namespaces" || strings.Count(p, "/") == 3)
		if !isNsPath {
			continue
		}
		if r.Method != http.MethodGet || p == "api/v1/namespaces" || strings.Contains(r.Query, "watch") || strings.Contains(r.Query, "labelSelector") || strings.Contains(r.Query, "limit") {
			t.Fatalf("a request about the Namespace objects that is not a GET by name: %s %s?%s", r.Method, r.Path, r.Query)
		}
	}
}

func TestServed(t *testing.T) {
	e := newEnv(t, policy())
	for ns, want := range map[string]bool{plat: true, team: true, team2: true, "other": false, "": false} {
		if got := e.ctl.Served(ns); got != want {
			t.Errorf("Served(%q) = %v", ns, got)
		}
	}
}

// ---- Profile ----

// profileScene: a server version approved in team, and a profile version that pins it, approved.
func profileScene(e *env) (server, srvHash, prof string) {
	e.item("toolservers", team, "vuln")
	e.item("toolprofiles", team, "lookup")
	server, srvHash = e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "as", api.ToolServerVersionKind, server, srvHash, api.StateApproved, "alice")
	prof = e.profileVersion(team, "lookup", "1", "alice", [3]string{team, server, srvHash})
	return
}

func TestProfileIsNotLoadedUntilItsNamespaceAndThePlatformNamespaceAreInSync(t *testing.T) {
	e := newEnv(t, policy())
	profileScene(e)
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+plat+"/registryapprovals") && !strings.Contains(r.Query, "watch=true") {
			<-release
		}
		return 0, nil, false
	}
	if res, got := e.ctl.Profile(team, "lookup"); res != nil || got != NotLoaded {
		t.Fatalf("before the first list: %v %v", res, got)
	}
	e.start()
	time.Sleep(300 * time.Millisecond) // team is in sync, the platform namespace is not
	if res, got := e.ctl.Profile(team, "lookup"); res != nil || got != NotLoaded {
		t.Fatalf("the platform namespace is not in sync, a profile of team is NotLoaded and has no result: %v %v", res, got)
	}
	once.Do(func() { close(release) })
	until(t, "the profile is loaded", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
	if res, _ := e.ctl.Profile(team, "lookup"); res == nil || !res.Exists || len(res.Versions) != 1 {
		t.Fatalf("%+v", res)
	}
	if res, got := e.ctl.Profile("not-served", "lookup"); res != nil || got != NotLoaded {
		t.Fatalf("a namespace that is not served: %v %v", res, got)
	}
}

// A namespace whose cache failed (a list or a watch) gives NotLoaded and no result: never an answer from a stale cache.
func TestProfileNeverAnswersFromANamespaceThatIsNotInSync(t *testing.T) {
	for _, bad := range []string{team, plat} {
		t.Run(bad, func(t *testing.T) {
			e := newEnv(t, policy())
			profileScene(e)
			var fail atomic.Bool
			failApprovalLists(e, bad, &fail)
			e.start()
			until(t, "loaded", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
			e.quiet()
			fail.Store(true)
			e.srv.DropWatches("registryapprovals", bad, "http")
			until(t, "reported not in sync", func() bool { s, ok := notInSync(e, bad); return ok && s.Failing })
			for i := 0; i < 20; i++ {
				if res, got := e.ctl.Profile(team, "lookup"); res != nil || got != NotLoaded {
					t.Fatalf("answered from a namespace that is not in sync: %+v %v", res, got)
				}
				time.Sleep(5 * time.Millisecond)
			}
			fail.Store(false)
			until(t, "loaded again", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
		})
	}
	// a watch that cannot start
	e := newEnv(t, policy())
	profileScene(e)
	e.srv.GoneNextWatch("toolprofileversions", team, "http")
	e.start()
	e.waitReady()
	until(t, "loaded after the gone watch", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
}

func TestProfileEvaluatesTheProfileAndItsPinnedServersFromTheCaches(t *testing.T) {
	e := newEnv(t, policy())
	server, _, _ := profileScene(e)
	e.start()
	until(t, "loaded", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
	// the profile version is approved after the server: until then the profile serves nothing
	res, got := e.ctl.Profile(team, "lookup")
	if got != Present || res.Kind != api.ToolProfileKind || !res.Exists || res.Served != "" {
		t.Fatalf("a profile version with no approval serves nothing: %v %+v", got, res)
	}
	pv, h := "lookup.1", ""
	if o, ok := e.srv.Get("toolprofileversions", team, pv); ok {
		h = hashOfSpec(o["spec"].(map[string]any))
	}
	e.approve(team, "ap", api.ToolProfileVersionKind, pv, h, api.StateApproved, "alice")
	until(t, "served", func() bool { r, _ := e.ctl.Profile(team, "lookup"); return r != nil && r.Served == "1" })
	// the pinned server's answer is the server's own, read now: retire it and the profile stops serving, with no wait for the status controller
	e.approve(team, "rs", api.ToolServerVersionKind, server, "", api.StateRetired, "alice")
	until(t, "stopped", func() bool { r, _ := e.ctl.Profile(team, "lookup"); return r != nil && r.Served == "" })
	// an item that is not there is Absent in a namespace that is loaded, with an answer that says it does not exist
	if res, got := e.ctl.Profile(team, "nope"); got != Absent || res == nil || res.Exists {
		t.Fatalf("%v %+v", got, res)
	}
}

// For one state of the caches the same key gives the same answer object, so that one evaluation of a caller sees one answer.
func TestProfileGivesTheSamePointerForOneStateOfTheCaches(t *testing.T) {
	e := newEnv(t, policy())
	profileScene(e)
	e.start()
	e.waitReady()
	e.quiet()
	until(t, "loaded", func() bool { _, got := e.ctl.Profile(team, "lookup"); return got == Present })
	a, _ := e.ctl.Profile(team, "lookup")
	for i := 0; i < 50; i++ {
		if b, _ := e.ctl.Profile(team, "lookup"); b != a {
			t.Fatalf("another pointer for the same state of the caches on call %d", i)
		}
	}
	// a change of any cache is a new state
	e.item("toolprofiles", team, "other")
	until(t, "a new answer after a change", func() bool { b, _ := e.ctl.Profile(team, "lookup"); return b != a })
	// the answer a caller holds is never changed under it
	if a.Name != "lookup" {
		t.Fatal("changed")
	}
}

// ---- OnChange ----

func TestOnChangeCallsOnTheFirstEvaluationAndOnlyWhenTheResultChanges(t *testing.T) {
	e := newEnv(t, policy())
	var mu sync.Mutex
	var calls []Key
	e.ctl.OnChange(func(k Key) { mu.Lock(); calls = append(calls, k); mu.Unlock() })
	get := func() []Key { mu.Lock(); defer mu.Unlock(); return append([]Key(nil), calls...) }
	server, h, _ := profileScene(e)
	e.start()
	e.waitReady()
	e.quiet()
	n1 := len(get())
	if n1 == 0 {
		t.Fatal("the first evaluation of a profile counts as a change")
	}
	for _, k := range get() {
		if k.Kind != api.ToolProfileKind || k.NS != team || k.Name != "lookup" {
			t.Fatalf("only evaluated profiles are reported: %v", k)
		}
	}
	// an evaluation that gives the same result calls nothing: the status of the server is rewritten by a touch, an unrelated item is added
	e.item("toolservers", team, "unrelated")
	e.item("toolprofiles", team, "elsewhere")
	e.quiet()
	for _, k := range get()[n1:] {
		if k.Name == "lookup" {
			t.Fatalf("called for a profile whose result did not change: %v", k)
		}
	}
	// a change that reaches the profile through the server it pins
	n2 := len(get())
	e.approve(team, "rs", api.ToolServerVersionKind, server, "", api.StateRetired, "alice")
	until(t, "called for the profile", func() bool { return len(get()) > n2 })
	last := get()[len(get())-1]
	if last != (Key{team, api.ToolProfileKind, "lookup"}) {
		t.Fatalf("%v", last)
	}
	_ = h
	// and not again for the same result
	n3 := len(get())
	e.quiet()
	e.item("toolservers", team, "unrelated2")
	e.quiet()
	if len(get()) != n3 {
		t.Fatalf("called again with no change: %v", get()[n3:])
	}
}

// ---- the Namespace read ----

// lapsedScene: a version that was approved, whose approval then went away. It is Lapsed, and the decision then needs the phase of the namespace.
func lapsedScene(e *env) (name string) {
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	return n
}

func TestTheControllerAsksNoNamespaceWhenNoDecisionNeedsIt(t *testing.T) {
	e := newEnv(t, policy())
	n := lapsedScene(e)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	if g := nsGets(e); len(g) != 0 {
		t.Fatalf("a namespace was read with nothing to decide: %v", g)
	}
	theControllerNeverListsOrWatchesNamespaces(t, e)
}

// Many evaluations that need the phase read it once in 10 seconds, with the clock of the controller.
func TestTheNamespaceIsReadAtMostOnceInTenSecondsForEachNamespace(t *testing.T) {
	clk := newClock()
	e := newEnv(t, policy(), func(c *Config) { c.Now = clk.Now })
	n := lapsedScene(e)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.deleteObj(api.RegistryApprovalKind, team, "ok")
	e.waitStatus("toolserverversions", team, n, stateIs("Lapsed"))
	if g := nsGets(e); len(g) != 1 || g[0].Path != "/api/v1/namespaces/"+team {
		t.Fatalf("one GET of the namespace by name: %v", g)
	}
	const evaluations = 25
	for i := 0; i < evaluations; i++ {
		e.serverVersion(team, "vuln", fmt.Sprintf("%d", i+2), "alice") // each one evaluates the item again, and the lapsed version still needs the phase
		e.quiet()
	}
	if g := nsGets(e); len(g) != 1 {
		t.Fatalf("%d GETs for %d evaluations inside 10 seconds, want 1", len(g), evaluations)
	}
	t.Logf("measured: %d evaluations that needed the phase, %d request(s) for the Namespace object", evaluations+1, len(nsGets(e)))
	clk.Add(11 * time.Second)
	e.serverVersion(team, "vuln", "99", "alice")
	e.quiet()
	if g := nsGets(e); len(g) != 2 {
		t.Fatalf("after 10 seconds the phase is read again: %d GETs", len(g))
	}
	// the other namespace has its own bound
	theControllerNeverListsOrWatchesNamespaces(t, e)
	if g := nsGets(e); g[0].Path != g[1].Path {
		t.Fatalf("only the namespace that needed it is read: %v", g)
	}
}

// A namespace that is terminating: a Lapsed version is reported as NamespaceTerminating, not Lapsed.
func TestATerminatingNamespaceIsNotLapsed(t *testing.T) {
	e := newEnv(t, policy())
	e.srv.SeedNamespace(team, "Terminating")
	n := lapsedScene(e)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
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
		setup func(e *env)
		want  string // the state after the Retired approval is gone
	}{
		{"active", func(e *env) {}, "Approved"},
		{"terminating", func(e *env) { e.srv.SeedNamespace(team, "Terminating") }, "Retired"},
		{"the read fails", func(e *env) {
			e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
				if r.Method == "GET" && r.Path == "/api/v1/namespaces/"+team {
					return 500, map[string]any{"kind": "Status", "code": 500, "reason": "InternalError"}, true
				}
				return 0, nil, false
			}
		}, "Retired"},
		{"forbidden", func(e *env) {
			e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
				if r.Method == "GET" && r.Path == "/api/v1/namespaces/"+team {
					return 403, map[string]any{"kind": "Status", "code": 403, "reason": "Forbidden"}, true
				}
				return 0, nil, false
			}
		}, "Retired"},
		{"not found", func(e *env) { e.srv.DeleteNamespaceObject(team) }, "Retired"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newEnv(t, policy())
			e.item("toolservers", team, "vuln")
			n, h := e.serverVersion(team, "vuln", "1", "alice")
			e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
			e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
			c.setup(e) // before the start: the first evaluation sees a Retired version, which asks nothing about the namespace
			e.start()
			e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
			if g := len(nsGets(e)); g != 0 {
				t.Fatalf("a version that is retired needs no phase, but the namespace was read %d times", g)
			}
			e.deleteObj(api.RegistryApprovalKind, team, "stop")
			until(t, "evaluated again", func() bool {
				st := e.status("toolserverversions", team, n)
				return st != nil && (c.want == "Approved" && st["state"] == "Approved" || c.want == "Retired" && len(e.srv.Matching("PATCH", "")) > 0)
			})
			e.quiet()
			if got := e.status("toolserverversions", team, n)["state"]; got != c.want {
				t.Fatalf("state %v, want %v", got, c.want)
			}
			if c.want == "Retired" {
				// the item does not serve it, and the hold says why
				it := e.status("toolservers", team, "vuln")
				if cond(it, "Ready")["status"] == "True" {
					t.Fatalf("a held stop must not serve: %v", it)
				}
				if p := e.status("toolserverversions", team, n)["controller"].(map[string]any); p["stateCode"] != "Retired" {
					t.Fatalf("%v", p)
				}
			}
			theControllerNeverListsOrWatchesNamespaces(t, e)
			if g := len(nsGets(e)); g > 2 {
				t.Fatalf("%d reads of the Namespace in a few evaluations", g)
			}
		})
	}
}

// A held stop is not remembered across a restart (the memory is of this run only), and a status value is never read back as the memory.
func TestTheStopMemoryIsNotReadFromAStatus(t *testing.T) {
	e := newEnv(t, policy())
	e.srv.SeedNamespace(team, "Terminating")
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	// the object already carries a status that says Retired, from an earlier run
	e.srv.Modify("toolserverversions", team, n, func(o kubetest.Object) {
		o["status"] = map[string]any{"state": "Retired", "controller": map[string]any{"stateCode": "Retired"}}
	})
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
}
