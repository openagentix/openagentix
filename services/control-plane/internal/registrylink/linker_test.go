package registrylink_test

import (
	"context"
	"encoding/json"
	"math/rand"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

const (
	team     = "team-a"
	platform = "platform"
	prof     = "lookup"
)

// fakeReg is the status controller: one profile item, in one served namespace.
type fakeReg struct {
	mu       sync.Mutex
	ready    bool
	item     *registry.ItemResult
	plat     *registry.ItemResult // the item of the platform namespace (what a string toolProfile names)
	asked    []string             // every "namespace/name" that Profile was asked for
	copies   int                  // how many distinct pointers Profile handed out
	gone     bool
	term     bool
	termErr  error
	termSeen int
	hooks    []func(registryctl.Key)
}

func (f *fakeReg) Ready() bool           { return f.ready }
func (f *fakeReg) Served(ns string) bool { return ns == team || ns == platform }
func (f *fakeReg) Profile(ns, name string) (*registry.ItemResult, registryctl.Presence) {
	f.asked = append(f.asked, ns+"/"+name)
	if ns == platform && name == prof && f.plat != nil {
		return f.plat, registryctl.Present
	}
	if ns != team || name != prof || f.item == nil {
		return nil, registryctl.NotLoaded
	}
	return f.item, registryctl.Present
}
func (f *fakeReg) Lookup(ns, kind, name string) registryctl.Presence {
	if f.gone {
		return registryctl.Absent
	}
	return registryctl.Present
}
func (f *fakeReg) Terminating(_ context.Context, ns string) (bool, error) {
	f.termSeen++
	return f.term, f.termErr
}
func (f *fakeReg) OnChange(h func(registryctl.Key)) { f.hooks = append(f.hooks, h) }

// fakeGW is the gateway controller.
type fakeGW struct {
	ready bool
	gws   map[string]registrylink.GatewayFact
	need  map[string]string
	may   map[string]string
	known []bool
	// setCalls is the number of calls of SetMayNeed, lastMarks the size of the set of the last one; needCalls and releaseCalls count the other calls.
	setCalls, lastMarks, needCalls, releaseCalls int
}

func newGW() *fakeGW {
	return &fakeGW{ready: true, gws: map[string]registrylink.GatewayFact{}, need: map[string]string{}, may: map[string]string{}}
}
func (g *fakeGW) Ready() bool { return g.ready }
func (g *fakeGW) Name(ns, profile, version string) string {
	return "tp-" + profile + "-" + ns + "-" + version
}
func (g *fakeGW) Gateway(name string) (registrylink.GatewayFact, bool) {
	f, ok := g.gws[name]
	return f, ok
}
func (g *fakeGW) Need(def, ns, profile, version string) {
	g.needCalls++
	g.need[def] = ns + "/" + profile + "/" + version
	delete(g.may, def)
}
func (g *fakeGW) Release(def string) {
	g.releaseCalls++
	delete(g.need, def)
	delete(g.may, def)
}
func (g *fakeGW) SetMayNeed(def string, marks []registrylink.Mark) {
	g.setCalls++
	var parts []string
	for _, m := range marks {
		parts = append(parts, m.Namespace+"/"+m.Profile)
	}
	g.lastMarks = len(marks)
	if len(parts) == 0 {
		delete(g.may, def)
		return
	}
	g.may[def] = strings.Join(parts, ",") // a replacement, never an addition
}
func (g *fakeGW) NeedsKnown(k bool) { g.known = append(g.known, k) }

func (g *fakeGW) add(version, hash string, ready bool) string {
	n := g.Name(team, prof, version)
	g.gws[n] = registrylink.GatewayFact{Namespace: team, Profile: prof, Version: version, Hash: hash, Ready: ready, Tools: []string{"ts-osv-0_query", "ts-osv-0_get"}}
	return n
}

func ver(version, state string) registry.VersionResult {
	ok := state == api.StateApproved || state == api.StateDeprecated
	v := registry.VersionResult{Kind: api.ToolProfileVersionKind, Name: api.VersionObjectName(prof, version), Item: prof, Version: version,
		Hash: "h-" + version, State: state, Accepted: true, Created: time.Unix(1_700_000_000+int64(len(version)), 0)}
	v.NewUse = registry.Decision{Allowed: state == api.StateApproved}
	v.KeepRunning = registry.Decision{Allowed: state != api.StateRetired}
	if state == api.StateRetired {
		v.KeepRunning.Code, v.KeepRunning.Message = registry.CodeToolRetired, "retired"
	}
	if state == api.StateDraft {
		v.NewUse = registry.Decision{Code: registry.CodeAwaitingApproval, Message: "waits for an approval"}
	}
	if state == api.StateDeprecated {
		v.NewUse = registry.Decision{Code: registry.CodeDeprecated, Message: "deprecated"}
	}
	_ = ok
	return v
}

func item(served string, vs ...registry.VersionResult) *registry.ItemResult {
	it := &registry.ItemResult{Kind: api.ToolProfileKind, Name: prof, Exists: true, Versions: vs, Code: registry.CodeReady}
	if served != "" {
		it.Served, it.ServedObject = served, api.VersionObjectName(prof, served)
	}
	return it
}

func def(ref *api.ToolProfileRef, applied *api.ToolProfileRef) *api.AgentDefinition {
	d := &api.AgentDefinition{}
	d.Metadata.Name, d.Metadata.Namespace = "a1", "agents"
	d.Spec.ToolProfileRef = ref
	if applied != nil {
		b, _ := json.Marshal(api.Spec{ToolProfileRef: applied})
		d.Status.Controller.AppliedSpec = string(b)
	}
	return d
}

func ref(version string) *api.ToolProfileRef {
	return &api.ToolProfileRef{Namespace: team, Name: prof, Version: version}
}

func mk(t *testing.T, it *registry.ItemResult) (*registrylink.Linker, *fakeReg, *fakeGW) {
	t.Helper()
	r := &fakeReg{ready: true, item: it}
	g := newGW()
	l := registrylink.New(registrylink.Config{Reg: r, Gateways: g, Platform: platform, Served: []string{platform, team}, Allow: []string{"*"}})
	return l, r, g
}

// A new agent gets the served version, and the linker asks for its gateway.
func TestNewAgentGetsTheServedVersion(t *testing.T) {
	l, _, g := mk(t, item("1", ver("1", api.StateApproved)))
	name := g.add("1", "h-1", true)
	d := l.Resolve(context.Background(), def(ref(""), nil), registrylink.RunningLink{})
	if d.Kind != registrylink.KindUse || d.Gateway != name || len(d.Tools) != 2 {
		t.Fatalf("%+v", d)
	}
	if g.need["agents/a1"] != team+"/"+prof+"/1" {
		t.Fatalf("need: %v", g.need)
	}
}

// A version that is approved and whose gateway is not ready: a new agent waits (nothing is written), and the need is recorded so that the gateway is made.
func TestNewAgentWaitsForTheGateway(t *testing.T) {
	l, _, g := mk(t, item("1", ver("1", api.StateApproved)))
	g.add("1", "h-1", false)
	d := l.Resolve(context.Background(), def(ref(""), nil), registrylink.RunningLink{})
	if d.Kind != registrylink.KindGatewayWait || d.Gateway != "" || d.Running {
		t.Fatalf("%+v", d)
	}
	if g.need["agents/a1"] == "" {
		t.Fatal("the need of the gateway must be recorded, or the gateway is never made")
	}
}

// A draft only: a new agent waits for an approval and asks for no gateway.
func TestNewAgentAwaitsApproval(t *testing.T) {
	l, _, g := mk(t, item("", ver("1", api.StateDraft)))
	d := l.Resolve(context.Background(), def(ref(""), nil), registrylink.RunningLink{})
	if d.Kind != registrylink.KindAwait || len(g.need) != 0 {
		t.Fatalf("%+v need=%v", d, g.need)
	}
}

// Unknown is never a yes and never a stop: the registry not in sync, a gateway controller not in sync, a profile that is not loaded.
func TestUnknownNeverYesNeverStop(t *testing.T) {
	ctx := context.Background()
	for name, mod := range map[string]func(*fakeReg, *fakeGW){
		"registry not ready": func(r *fakeReg, _ *fakeGW) { r.ready = false },
		"gateways not ready": func(_ *fakeReg, g *fakeGW) { g.ready = false },
		"profile not loaded": func(r *fakeReg, _ *fakeGW) { r.item = nil },
	} {
		t.Run(name, func(t *testing.T) {
			l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
			gw := g.add("1", "h-1", true)
			mod(r, g)
			// a new agent: not a yes
			if d := l.Resolve(ctx, def(ref(""), nil), registrylink.RunningLink{}); d.Kind != registrylink.KindUnknown {
				t.Fatalf("new: %+v", d)
			}
			// one that runs: not a stop either
			if d := l.Resolve(ctx, def(ref(""), ref("")), registrylink.RunningLink{Gateway: gw, Found: true}); d.Kind != registrylink.KindUnknown {
				t.Fatalf("running: %+v", d)
			}
		})
	}
}

// A running agent whose version is retired stops; nothing hands the version back, on either path.
func TestRetiredStopsAndIsNeverHandedBack(t *testing.T) {
	ctx := context.Background()
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	gw := g.add("1", "h-1", true)
	run := registrylink.RunningLink{Gateway: gw, Found: true}
	if d := l.Resolve(ctx, def(ref("1"), ref("1")), run); d.Kind != registrylink.KindUse {
		t.Fatalf("before: %+v", d)
	}
	r.item = item("", ver("1", api.StateRetired))
	d := l.Resolve(ctx, def(ref("1"), ref("1")), run)
	if d.Kind != registrylink.KindStop || d.Res.Code != registry.CodeToolRetired || d.Gateway != "" || len(d.Tools) != 0 {
		t.Fatalf("after: %+v", d)
	}
	// the same agent after its tools were removed has no link any more: it is a new agent now, and gets the same refusal (it is not handed the version)
	d = l.Resolve(ctx, def(ref("1"), ref("1")), registrylink.RunningLink{})
	if d.Kind != registrylink.KindRefuse || d.Gateway != "" || len(d.Tools) != 0 {
		t.Fatalf("restart: %+v", d)
	}
	// the gateway of the retired version still exists for a moment: a forged link to it gives nothing either
	d = l.Resolve(ctx, def(ref("1"), ref("1")), run)
	if d.Kind != registrylink.KindStop {
		t.Fatalf("forged: %+v", d)
	}
}

// The gateway of a retired version is removed by the gateway controller at once, so the agent's link names a gateway that is not in any cache. The agent is still
// the one that ran that version: the link's name is the derived name of a version of the profile the applied reference names, and only of that one. It must stop
// (ToolRetired), not wait as a new agent would.
func TestRetiredVersionWhoseGatewayIsAlreadyGoneStillStops(t *testing.T) {
	ctx := context.Background()
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	gw := g.add("1", "h-1", true)
	run := registrylink.RunningLink{Gateway: gw, Found: true}
	r.item = item("", ver("1", api.StateRetired))
	delete(g.gws, gw) // the gateway controller removed it
	d := l.Resolve(ctx, def(ref("1"), ref("1")), run)
	if d.Kind != registrylink.KindStop || d.Res.Code != registry.CodeToolRetired || d.Gateway != "" || len(d.Tools) != 0 {
		t.Fatalf("gateway gone: %+v", d)
	}
	// a link name that is the derived name of no version of the profile proves nothing: the agent is new, and a new agent is not handed a retired version
	d = l.Resolve(ctx, def(ref("1"), ref("1")), registrylink.RunningLink{Gateway: "tp-lookup-other", Found: true})
	if d.Kind != registrylink.KindRefuse {
		t.Fatalf("a name that is no version's: %+v", d)
	}
	// and a name that is a version's of ANOTHER profile than the applied reference names is no proof either
	other := &api.ToolProfileRef{Namespace: team, Name: "other"}
	d = l.Resolve(ctx, def(ref("1"), other), run)
	if d.Kind != registrylink.KindRefuse {
		t.Fatalf("another profile's name: %+v", d)
	}
}

// After a restart a version that only an agent's need kept has no gateway in the cache for a moment. An agent that keeps it while a change waits must not be
// handed the name of a gateway that is not there (a template with that name and no tools makes the agent look new on the next pass). It is a hold that
// writes nothing, and the need is registered so that the gateway is made again (ADR 0033 Amendment 10, point 12).
func TestAKeepWhoseGatewayIsNotThereIsAHoldAndRegistersTheNeed(t *testing.T) {
	l, _, g := mk(t, item("2", ver("1", api.StateApproved), ver("2", api.StateApproved), ver("3", api.StateDraft)))
	g.add("2", "h-2", true)
	run := g.Name(team, prof, "1")
	d := l.Resolve(context.Background(), def(ref("3"), ref("1")), registrylink.RunningLink{Gateway: run, Found: true})
	if d.Kind != registrylink.KindGatewayWait || !d.Running || len(d.Tools) != 0 {
		t.Fatalf("want a hold of a running agent, got %+v", d)
	}
	if g.need["agents/a1"] != team+"/"+prof+"/1" {
		t.Fatalf("the need of version 1 must be registered so that its gateway is made again, have %q", g.need["agents/a1"])
	}
	// the gateway is back and ready: the agent continues on the SAME version, with its tools
	g.add("1", "h-1", true)
	d = l.Resolve(context.Background(), def(ref("3"), ref("1")), registrylink.RunningLink{Gateway: run, Found: true})
	if d.Kind != registrylink.KindKeepPrevious || d.Gateway != run || len(d.Tools) == 0 {
		t.Fatalf("after the gateway is back: %+v", d)
	}
	// a gateway that is there and not ready is the same hold
	g.gws[run] = registrylink.GatewayFact{Namespace: team, Profile: prof, Version: "1", Hash: "h-1", Ready: false}
	if d = l.Resolve(context.Background(), def(ref("3"), ref("1")), registrylink.RunningLink{Gateway: run, Found: true}); d.Kind != registrylink.KindGatewayWait {
		t.Fatalf("not ready: %+v", d)
	}
}

// The applied reference is a claim that a status writer could change. When it names a version that could still be running (it may keep running) and the
// running gateway is another version's, the gateway wins: the reference counts as changed, and gets what a new agent with it gets (here: it waits).
func TestAnAppliedVersionThatTheRunningGatewayContradictsIsAChange(t *testing.T) {
	l, _, g := mk(t, item("2", ver("1", api.StateApproved), ver("2", api.StateApproved), ver("3", api.StateDraft)))
	run := g.add("1", "h-1", true)
	g.add("2", "h-2", true)
	d := l.Resolve(context.Background(), def(ref("3"), ref("3")), registrylink.RunningLink{Gateway: run, Found: true})
	if d.Kind == registrylink.KindUse || d.Kind != registrylink.KindKeepPrevious || d.Gateway != run || d.Res.Code == registry.CodeAccepted {
		t.Fatalf("a forged applied version 3 over a running version 1: %+v", d)
	}
}

// A pinned agent that runs a version that must stop gets a stop: the decision logic never moves it to another version. So the applied reference never names a
// stopped version while the running gateway is another version's, except when the reference is forged or stale, and then the gateway wins.
func TestAPinnedAgentOnAStoppedVersionStops(t *testing.T) {
	l, _, g := mk(t, item("3", ver("2", api.StateRetired), ver("3", api.StateDeprecated)))
	run := g.add("2", "h-2", true)
	d := l.Resolve(context.Background(), def(ref("2"), ref("2")), registrylink.RunningLink{Gateway: run, Found: true})
	if d.Kind != registrylink.KindStop {
		t.Fatalf("a pinned agent on a retired version must stop: %+v", d)
	}
}

// An applied reference that names a stopped version cannot be the one that runs when the running gateway is another version's: the gateway wins, the reference
// counts as changed, and the agent keeps what it ran while it waits. It is never answered as an unchanged agent (status never says current for a version that is
// not the applied one).
func TestAnAppliedStoppedVersionThatTheRunningGatewayContradictsIsAChange(t *testing.T) {
	l, _, g := mk(t, item("3", ver("2", api.StateRetired), ver("3", api.StateDeprecated)))
	run := g.add("3", "h-3", true)
	d := l.Resolve(context.Background(), def(ref("2"), ref("2")), registrylink.RunningLink{Gateway: run, Found: true})
	if d.Kind != registrylink.KindKeepPrevious || d.Res.Code != registry.CodePreviousGenerationRunning || d.Gateway != run {
		t.Fatalf("the running gateway must win over a stopped applied version: %+v", d)
	}
}

// A running version whose version object is gone is a stop (decision M2): the input that says so must be wired.
func TestARunningVersionWhoseObjectIsGoneStops(t *testing.T) {
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	run := g.add("1", "h-1", true)
	r.gone = true
	d := l.Resolve(context.Background(), def(ref("1"), ref("1")), registrylink.RunningLink{Gateway: run, Found: true})
	if d.Kind != registrylink.KindStop {
		t.Fatalf("a gone running version must stop: %+v", d)
	}
}

// Unknown is never a no: a definition whose answer is Unknown may need its profile's gateways, and says so to the gateway controller (restart rule). A definite
// answer takes the mark away.
func TestAnUnknownAnswerMarksTheProfileAsMaybeNeeded(t *testing.T) {
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	gw := g.add("1", "h-1", true)
	r.ready = false
	d := l.Resolve(context.Background(), def(ref("1"), ref("1")), registrylink.RunningLink{Gateway: gw, Found: true})
	if d.Kind != registrylink.KindUnknown || g.may["agents/a1"] != team+"/"+prof {
		t.Fatalf("unknown must mark the profile: %+v may=%v", d, g.may)
	}
	r.ready = true
	if d = l.Resolve(context.Background(), def(ref("1"), ref("1")), registrylink.RunningLink{Gateway: gw, Found: true}); d.Kind != registrylink.KindUse {
		t.Fatalf("%+v", d)
	}
	if len(g.may) != 0 {
		t.Fatalf("a definite answer takes the mark away: %v", g.may)
	}
}

// The same when the registry is ready but the profile is not in the cache (the decision logic says Unknown).
func TestAnUnknownDecisionMarksTheProfileAsMaybeNeeded(t *testing.T) {
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	gw := g.add("1", "h-1", true)
	r.item = nil
	d := l.Resolve(context.Background(), def(ref("1"), ref("1")), registrylink.RunningLink{Gateway: gw, Found: true})
	if d.Kind != registrylink.KindUnknown || g.may["agents/a1"] != team+"/"+prof {
		t.Fatalf("unknown must mark the profile: %+v may=%v", d, g.may)
	}
}

// NeedsKnown is passed on to the gateway controller as the core says it.
func TestNeedsKnownIsPassedOn(t *testing.T) {
	l, _, g := mk(t, item("1", ver("1", api.StateApproved)))
	l.NeedsKnown(true)
	l.NeedsKnown(false)
	if len(g.known) != 2 || !g.known[0] || g.known[1] {
		t.Fatalf("%v", g.known)
	}
}

// A deprecated version: an agent that runs it keeps it (a fallback is a use), and a new reference to it is refused.
func TestDeprecatedFallbackIsUse(t *testing.T) {
	ctx := context.Background()
	l, r, g := mk(t, item("2", ver("2", api.StateDeprecated), ver("1", api.StateRetired)))
	gw1 := g.add("1", "h-1", true)
	g.add("2", "h-2", true)
	// the agent ran version 1, which is retired now: it is moved to the deprecated version 2, which counts. That is a Use, and it is not current.
	d := l.Resolve(ctx, def(ref(""), ref("")), registrylink.RunningLink{Gateway: gw1, Found: true})
	if d.Kind != registrylink.KindUse || d.Res.Version != "2" || d.Res.Current {
		t.Fatalf("fallback: %+v", d)
	}
	// a new agent that names the deprecated version is refused
	r.item = item("2", ver("2", api.StateDeprecated))
	if d := l.Resolve(ctx, def(ref("2"), nil), registrylink.RunningLink{}); d.Kind != registrylink.KindRefuse || d.Res.Code != registry.CodeDeprecated {
		t.Fatalf("new: %+v", d)
	}
	// an agent that runs it keeps it
	gw2 := g.Name(team, prof, "2")
	if d := l.Resolve(ctx, def(ref("2"), ref("2")), registrylink.RunningLink{Gateway: gw2, Found: true}); d.Kind != registrylink.KindKeep && d.Kind != registrylink.KindUse || d.Gateway != gw2 {
		t.Fatalf("keep: %+v", d)
	}
}

// A changed reference to a version that is not approved keeps the previous generation; it never gets more than a new agent would.
func TestChangedReferenceToADraftKeepsThePrevious(t *testing.T) {
	ctx := context.Background()
	l, _, g := mk(t, item("1", ver("2", api.StateDraft), ver("1", api.StateApproved)))
	gw := g.add("1", "h-1", true)
	d := l.Resolve(ctx, def(ref("2"), ref("1")), registrylink.RunningLink{Gateway: gw, Found: true})
	if d.Kind != registrylink.KindKeepPrevious || d.Gateway != gw {
		t.Fatalf("%+v", d)
	}
}

// The running link comes from the objects the controller made. A link that names a gateway of another profile (a forged or stale template), or one with no
// gateway of its own, proves nothing: the agent is treated as new.
func TestForgedLinkProvesNothing(t *testing.T) {
	ctx := context.Background()
	l, _, g := mk(t, item("1", ver("2", api.StateDraft), ver("1", api.StateApproved)))
	g.add("1", "h-1", true)
	g.gws["other"] = registrylink.GatewayFact{Namespace: "team-b", Profile: "secret", Version: "9", Hash: "x", Ready: true, Tools: []string{"t"}}
	for name, link := range map[string]registrylink.RunningLink{
		"other profile": {Gateway: "other", Found: true},
		"no gateway":    {Gateway: "nothing-by-that-name", Found: true},
		"not found":     {Found: false},
	} {
		// the applied spec says version 1 ran; the link does not back it up, so a change to the draft version 2 is a new agent's request: it waits
		d := l.Resolve(ctx, def(ref("2"), ref("1")), link)
		if d.Kind != registrylink.KindAwait || d.Running {
			t.Errorf("%s: %+v", name, d)
		}
	}
}

// One copy of the item is passed when the applied reference and the new one name the same profile (the two inputs of the decision cannot disagree).
func TestOneCopyPassedWhenSameItem(t *testing.T) {
	ctx := context.Background()
	l, r, g := mk(t, item("2", ver("2", api.StateApproved), ver("1", api.StateRetired)))
	gw := g.add("1", "h-1", true)
	g.add("2", "h-2", true)
	calls := 0
	spy := &spyReg{fakeReg: r, onProfile: func() { calls++ }}
	l2 := registrylink.New(registrylink.Config{Reg: spy, Gateways: g, Platform: platform, Served: []string{platform, team}, Allow: []string{"*"}})
	_ = l
	d := l2.Resolve(ctx, def(ref(""), ref("")), registrylink.RunningLink{Gateway: gw, Found: true})
	if d.Kind != registrylink.KindUse || d.Res.Version != "2" {
		t.Fatalf("%+v", d)
	}
	if calls != 1 {
		t.Fatalf("the profile item was read %d times: the same item is one copy, read once", calls)
	}
}

type spyReg struct {
	*fakeReg
	onProfile func()
}

func (s *spyReg) Profile(ns, name string) (*registry.ItemResult, registryctl.Presence) {
	s.onProfile()
	return s.fakeReg.Profile(ns, name)
}

// A change from a stop to a yes reads the namespace phase first: a namespace that is being deleted, or one whose phase cannot be read, keeps the stop.
func TestTerminatingBlocksReturn(t *testing.T) {
	ctx := context.Background()
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	gw := g.add("1", "h-1", true)
	run := registrylink.RunningLink{Gateway: gw, Found: true}
	r.item = item("", ver("1", api.StateRetired))
	if d := l.Resolve(ctx, def(ref("1"), ref("1")), run); d.Kind != registrylink.KindStop {
		t.Fatalf("stop: %+v", d)
	}
	// the version comes back (a deleted approval, a re-created object) while its namespace is terminating
	r.item = item("1", ver("1", api.StateApproved))
	r.term = true
	if d := l.Resolve(ctx, def(ref("1"), ref("1")), run); d.Kind != registrylink.KindUnknown {
		t.Fatalf("terminating: %+v", d)
	}
	r.term, r.termErr = false, context.DeadlineExceeded
	if d := l.Resolve(ctx, def(ref("1"), ref("1")), run); d.Kind != registrylink.KindUnknown {
		t.Fatalf("phase unreadable: %+v", d)
	}
	r.termErr = nil
	if d := l.Resolve(ctx, def(ref("1"), ref("1")), run); d.Kind != registrylink.KindUse {
		t.Fatalf("free: %+v", d)
	}
}

// A registry event wakes the definitions that use the item, and only those.
func TestEventWakesOnlyTheDefinitionsOfTheItem(t *testing.T) {
	ctx := context.Background()
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	g.add("1", "h-1", true)
	var woke [][]string
	l.SetWake(func(d []string) { woke = append(woke, d) })
	a := def(ref(""), nil)
	b := def(&api.ToolProfileRef{Namespace: team, Name: "other"}, nil)
	b.Metadata.Name = "b1"
	l.Resolve(ctx, a, registrylink.RunningLink{})
	l.Resolve(ctx, b, registrylink.RunningLink{})
	for _, h := range r.hooks {
		h(registryctl.Key{NS: team, Kind: api.ToolProfileKind, Name: prof})
	}
	if len(woke) != 1 || len(woke[0]) != 1 || woke[0][0] != "agents/a1" {
		t.Fatalf("woke %v", woke)
	}
	l.Forget("agents/a1")
	woke = nil
	for _, h := range r.hooks {
		h(registryctl.Key{NS: team, Kind: api.ToolProfileKind, Name: prof})
	}
	if len(woke) != 0 {
		t.Fatalf("a forgotten definition is not woken: %v", woke)
	}
}

// ---- the property: a changed reference never gets more than a new agent with the same reference ----

// oracle is written apart from the linker and from registry.Resolve: it reads the version states directly. For a NEW agent that names a version (or the
// served one) it says what the agent may be given: the version, or nothing.
func oracleNew(it *registry.ItemResult, want string) (version string, ok bool) {
	pick := func(v *registry.VersionResult) (string, bool) {
		return v.Version, v.State == api.StateApproved && v.Accepted && v.KeepRunning.Allowed
	}
	if want != "" {
		for i := range it.Versions {
			if it.Versions[i].Version == want {
				return pick(&it.Versions[i])
			}
		}
		return "", false
	}
	if it.ServedObject == "" {
		return "", false
	}
	v := it.Version(it.ServedObject)
	if v == nil {
		return "", false
	}
	return pick(v)
}

// The link (the gateway the running template names), the applied reference and the presence of the gateways in the cache vary independently, as they can
// after a restart, a hand deletion or a forged status. Whatever the linker hands out is what a new agent with the reference gets, or the version that the
// LINK names (never the version the applied reference claims), and always with a gateway that is in the cache, ready, with tools.
func TestLinkerNeverMoreThanNew(t *testing.T) {
	ctx := context.Background()
	states := []string{api.StateApproved, api.StateDraft, api.StateDeprecated, api.StateLapsed, api.StateRetired}
	rnd := rand.New(rand.NewSource(7))
	pick := func(n int) string { return string(rune('0' + 1 + rnd.Intn(n))) }
	for i := 0; i < 6000; i++ {
		// two or three versions in random states, a random served one among those that are approved
		n := 2 + rnd.Intn(2)
		var vs []registry.VersionResult
		served := ""
		for j := n; j >= 1; j-- {
			v := ver(string(rune('0'+j)), states[rnd.Intn(len(states))])
			if v.State == api.StateApproved && served == "" {
				served = v.Version
			}
			vs = append(vs, v)
		}
		it := item(served, vs...)
		l, _, g := mk(t, it)
		names := map[string]string{} // gateway name -> version
		for _, v := range vs {
			names[g.Name(team, prof, v.Version)] = v.Version
			if rnd.Intn(5) != 0 { // a gateway may be absent from the cache
				g.add(v.Version, v.Hash, rnd.Intn(8) != 0)
			}
		}
		// the version the link names: a version that is a draft now was never running (or is lapsed), so it is not what an agent runs
		linkV := pick(n)
		if it.Version(api.VersionObjectName(prof, linkV)).State == api.StateDraft {
			continue
		}
		appliedRef := []string{"", pick(n)}[rnd.Intn(2)] // independent of the link: the applied spec is a claim
		target := []string{"", pick(n)}[rnd.Intn(2)]
		running := registrylink.RunningLink{Gateway: g.Name(team, prof, linkV), Found: rnd.Intn(5) != 0}
		d := l.Resolve(ctx, def(ref(target), ref(appliedRef)), running)
		wantV, wantOK := oracleNew(it, target)
		switch d.Kind {
		case registrylink.KindUse, registrylink.KindKeep, registrylink.KindKeepPrevious:
			got, known := names[d.Gateway]
			if !known {
				t.Fatalf("case %d: handed the gateway %q that is no version's", i, d.Gateway)
			}
			if gf, ok := g.gws[d.Gateway]; !ok || !gf.Ready || len(d.Tools) == 0 {
				t.Fatalf("case %d: handed %s (%v) without a ready gateway with tools: %+v (in cache %v)", i, got, d.Kind, d, ok)
			}
			for _, v := range vs {
				if v.Version == got && (v.State == api.StateRetired || v.State == api.StateDraft) {
					t.Fatalf("case %d: handed %s version %s (link %s, applied %q, target %q, found %v)", i, v.State, got, linkV, appliedRef, target, running.Found)
				}
			}
			isNew := wantOK && got == wantV
			keeps := running.Found && got == linkV
			// the designed fallback: what runs had to stop (retired), and the agent moves to a deprecated version, which counts (TestDeprecatedFallbackIsUse)
			fallback := running.Found && d.Kind == registrylink.KindUse && d.Res.Code == registry.CodeDeprecated &&
				it.Version(api.VersionObjectName(prof, linkV)).State == api.StateRetired && it.Version(api.VersionObjectName(prof, got)).State == api.StateDeprecated
			if !isNew && !keeps && !fallback {
				t.Fatalf("case %d: got %s (%v): not what a new agent gets (%q, %v) and not what the link runs (%s, found %v); applied %q target %q; versions %+v; served %q; dec %+v", i, got, d.Kind, wantV, wantOK, linkV, running.Found, appliedRef, target, func() (o []string) {
					for _, v := range vs {
						o = append(o, v.Version+":"+v.State)
					}
					return
				}(), served, d.Res)
			}
			// a link that proves nothing gives exactly a new agent's answer
			if !running.Found && d.Kind != registrylink.KindUse {
				t.Fatalf("case %d: a link that proves nothing gave %v", i, d.Kind)
			}
			// what is not new is a keep of what runs, and a keep needs the reference to be unchanged: a reference that differs from the applied one waits (KeepPrevious)
			if !isNew && d.Kind != registrylink.KindKeepPrevious && target != appliedRef && target != linkV {
				t.Fatalf("case %d: a changed reference (%q over %q) was kept as %v on link %s", i, target, appliedRef, d.Kind, linkV)
			}
			// the applied reference names a version (whatever its state) and the link is another version's: the reference is a change, never an unchanged keep
			if !isNew && d.Kind != registrylink.KindKeepPrevious && target != linkV && appliedRef != "" && appliedRef != linkV {
				t.Fatalf("case %d: the applied reference %q contradicts the link %s and was taken as unchanged (%v)", i, appliedRef, linkV, d.Kind)
			}
		}
	}
}
