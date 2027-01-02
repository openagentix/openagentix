package registrylink_test

import (
	"context"
	"encoding/json"
	"math/rand"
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
	copies   int // how many distinct pointers Profile handed out
	gone     bool
	term     bool
	termErr  error
	termSeen int
	hooks    []func(registryctl.Key)
}

func (f *fakeReg) Ready() bool           { return f.ready }
func (f *fakeReg) Served(ns string) bool { return ns == team || ns == platform }
func (f *fakeReg) Profile(ns, name string) (*registry.ItemResult, registryctl.Presence) {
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
}

func newGW() *fakeGW {
	return &fakeGW{ready: true, gws: map[string]registrylink.GatewayFact{}, need: map[string]string{}}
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
	g.need[def] = ns + "/" + profile + "/" + version
}
func (g *fakeGW) Release(def string) { delete(g.need, def) }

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

func TestLinkerNeverMoreThanNew(t *testing.T) {
	ctx := context.Background()
	states := []string{api.StateApproved, api.StateDraft, api.StateDeprecated, api.StateLapsed, api.StateRetired}
	rnd := rand.New(rand.NewSource(7))
	for i := 0; i < 4000; i++ {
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
		l, r, g := mk(t, it)
		_ = r
		for _, v := range vs {
			g.add(v.Version, v.Hash, true)
		}
		// the version an agent runs was approved when it started: a version that is a draft now is a lapsed one, and is a version that never ran if it was never approved
		applied := string(rune('0' + 1 + rnd.Intn(n)))
		if v := it.Version(api.VersionObjectName(prof, applied)); v.State == api.StateDraft {
			continue
		}
		target := []string{"", string(rune('0' + 1 + rnd.Intn(n)))}[rnd.Intn(2)]
		running := registrylink.RunningLink{Gateway: g.Name(team, prof, applied), Found: rnd.Intn(5) != 0}
		d := l.Resolve(ctx, def(ref(target), ref(applied)), running)
		wantV, wantOK := oracleNew(it, target)
		switch d.Kind {
		case registrylink.KindUse, registrylink.KindKeep, registrylink.KindKeepPrevious:
			// what is handed to the agent is either what a new agent would get, or what it already runs and may keep (never a stopped or unapproved version)
			got := d.Res.Version
			if d.Kind == registrylink.KindKeepPrevious {
				got = applied
			}
			for _, v := range vs {
				if v.Version == got && (v.State == api.StateRetired || v.State == api.StateDraft) {
					t.Fatalf("case %d: handed %s version %s (applied %s, target %q, found %v)", i, v.State, got, applied, target, running.Found)
				}
			}
			isNew := wantOK && got == wantV
			keeps := running.Found && got == applied && (d.Kind == registrylink.KindKeep || d.Kind == registrylink.KindKeepPrevious || d.Kind == registrylink.KindUse)
			if !isNew && !keeps {
				t.Fatalf("case %d: got %s (%v): not what a new agent gets (%q, %v) and not what runs (applied %s found %v)", i, got, d.Kind, wantV, wantOK, applied, running.Found)
			}
			// a forged link (not found) must give exactly a new agent's answer
			if !running.Found && d.Kind != registrylink.KindUse {
				t.Fatalf("case %d: a link that proves nothing gave %v", i, d.Kind)
			}
		}
	}
}
