package registrylink_test

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// The string spec.toolProfile of a chart profile resolves through the registry (ADR 0033 Amendment 12). It can only ever mean the seeded item of that name in the
// platform namespace; what it gets is "use" or "stop" and never a gateway of the controller; and it registers no need and no mark of a gateway.

const chartV = "chart-0a1b2c3d"

func sdef(profile string) *api.AgentDefinition {
	d := &api.AgentDefinition{}
	d.Metadata.Name, d.Metadata.Namespace = "a1", "agents"
	d.Spec.ToolProfile = profile
	return d
}

// mkS builds a linker whose platform namespace holds the given item.
func mkS(t *testing.T, it *registry.ItemResult) (*registrylink.Linker, *fakeReg, *fakeGW) {
	t.Helper()
	l, r, g := mk(t, nil)
	r.plat = it
	return l, r, g
}

func noGatewayCall(t *testing.T, g *fakeGW, what string) {
	t.Helper()
	if g.needCalls != 0 || g.setCalls != 0 || len(g.need) != 0 || len(g.may) != 0 {
		t.Fatalf("%s: a string toolProfile registers no need and marks nothing: need=%v may=%v calls=%d/%d", what, g.need, g.may, g.needCalls, g.setCalls)
	}
}

// A served, approved chart version is a yes, and the answer names no gateway and no tools: the chart's own tool server stays the backend.
func TestAStringOfASeededProfileIsAYesWithoutAGateway(t *testing.T) {
	l, r, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	d := l.ResolveString(context.Background(), sdef(prof))
	if d.Kind != registrylink.KindUse || d.Gateway != "" || len(d.Tools) != 0 || !d.Res.Current || d.Res.Version != chartV {
		t.Fatalf("%+v", d)
	}
	noGatewayCall(t, g, "use")
	for _, a := range r.asked {
		if a != platform+"/"+prof {
			t.Fatalf("only the platform namespace is read for a string, asked: %v", r.asked)
		}
	}
}

// Must never: the string resolves to a team item of the same name.
func TestAStringNeverResolvesToATeamItemOfTheSameName(t *testing.T) {
	ctx := context.Background()
	// a team item of that name exists and is approved and served; the platform has none: the answer is "no chart profile", never the team's
	l, r, g := mkS(t, nil)
	r.item = item("1", ver("1", api.StateApproved))
	if d := l.ResolveString(ctx, sdef(prof)); d.Kind == registrylink.KindUse || d.Gateway != "" {
		t.Fatalf("a team item is never used for a string: %+v", d)
	}
	for _, a := range r.asked {
		if a == team+"/"+prof {
			t.Fatalf("the team namespace was read for a string: %v", r.asked)
		}
	}
	// the platform namespace says the item does not exist: a refusal (the agent that runs loses its profile tools), not the team's
	r.plat = &registry.ItemResult{Kind: api.ToolProfileKind, Name: prof, Exists: false}
	d := l.ResolveString(ctx, sdef(prof))
	if d.Kind != registrylink.KindRefuse || d.Res.Code != registry.CodeReferenceNotFound {
		t.Fatalf("%+v", d)
	}
	noGatewayCall(t, g, "team item")
}

// Must never: a version of the platform namespace that is not a chart- version (a person published it), or a chart version that is not in force (its hash left
// the seed list: the decision logic says retired, and it is not served).
func TestAStringNeverUsesANonChartVersionOrAChartVersionThatLeftTheSeedList(t *testing.T) {
	ctx := context.Background()
	t.Run("non chart version", func(t *testing.T) {
		l, _, g := mkS(t, item("7", ver("7", api.StateApproved)))
		if d := l.ResolveString(ctx, sdef(prof)); d.Kind != registrylink.KindRefuse {
			t.Fatalf("%+v", d)
		}
		noGatewayCall(t, g, "non chart")
	})
	t.Run("a chart version that left the seed list", func(t *testing.T) {
		l, _, _ := mkS(t, item("", ver(chartV, api.StateRetired)))
		d := l.ResolveString(ctx, sdef(prof))
		if d.Kind != registrylink.KindRefuse || d.Res.Code != registry.CodeToolRetired {
			t.Fatalf("%+v", d)
		}
	})
	t.Run("a non chart version approved next to a retired chart version", func(t *testing.T) {
		l, _, _ := mkS(t, item("7", ver(chartV, api.StateRetired), ver("7", api.StateApproved)))
		if d := l.ResolveString(ctx, sdef(prof)); d.Kind != registrylink.KindRefuse {
			t.Fatalf("a person's version never serves a string: %+v", d)
		}
	})
}

