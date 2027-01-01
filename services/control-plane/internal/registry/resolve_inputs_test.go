package registry

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// Inputs for resolution (ADR 0033 Amendment 6). The oracles here build their expectations from how the scene was made, not from Resolve.

// ---- point 1: the order of checks -----------------------------------------------------------------------------------

// An answer for a namespace that is not served, or that the allow-list does not admit, must never depend on whether the item exists there or
// is in the cache. The oracle builds the same request with the item present, absent and not cached and compares the three answers; it also
// states what the answer must be, from the way the request was built.
func TestResolveUnservedOrNotAdmittedNeverDependsOnTheItem(t *testing.T) {
	present := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "draft"})
	absent := &ItemResult{Kind: api.ToolProfileKind, Name: "lookup", Exists: false}
	rnd := rand.New(rand.NewSource(20261228))
	for i := 0; i < 600; i++ {
		var served, allow []string
		var wantMsg string
		switch rnd.Intn(4) {
		case 0: // the namespace is not served (and may be allowed)
			served, allow = []string{platformNS}, []string{"*", teamNS + "/*", teamNS + "/lookup"}[rnd.Intn(3):][:1]
			wantMsg = "not a served registry namespace"
		case 1: // served, and the allow-list admits another namespace, another name, or nothing
			served = []string{teamNS, platformNS}
			allow = [][]string{nil, {}, {"other/*"}, {teamNS + "/other"}, {platformNS + "/lookup"}, {"lookup"}}[rnd.Intn(6)]
			wantMsg = "does not admit"
		case 2: // not served, allow-list empty
			served, allow = []string{platformNS}, nil
			wantMsg = "not a served registry namespace"
		case 3: // not served, and the ref carries a version
			served, allow = []string{platformNS, "x"}, []string{"*"}
			wantMsg = "not a served registry namespace"
		}
		ref := Reference{Namespace: teamNS, Name: "lookup"}
		if rnd.Intn(3) == 0 {
			ref.Version = []string{"1", "2", "9"}[rnd.Intn(3)]
		}
		changed := rnd.Intn(2) == 0 // an agent that runs another reference gets the same answer as a new one
		mk := func(item *ItemResult) ResolveInput {
			if !changed {
				return ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: served, Allow: allow, Profile: item, RunningProfile: item, New: true}
			}
			in := ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: served, Allow: allow, Profile: item, RunningProfile: present,
				Running: &Running{Ref: Reference{Namespace: teamNS, Name: "lookup", Version: "1"}, Profile: "lookup", Version: "1", Hash: hashOfVersion(present, "lookup.1")}}
			if ref == in.Running.Ref {
				in.Ref.Version = "2"
			}
			return in
		}
		var answers []Resolution
		for _, item := range []*ItemResult{present, absent, nil} {
			answers = append(answers, Resolve(mk(item)))
		}
		for j := 1; j < 3; j++ {
			a, b := answers[0], answers[j]
			if a.Outcome != b.Outcome || a.Code != b.Code || a.Message != b.Message {
				t.Fatalf("case %d: the answer depends on the item: present=%s/%s/%q other=%s/%s/%q (served=%v allow=%v ref=%+v)", i, a.Outcome, a.Code, a.Message, b.Outcome, b.Code, b.Message, served, allow, ref)
			}
		}
		a := answers[0]
		switch {
		case a.Outcome == OutcomeRefused && a.Code == CodePolicyViolation && strings.Contains(a.Message, wantMsg):
		case a.Outcome == OutcomeKeep && a.Code == CodePreviousGenerationRunning && strings.Contains(a.Message, wantMsg):
		default:
			t.Fatalf("case %d: want a refusal that says %q, got %s/%s (%s) (served=%v allow=%v ref=%+v)", i, wantMsg, a.Outcome, a.Code, a.Message, served, allow, ref)
		}
	}
}

func hashOfVersion(item *ItemResult, name string) string {
	if v := item.Version(name); v != nil {
		return v.Hash
	}
	return ""
}