// Must never: a retired or denied seed keeps serving tools to a string agent after the controller saw the change.
func TestARetiredOrDeniedSeedStopsAStringAgentAndItsProfileComesBackOnANewVersion(t *testing.T) {
	ctx := context.Background()
	l, r, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	woken := []string{}
	l.SetWake(func(defs []string) { woken = append(woken, defs...) })
	d := sdef(prof)
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindUse {
		t.Fatalf("%+v", got)
	}
	// the seed is retired
	r.plat = item("", ver(chartV, api.StateRetired))
	for _, h := range r.hooks {
		h(registryctl.Key{NS: platform, Kind: api.ToolProfileKind, Name: prof})
	}
	if len(woken) != 1 || woken[0] != "agents/a1" {
		t.Fatalf("the event of the platform item wakes the string agent that names it: %v", woken)
	}
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindRefuse || got.Res.Code != registry.CodeToolRetired {
		t.Fatalf("a retired seed stops: %+v", got)
	}
	// denied: the version is blocked
	blocked := ver(chartV, api.StateApproved)
	blocked.Blocked = true
	blocked.NewUse = registry.Decision{Code: registry.CodeToolBlocked, Message: "denied"}
	blocked.KeepRunning = registry.Decision{Code: registry.CodeToolBlocked, Message: "denied"}
	r.plat = item("", blocked)
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindRefuse || got.Res.Code != registry.CodeToolBlocked {
		t.Fatalf("a denied seed stops: %+v", got)
	}
	// an item that is gone
	r.plat = &registry.ItemResult{Kind: api.ToolProfileKind, Name: prof, Exists: false}
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindRefuse {
		t.Fatalf("an item that is gone stops: %+v", got)
	}
	// a new seeded version (the chart was installed again with a new value) brings the tools back
	r.plat = item("chart-ffff0000", ver(chartV, api.StateRetired), ver("chart-ffff0000", api.StateApproved))
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindUse || got.Res.Version != "chart-ffff0000" {
		t.Fatalf("a new seed is used: %+v", got)
	}
	noGatewayCall(t, g, "stop and use")
}

// A stop is never undone by a path of the linker: a change from a stop to a yes reads the phase of the namespace first.
func TestAStringStopIsNotUndoneWhileThePlatformNamespaceIsBeingDeleted(t *testing.T) {
	ctx := context.Background()
	l, r, _ := mkS(t, item("", ver(chartV, api.StateRetired)))
	d := sdef(prof)
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindRefuse {
		t.Fatalf("%+v", got)
	}
	r.plat = item(chartV, ver(chartV, api.StateApproved)) // a yes again, for whatever reason
	r.term = true
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindUnknown {
		t.Fatalf("a stop followed by a yes in a namespace that is being deleted stays a stop: %+v", got)
	}
	r.term = false
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindUse {
		t.Fatalf("%+v", got)
	}
}

// Unknown is never a yes and never a stop, and a string agent marks nothing.
func TestAStringAnswerIsUnknownWhenTheRegistryCannotSay(t *testing.T) {
	ctx := context.Background()
	for name, mod := range map[string]func(*fakeReg){
		"registry not ready":  func(r *fakeReg) { r.ready = false },
		"profile not loaded":  func(r *fakeReg) { r.plat = nil },
		"platform not served": func(r *fakeReg) { r.plat = nil },
	} {
		t.Run(name, func(t *testing.T) {
			l, r, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
			mod(r)
			if d := l.ResolveString(ctx, sdef(prof)); d.Kind != registrylink.KindUnknown {
				t.Fatalf("%+v", d)
			}
			noGatewayCall(t, g, name)
		})
	}
}

// A string agent never needs the gateway controller to be ready: no gateway is involved.
func TestAStringDoesNotWaitForTheGatewayController(t *testing.T) {
	l, _, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	g.ready = false
	if d := l.ResolveString(context.Background(), sdef(prof)); d.Kind != registrylink.KindUse {
		t.Fatalf("%+v", d)
	}
}