// A reference to a namespace that is served and admitted keeps the answers it had.
func TestResolveServedAndAdmittedKeepsItsAnswers(t *testing.T) {
	present := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"})
	base := func(item *ItemResult) ResolveInput {
		return ResolveInput{Ref: Reference{Namespace: teamNS, Name: "lookup"}, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS, platformNS}, Allow: []string{teamNS + "/*"}, Profile: item, New: true}
	}
	want(t, Resolve(base(nil)), OutcomeUnknown, "", CodeUnknown)
	want(t, Resolve(base(&ItemResult{Kind: api.ToolProfileKind, Name: "lookup"})), OutcomeRefused, "", CodeReferenceNotFound)
	want(t, Resolve(base(present)), OutcomeUse, "1", CodeAccepted)
}

// ---- point 2: a running version whose object is gone ----------------------------------------------------------------

func TestRunningGoneIsAStop(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	// 3 is gone; 2 is approved and served now
	sc := buildScene(t, []vspec{{"2", 20, "approved", "team", ""}, {"4", 40, "draft", "team", ""}}, []string{teamNS, platformNS}, api.ModeSelf, false, 0)
	run := &Running{Ref: plain, Profile: "lookup", Version: "3", Hash: "sha256:" + strings.Repeat("a", 64)}
	in := ResolveInput{Ref: plain, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, RunningProfile: &sc.item, Running: run}
	// without the flag the version is not in the cache: Unknown, as before
	want(t, Resolve(in), OutcomeUnknown, "", CodeUnknown)
	// with it, unchanged and unpinned: D10 moves to the version the profile serves now
	in.RunningGone = true
	want(t, Resolve(in), OutcomeUse, "2", CodeAccepted)
	// the same with nothing to move to: the tools stop, with the code ReferenceNotFound
	sc2 := buildScene(t, []vspec{{"4", 40, "draft", "team", ""}}, []string{teamNS, platformNS}, api.ModeSelf, false, 0)
	in.Profile, in.RunningProfile = &sc2.item, &sc2.item
	got := Resolve(in)
	want(t, got, OutcomeRefused, "", CodeReferenceNotFound)
	if !strings.Contains(got.Message, "3") {
		t.Fatalf("the sentence names the version: %q", got.Message)
	}
	// pinned to the gone version: a pinned agent never moves
	in.Profile, in.RunningProfile = &sc.item, &sc.item
	pin3 := Reference{Namespace: teamNS, Name: "lookup", Version: "3"}
	in.Ref, run.Ref = pin3, pin3
	want(t, Resolve(in), OutcomeRefused, "", CodeReferenceNotFound)
	// a changed reference gets what a new agent gets
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "2"}
	want(t, Resolve(in), OutcomeUse, "2", CodeAccepted)
	// a changed reference that may not be used does not hide the stop
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "4"}
	want(t, Resolve(in), OutcomeRefused, "", CodeReferenceNotFound)
	// a profile that is not in the cache cannot hide the stop either
	in.Ref, run.Ref = plain, plain
	in.Profile, in.RunningProfile = nil, nil
	want(t, Resolve(in), OutcomeRefused, "", CodeReferenceNotFound)
	// a new agent ignores the flag
	in.New = true
	in.Profile = &sc.item
	want(t, Resolve(in), OutcomeUse, "2", CodeAccepted)
}

// The generator and the oracle of the two invariant tests (stop_test.go) cover the new input too; this is the third, separate property: the
// stop is the same whatever else is true of the scene.
func TestARunningGoneVersionIsAlwaysAStopWhateverTheScene(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261230))
	others := []string{"approved", "draft", "lapsed", "deprecated", "retired"}
	for i := 0; i < 1500; i++ {
		var specs []vspec
		judged := map[string]vspec{} // approved or deprecated with every pin fine: the only versions a profile can serve
		for k, ver := range []string{"1", "2", "3", "4", "6", "7"} {
			if rnd.Intn(3) == 0 {
				continue
			}
			sp := vspec{ver: ver, created: 10 + k*7, state: others[rnd.Intn(len(others))], pin: []string{"team", "far", "team"}[rnd.Intn(3)]}
			specs = append(specs, sp)
			if (sp.state == "approved" || sp.state == "deprecated") && sp.pin == "team" {
				judged[ver] = sp
			}
		}
		loaded := [][]string{nil, {teamNS}, {teamNS, platformNS}}[rnd.Intn(3)]
		sc := buildScene(t, specs, loaded, []string{api.ModeSelf, api.ModeTwoPerson}[rnd.Intn(2)], rnd.Intn(2) == 0, 0)
		plain := Reference{Namespace: teamNS, Name: "lookup"}
		pinned := func(v string) Reference { return Reference{Namespace: teamNS, Name: "lookup", Version: v} }
		ref, runRef := plain, plain
		switch rnd.Intn(4) {
		case 1:
			ref, runRef = pinned("5"), pinned("5")
		case 2:
			ref, runRef = pinned(fmt.Sprint(1+rnd.Intn(4))), plain
		case 3:
			ref, runRef = plain, pinned("5")
		}
		in := ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, RunningProfile: &sc.item,
			Running: &Running{Ref: runRef, Profile: "lookup", Version: "5", Hash: []string{"", "sha256:" + strings.Repeat("c", 64)}[rnd.Intn(2)]}, RunningGone: true}
		got := Resolve(in)
		desc := fmt.Sprintf("case %d: ref=%+v run=%+v loaded=%v specs=%+v -> %s %s %s (%s)", i, ref, runRef, loaded, specs, got.Outcome, got.Version, got.Code, got.Message)
		switch got.Outcome {
		case OutcomeRefused:
			if got.Code != CodeReferenceNotFound && ref != runRef { // a changed reference may be refused for its own reason, with the stop named
				t.Fatalf("%s\nthe stop is named", desc)
			}
			if ref == runRef && got.Code != CodeReferenceNotFound {
				t.Fatalf("%s\nthe code of the stop is ReferenceNotFound", desc)
			}
		case OutcomeUse:
			if got.Version == "5" {
				t.Fatalf("%s\nthe gone version is never handed back", desc)
			}
			if ref == runRef && (ref.Version != "" || judged[got.Version].ver == "") {
				t.Fatalf("%s\nan unchanged agent moves only to a version the profile can serve, never when pinned", desc)
			}
		default:
			t.Fatalf("%s\na gone running version is a stop: never kept, never unknown, never a wait", desc)
		}
	}
}

// ---- point 4: a profile that mixes seeded and team servers --------------------------------------------------------------

// seededServer evaluates a chart-seeded server version in the platform namespace (listed in the seed list, with a platform approval).
func seededServer(t *testing.T) (VersionResult, Version) {
	t.Helper()
	sv := serverVersion("shared", "chart-12345678", "system:serviceaccount:"+platformNS+":helm", 0)
	pa := platformApproval("pa", 1, sv, "system:serviceaccount:"+platformNS+":helm")
	r := EvaluateItem(ItemInput{Namespace: Namespace{Name: platformNS, Mode: api.ModeSelf}, PlatformNamespace: platformNS,
		Policy: Policy{AllowOrigins: testAllow, PlatformApprovers: []string{"system:serviceaccount:" + platformNS + ":helm"}}, Now: at(1000), Kind: api.ToolServerKind, Name: "shared", Exists: true,
		Versions: []Version{sv}, Approvals: []Approval{pa}, Seeds: map[string]bool{hashOf(sv): true}})
	if got := r.Versions[0]; got.State != api.StateApproved || !got.NewUse.Allowed {
		t.Fatalf("the seeded server is not usable in the scene: %+v", got)
	}
	return r.Versions[0], sv
}

func profileOverSeeded(t *testing.T, inNS string) ItemResult {
	t.Helper()
	srv, sv := seededServer(t)
	pv1 := profileVersion("lookup", "1", author, 10, pin(platformNS, sv))
	app := approval("a1", 11, pv1, api.StateApproved, other)
	n := ns(api.ModeSelf)
	if inNS == platformNS {
		n = Namespace{Name: platformNS, Mode: api.ModeSelf}
	}
	return EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: []Version{pv1}, Approvals: []Approval{app}, Servers: map[ServerKey]VersionResult{{platformNS, sv.Name}: srv}, LoadedNamespaces: []string{platformNS}})
}

func TestAProfileInATeamNamespaceCannotPinASeededServerYet(t *testing.T) {
	item := profileOverSeeded(t, teamNS)
	v := item.Versions[0]
	if v.NewUse.Allowed || v.NewUse.Code != CodePolicyViolation || !strings.Contains(v.NewUse.Message, "not available yet") {
		t.Fatalf("a team profile that pins a chart- server is refused with PolicyViolation and says it is not available yet: %+v", v.NewUse)
	}
	if !v.KeepRunning.Allowed || item.Served != "" {
		t.Fatalf("it is a refusal of new use, not a stop, and nothing is served: keep=%+v served=%q", v.KeepRunning, item.Served)
	}
	got := Resolve(ResolveInput{Ref: Reference{Namespace: teamNS, Name: "lookup"}, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS, platformNS}, Allow: []string{"*"}, Profile: &item, New: true})
	want(t, got, OutcomeRefused, "", CodePolicyViolation)
	if !strings.Contains(got.Message, "not available yet") {
		t.Fatalf("the sentence says it is not available yet: %q", got.Message)
	}
	checkCodes(t, item)
}