// What the linker refuses to do: answer for a definition that is not a string (toolProfileRef wins over everything), or one without a profile.
func TestResolveStringAnswersOnlyForAStringWithoutARef(t *testing.T) {
	l, _, _ := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	ctx := context.Background()
	if d := l.ResolveString(ctx, sdef("")); d.Kind != registrylink.KindNone {
		t.Fatalf("no profile: %+v", d)
	}
	d := sdef(prof)
	d.Spec.ToolProfileRef = ref("")
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindNone {
		t.Fatalf("a definition with toolProfileRef is the ref path's: %+v", got)
	}
}

// Must never: a toolProfileRef agent gets the chart's server, a string agent gets a gateway. Switching from one to the other hands back what the first one needed.
func TestSwitchingFromARefToAStringReleasesTheNeedOfTheGateway(t *testing.T) {
	ctx := context.Background()
	l, r, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	r.item = item("1", ver("1", api.StateApproved))
	g.add("1", "h-1", true)
	if d := l.Resolve(ctx, def(ref(""), nil), registrylink.RunningLink{}); d.Kind != registrylink.KindUse || g.need["agents/a1"] == "" {
		t.Fatalf("%+v %v", d, g.need)
	}
	s := sdef(prof)
	s.Metadata.Name = "a1"
	if d := l.ResolveString(ctx, s); d.Kind != registrylink.KindUse {
		t.Fatalf("%+v", d)
	}
	if len(g.need) != 0 {
		t.Fatalf("the need of the gateway of the reference is withdrawn when the definition names a string: %v", g.need)
	}
	before := g.needCalls
	for i := 0; i < 3; i++ { // later passes do not call the gateway controller at all
		l.ResolveString(ctx, s)
	}
	if g.needCalls != before || g.releaseCalls != 1 {
		t.Fatalf("a string pass is free of calls to the gateway controller: need %d->%d release %d", before, g.needCalls, g.releaseCalls)
	}
}

// A string answer that is Unknown while the applied spec still names a reference keeps the mark of that reference (the agent still runs its gateway), and no
// other mark.
func TestAnUnknownStringAnswerKeepsTheMarkOfTheAppliedReference(t *testing.T) {
	l, r, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	r.ready = false
	s := sdef(prof)
	b, _ := json.Marshal(api.Spec{ToolProfileRef: ref("")})
	s.Status.Controller.AppliedSpec = string(b)
	if d := l.ResolveString(context.Background(), s); d.Kind != registrylink.KindUnknown {
		t.Fatalf("%+v", d)
	}
	if g.may["agents/a1"] != team+"/"+prof || g.needCalls != 0 {
		t.Fatalf("the applied reference is still needed: %v", g.may)
	}
	// and with no reference applied nothing is marked
	l2, r2, g2 := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	r2.ready = false
	l2.ResolveString(context.Background(), sdef(prof))
	if len(g2.may) != 0 {
		t.Fatalf("a string that never was a reference marks nothing: %v", g2.may)
	}
}

// PeekString is the same answer with no change of what the linker keeps for the definition except that the profile is also woken for.
func TestPeekStringChangesNothingButTheWakeIndex(t *testing.T) {
	ctx := context.Background()
	l, r, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	r.item = item("1", ver("1", api.StateApproved))
	g.add("1", "h-1", true)
	l.Resolve(ctx, def(ref(""), nil), registrylink.RunningLink{}) // the definition is a reference agent
	rel, need := g.releaseCalls, g.needCalls
	s := sdef(prof)
	if d := l.PeekString(ctx, s); d.Kind != registrylink.KindUse {
		t.Fatalf("%+v", d)
	}
	if g.releaseCalls != rel || g.needCalls != need || g.need["agents/a1"] == "" {
		t.Fatalf("a peek leaves the need of the reference alone: %v", g.need)
	}
	woken := []string{}
	l.SetWake(func(defs []string) { woken = append(woken, defs...) })
	for _, h := range r.hooks {
		h(registryctl.Key{NS: platform, Kind: api.ToolProfileKind, Name: prof})
	}
	if len(woken) != 1 {
		t.Fatalf("the definition is woken by the platform item too: %v", woken)
	}
	for _, h := range r.hooks {
		h(registryctl.Key{NS: team, Kind: api.ToolProfileKind, Name: prof})
	}
	if len(woken) != 2 {
		t.Fatalf("and still by the item of its reference: %v", woken)
	}
}

// Forget drops everything kept for a string definition.
func TestForgetDropsAStringDefinition(t *testing.T) {
	l, r, _ := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	l.ResolveString(context.Background(), sdef(prof))
	l.Forget("agents/a1")
	woken := 0
	l.SetWake(func([]string) { woken++ })
	for _, h := range r.hooks {
		h(registryctl.Key{NS: platform, Kind: api.ToolProfileKind, Name: prof})
	}
	if woken != 0 {
		t.Fatal("a forgotten definition is not woken")
	}
}

// Item 8 of the issue: the marks of a definition are a set that the Unknown path replaces. After any number of edits of the reference it holds at most two, and the
// profile of the applied reference, which stays, is in every set.
func TestTheMarksAfterManyEditsAreAtMostTwoAndTheOneThatStaysIsNeverDropped(t *testing.T) {
	l, r, g := mk(t, item("1", ver("1", api.StateApproved)))
	r.ready = false
	applied := &api.ToolProfileRef{Namespace: team, Name: prof}
	for i := 0; i < 60; i++ {
		edit := &api.ToolProfileRef{Namespace: team, Name: fmt.Sprintf("p%d", i)}
		if d := l.Resolve(context.Background(), def(edit, applied), registrylink.RunningLink{}); d.Kind != registrylink.KindUnknown {
			t.Fatalf("%+v", d)
		}
		if g.lastMarks > 2 {
			t.Fatalf("edit %d: the set holds %d marks, at most two", i, g.lastMarks)
		}
		want := team + "/p" + fmt.Sprint(i) + "," + team + "/" + prof
		if g.may["agents/a1"] != want {
			t.Fatalf("edit %d: the marks are %q, want %q: the applied profile stays in every set and the earlier edits are gone", i, g.may["agents/a1"], want)
		}
	}
}

// Must never: a mark that an Unknown answer set outlives the answer. After a restart the linker has no record that the definition was a reference; the first string
// answer is Unknown and marks the applied reference; the next answer is definite and takes the mark back, with no extra call on later passes.
func TestADefiniteStringAnswerAfterAnUnknownOneTakesTheMarkBackAfterARestart(t *testing.T) {
	ctx := context.Background()
	l, r, g := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	r.ready = false
	s := sdef(prof)
	b, _ := json.Marshal(api.Spec{ToolProfileRef: ref("")})
	s.Status.Controller.AppliedSpec = string(b) // applied when the controller before the restart ran
	if d := l.ResolveString(ctx, s); d.Kind != registrylink.KindUnknown || g.may["agents/a1"] == "" {
		t.Fatalf("setup: %+v %v", d, g.may)
	}
	r.ready = true
	if d := l.ResolveString(ctx, s); d.Kind != registrylink.KindUse {
		t.Fatalf("%+v", d)
	}
	if g.releaseCalls != 1 || len(g.may) != 0 || len(g.need) != 0 {
		t.Fatalf("the mark of the Unknown answer is withdrawn by the definite one: release %d may %v need %v", g.releaseCalls, g.may, g.need)
	}
	for i := 0; i < 3; i++ {
		l.ResolveString(ctx, s)
	}
	if g.releaseCalls != 1 || g.needCalls != 0 {
		t.Fatalf("later passes make no call: release %d need %d", g.releaseCalls, g.needCalls)
	}
}

// A deprecated seeded version is refused for new use with its own code, and it is not a stop: the memory of an earlier stop is left as it was.
func TestADeprecatedSeededVersionIsRefusedWithItsOwnCodeAndIsNotRememberedAsAStop(t *testing.T) {
	ctx := context.Background()
	l, r, _ := mkS(t, item(chartV, ver(chartV, api.StateApproved)))
	d := sdef(prof)
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindUse {
		t.Fatalf("%+v", got)
	}
	r.plat = item(chartV, ver(chartV, api.StateDeprecated))
	got := l.ResolveString(ctx, d)
	if got.Kind != registrylink.KindRefuse || got.Res.Code != registry.CodeDeprecated {
		t.Fatalf("%+v", got)
	}
	// it was not a stop, so going back to Approved is a plain yes that reads no namespace phase
	r.plat = item(chartV, ver(chartV, api.StateApproved))
	if got := l.ResolveString(ctx, d); got.Kind != registrylink.KindUse {
		t.Fatalf("%+v", got)
	}
}