func TestAProfileInThePlatformNamespaceMayPinASeededServer(t *testing.T) {
	item := profileOverSeeded(t, platformNS)
	if v := item.Versions[0]; !v.NewUse.Allowed || item.Served != "1" {
		t.Fatalf("the platform namespace is not affected: %+v served=%q", v.NewUse, item.Served)
	}
}

// A stop is never hidden by the new refusal: a seeded server that is retired still stops a team profile that pins it.
func TestTheMixedRefusalNeverHidesAStop(t *testing.T) {
	srv, sv := seededServer(t)
	srv.State, srv.StateCode = api.StateRetired, CodeRetired
	srv.KeepRunning = Decision{false, CodeRetired, "retired"}
	srv.NewUse = srv.KeepRunning
	pv1 := profileVersion("lookup", "1", author, 10, pin(platformNS, sv))
	item := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: []Version{pv1}, Approvals: []Approval{approval("a1", 11, pv1, api.StateApproved, other)},
		Servers: map[ServerKey]VersionResult{{platformNS, sv.Name}: srv}, LoadedNamespaces: []string{platformNS}})
	if v := item.Versions[0]; v.KeepRunning.Allowed || strings.Contains(v.KeepRunning.Message, "not available yet") {
		t.Fatalf("a retired seeded pin stops, whatever else is true: %+v", v.KeepRunning)
	}
}

// The twin: a running version that is merely not in the cache (RunningGone false) stays Unknown, whatever else is true. Nothing is stopped or moved.
func TestARunningVersionNotInTheCacheStaysUnknown(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261231))
	others := []string{"approved", "draft", "lapsed", "deprecated", "retired"}
	for i := 0; i < 800; i++ {
		var specs []vspec
		for k, ver := range []string{"1", "2", "3", "4", "6", "7"} {
			if rnd.Intn(3) != 0 {
				specs = append(specs, vspec{ver: ver, created: 10 + k*7, state: others[rnd.Intn(len(others))], pin: []string{"team", "far"}[rnd.Intn(2)]})
			}
		}
		sc := buildScene(t, specs, []string{teamNS, platformNS}, api.ModeSelf, rnd.Intn(2) == 0, 0)
		ref := Reference{Namespace: teamNS, Name: "lookup"}
		if rnd.Intn(2) == 0 {
			ref.Version = "5"
		}
		in := ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, RunningProfile: &sc.item,
			Running: &Running{Ref: ref, Profile: "lookup", Version: "5", Hash: "sha256:" + strings.Repeat("d", 64)}}
		if got := Resolve(in); got.Outcome != OutcomeUnknown {
			t.Fatalf("case %d: %s %s %s (%s)", i, got.Outcome, got.Version, got.Code, got.Message)
		}
	}
}

// The profile of a running agent is loaded and does not exist: the answer is still Unknown (an ADR 0033 Amendment 6 exception), and the sentence says
// what is true: the profile does not exist, not that it is missing from the cache.
func TestARunningProfileThatIsLoadedAndDoesNotExistIsSaidSo(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	sc := buildScene(t, []vspec{{"2", 20, "approved", "team", ""}}, []string{teamNS, platformNS}, api.ModeSelf, false, 0)
	gone := sc.item
	gone.Exists, gone.Versions = false, nil
	in := ResolveInput{Ref: plain, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &gone, RunningProfile: &gone,
		Running: &Running{Ref: plain, Profile: "lookup", Version: "2", Hash: sc.item.Versions[0].Hash}}
	got := Resolve(in)
	if got.Outcome != OutcomeUnknown {
		t.Fatalf("%s %s", got.Outcome, got.Message)
	}
	if strings.Contains(got.Message, "not in the cache") || !strings.Contains(got.Message, "does not exist") {
		t.Fatalf("the sentence must be true: %q", got.Message)
	}
}
