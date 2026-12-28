package registry

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// A stop is decided from the running version alone, before anything else, and nothing that cannot be judged can delay it
// (ADR 0033 Amendment 3). These tests build the scene themselves and know which version must stop from how they built it, not from
// the code under test.

type vspec struct {
	ver     string
	created int
	state   string // approved, draft, lapsed, deprecated, retired
	pin     string // team (a server that is approved), far (a server in the platform namespace, which may not be loaded), retiredServer, deniedServer
}

type scene struct {
	item     ItemResult
	policy   Policy
	versions map[string]Version
}

func deniedURL() string { return "https://denied.example/mcp" }

func buildScene(t *testing.T, specs []vspec, loaded []string, mode string, known bool, strictFrom int) *scene {
	t.Helper()
	pol := Policy{DenyOrigins: []string{"https://denied.example"}}
	team := serverVersion("vulndb", "1", author, 0)
	retiredSrv := serverVersion("oldsrv", "1", author, 0)
	denied := serverVersionSpec(func() api.ToolServerVersionSpec {
		s := serverSpec("badsrv", "1", author)
		s.Source.Remote.URL = deniedURL()
		return s
	}(), 0)
	far := serverVersion("shared", "1", "system:serviceaccount:platform:helm", 0)
	n := ns(mode)
	if strictFrom > 0 {
		n.StrictFrom = at(strictFrom)
	}
	servers := map[ServerKey]VersionResult{}
	for _, sv := range []struct {
		v   Version
		aps []Approval
	}{
		{team, []Approval{approval("t", 1, team, api.StateApproved, other)}},
		{retiredSrv, []Approval{approval("o", 1, retiredSrv, api.StateApproved, other), approval("or", 2, retiredSrv, api.StateRetired, other)}},
		{denied, []Approval{approval("d", 1, denied, api.StateApproved, other)}},
	} {
		item, _ := splitObjectName(sv.v.Name)
		r := EvaluateItem(ItemInput{Namespace: n, PlatformNamespace: platformNS, Policy: pol, Kind: api.ToolServerKind, Name: item, Exists: true, Versions: []Version{sv.v}, Approvals: sv.aps})
		servers[ServerKey{teamNS, sv.v.Name}] = r.Versions[0]
	}
	pins := map[string]Version{"team": team, "retiredServer": retiredSrv, "deniedServer": denied}
	sc := &scene{policy: pol, versions: map[string]Version{}}
	var vs []Version
	var aps []Approval
	known2 := map[KnownKey]bool{}
	for _, s := range specs {
		ns := teamNS
		pinned := pins[s.pin]
		if s.pin == "far" {
			ns, pinned = platformNS, far
		}
		if s.pin == "" {
			ns, pinned = teamNS, team
		}
		v := profileVersion("lookup", s.ver, author, s.created, pin(ns, pinned))
		sc.versions[s.ver] = v
		vs = append(vs, v)
		ok := approval("a-"+s.ver, s.created+1, v, api.StateApproved, other)
		switch s.state {
		case "approved":
			aps = append(aps, ok)
		case "deprecated":
			aps = append(aps, ok, approval("d-"+s.ver, s.created+2, v, api.StateDeprecated, other))
		case "retired":
			aps = append(aps, ok, approval("r-"+s.ver, s.created+2, v, api.StateRetired, other))
		case "lapsed":
			known2[KnownKey{v.Kind, v.Name, hashOf(v)}] = true
		}
		if known {
			known2[KnownKey{v.Kind, v.Name, hashOf(v)}] = true
		}
	}
	sc.item = EvaluateItem(ItemInput{Namespace: n, PlatformNamespace: platformNS, Policy: pol, Now: at(1000), Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: vs, Approvals: aps, Known: known2, Servers: servers, LoadedNamespaces: loaded})
	return sc
}

func (s *scene) hash(ver string) string { return hashOf(s.versions[ver]) }

// ---- the property: a stop is never hidden ---------------------------------------------------------------------------

func TestAStopIsNeverHidden(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261228))
	cases := 3000
	if testing.Short() {
		cases = 1500
	}
	others := []string{"approved", "draft", "lapsed", "deprecated", "retired"}
	for i := 0; i < cases; i++ {
		// the running version R is stopped by construction, in one of three ways
		cause := []struct{ state, pin, code string }{
			{"retired", "team", CodeToolRetired}, {"approved", "deniedServer", CodeToolBlocked}, {"approved", "retiredServer", CodeToolRetired},
		}[rnd.Intn(3)]
		specs := []vspec{{ver: "5", created: 50, state: cause.state, pin: cause.pin}}
		judged := map[string]bool{} // the versions that are approved or deprecated and can be judged: the only ones the agent may move to
		for k, ver := range []string{"1", "2", "3", "4", "6", "7", "8"} {
			if rnd.Intn(3) == 0 {
				continue
			}
			created := 10 + k*3
			if ver > "5" {
				created = 60 + k*3
			}
			st := others[rnd.Intn(len(others))]
			pinKind := "team"
			if rnd.Intn(4) == 0 {
				pinKind = "far"
			}
			specs = append(specs, vspec{ver: ver, created: created, state: st, pin: pinKind})
			if (st == "approved" || st == "deprecated") && pinKind == "team" {
				judged[ver] = true
			}
		}
		var loaded []string
		switch rnd.Intn(4) {
		case 0:
			loaded = nil
		case 1:
			loaded = []string{}
		case 2:
			loaded = []string{teamNS}
		case 3:
			loaded = []string{teamNS, platformNS}
		}
		mode := []string{api.ModeSelf, api.ModeTwoPerson, "unknown-mode"}[rnd.Intn(3)]
		strictFrom := []int{0, 5, 100000}[rnd.Intn(3)]
		sc := buildScene(t, specs, loaded, mode, rnd.Intn(2) == 0, strictFrom)
		if r := sc.item.Version("lookup.5"); r == nil || r.KeepRunning.Allowed {
			t.Fatalf("case %d: the scene is wrong, version 5 must be stopped by construction: %+v", i, r)
		}
		hash := []string{"", "sha256:" + strings.Repeat("e", 64), sc.hash("5")}[rnd.Intn(3)]
		plain := Reference{Namespace: teamNS, Name: "lookup"}
		pinned := func(v string) Reference { return Reference{Namespace: teamNS, Name: "lookup", Version: v} }
		var ref, runRef Reference
		var allow []string
		switch rnd.Intn(5) {
		case 0: // unchanged, unpinned
			ref, runRef = plain, plain
		case 1: // unchanged, pinned to the running version
			ref, runRef = pinned("5"), pinned("5")
		case 2: // changed: the reference now names another version (which may be absent)
			runRef = []Reference{plain, pinned("5")}[rnd.Intn(2)]
			ref = pinned([]string{"1", "2", "3", "4", "6", "7", "8", "9"}[rnd.Intn(8)])
		case 3: // changed: from a pinned version to unpinned
			runRef, ref = pinned("5"), plain
		case 4: // narrowed
			ref, runRef, allow = plain, plain, []string{"other/*"}
		}
		in := ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, RunningProfile: &sc.item,
			Running: &Running{Ref: runRef, Profile: "lookup", Version: "5", Hash: hash}}
		if allow != nil {
			in.Allow = allow
		}
		got := Resolve(in)
		desc := fmt.Sprintf("case %d: cause=%s hash=%q ref=%+v run=%+v loaded=%v mode=%s specs=%+v -> %s %s %s (%s)", i, cause.pin+"/"+cause.state, hash, ref, runRef, loaded, mode, specs, got.Outcome, got.Version, got.Code, got.Message)
		switch got.Outcome {
		case OutcomeRefused:
			if got.Code != cause.code {
				t.Fatalf("%s\nthe stop's code is %s", desc, cause.code)
			}
		case OutcomeUse:
			if !judged[got.Version] {
				t.Fatalf("%s\na stopped version may be replaced only by a version that is approved or deprecated and can be judged", desc)
			}
		default:
			t.Fatalf("%s\na stop is never kept, never unknown, never a wait", desc)
		}
	}
}

// the twin: when what runs need not stop and its content is the right one, nothing else invents a stop or a move backward
func TestNoStopIsInvented(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261229))
	others := []string{"approved", "draft", "lapsed", "deprecated", "retired"}
	cases := 3000
	if testing.Short() {
		cases = 1500
	}
	for i := 0; i < cases; i++ {
		specs := []vspec{{ver: "5", created: 50, state: "approved", pin: "team"}}
		for k, ver := range []string{"1", "2", "3", "4", "6", "7", "8"} {
			if rnd.Intn(3) == 0 {
				continue
			}
			created := 10 + k*3
			if ver > "5" {
				created = 60 + k*3
			}
			pinKind := []string{"team", "far", "retiredServer", "deniedServer"}[rnd.Intn(4)]
			specs = append(specs, vspec{ver: ver, created: created, state: others[rnd.Intn(len(others))], pin: pinKind})
		}
		loaded := [][]string{nil, {}, {teamNS}, {teamNS, platformNS}}[rnd.Intn(4)]
		sc := buildScene(t, specs, loaded, []string{api.ModeSelf, api.ModeTwoPerson}[rnd.Intn(2)], rnd.Intn(2) == 0, 0)
		plain := Reference{Namespace: teamNS, Name: "lookup"}
		pinned := Reference{Namespace: teamNS, Name: "lookup", Version: "5"}
		ref := []Reference{plain, pinned}[rnd.Intn(2)]
		in := ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, RunningProfile: &sc.item,
			Running: &Running{Ref: ref, Profile: "lookup", Version: "5", Hash: sc.hash("5")}}
		if rnd.Intn(4) == 0 {
			in.Allow = []string{"other/*"}
		}
		got := Resolve(in)
		desc := fmt.Sprintf("case %d: ref=%+v loaded=%v specs=%+v -> %s %s %s (%s)", i, ref, loaded, specs, got.Outcome, got.Version, got.Code, got.Message)
		switch got.Outcome {
		case OutcomeUse, OutcomeKeep:
			if got.Version < "5" { // versions are single digits here
				t.Fatalf("%s\nmoved backward", desc)
			}
			if ref.Version != "" && got.Version != "5" {
				t.Fatalf("%s\na pinned agent never moves", desc)
			}
		case OutcomeUnknown:
			if ref.Version != "" {
				t.Fatalf("%s\na pinned agent is never unknown here", desc)
			}
		default:
			t.Fatalf("%s\na stop was invented", desc)
		}
	}
}

// ---- directed cases from the review -----------------------------------------------------------------------------------

func runOf(sc *scene, ver string, ref Reference) *Running {
	return &Running{Ref: ref, Profile: "lookup", Version: ver, Hash: sc.hash(ver)}
}

func resolveScene(sc *scene, ref Reference, run *Running) Resolution {
	return Resolve(ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, RunningProfile: &sc.item, Running: run})
}

func TestAnUnpinnedAgentOnARetiredVersionStopsOrFallsBackWhateverIsBlind(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	// 3 is retired, 4 cannot be judged (it pins a server in the platform namespace, which is not loaded)
	sc := buildScene(t, []vspec{{"3", 30, "retired", "team"}, {"4", 40, "approved", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := resolveScene(sc, plain, runOf(sc, "3", plain))
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("no judged version to fall back to: %+v", got)
	}
	// with a judged older version the agent moves to it
	sc = buildScene(t, []vspec{{"2", 20, "approved", "team"}, {"3", 30, "retired", "team"}, {"4", 40, "approved", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	got = resolveScene(sc, plain, runOf(sc, "3", plain))
	if got.Outcome != OutcomeUse || got.Version != "2" {
		t.Fatalf("%+v", got)
	}
	// the twin: when 3 need not stop, the blind newer version 4 makes the answer Unknown, and nothing is moved
	sc = buildScene(t, []vspec{{"2", 20, "approved", "team"}, {"3", 30, "approved", "team"}, {"4", 40, "approved", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveScene(sc, plain, runOf(sc, "3", plain)); got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
	// ... and the same with 4 loaded and judged: the agent moves forward
	sc = buildScene(t, []vspec{{"3", 30, "approved", "team"}, {"4", 40, "approved", "far"}}, []string{teamNS, platformNS}, api.ModeSelf, false, 0)
	_ = sc // the server is absent in a loaded namespace: 4 is stopped (not found), so 3 stays
	if got := resolveScene(sc, plain, runOf(sc, "3", plain)); got.Outcome == OutcomeRefused || got.Outcome == OutcomeUnknown || got.Version != "3" {
		t.Fatalf("%+v", got)
	}
}

func TestAChangedReferenceToABlindVersionStillAppliesTheStopOfThePreviousOne(t *testing.T) {
	pinned := func(v string) Reference { return Reference{Namespace: teamNS, Name: "lookup", Version: v} }
	sc := buildScene(t, []vspec{{"3", 30, "retired", "team"}, {"4", 40, "approved", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := resolveScene(sc, pinned("4"), runOf(sc, "3", pinned("3")))
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("%+v", got)
	}
	// the control: unchanged, pinned to the retired version
	got = resolveScene(sc, pinned("3"), runOf(sc, "3", pinned("3")))
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("%+v", got)
	}
	// the twin: the previous version need not stop, so the change to the blind version is Unknown and nothing moves
	sc = buildScene(t, []vspec{{"3", 30, "approved", "team"}, {"4", 40, "approved", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveScene(sc, pinned("4"), runOf(sc, "3", pinned("3"))); got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
}

func TestANewAgentThatNamesABlindVersionIsUnknown(t *testing.T) {
	sc := buildScene(t, []vspec{{"3", 30, "approved", "team"}, {"4", 40, "approved", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := Resolve(ResolveInput{Ref: Reference{Namespace: teamNS, Name: "lookup", Version: "4"}, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, New: true})
	if got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
}

func TestABlindVersionThatIsOlderThanWhatRunsChangesNothing(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	// 3 runs and is a draft again (no counting approval): nothing is served; 2 is blind and older, so it is no reason to wait
	sc := buildScene(t, []vspec{{"2", 20, "approved", "far"}, {"3", 30, "draft", "team"}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := resolveScene(sc, plain, runOf(sc, "3", plain))
	if got.Outcome != OutcomeKeep || got.Version != "3" {
		t.Fatalf("%+v", got)
	}
	// the twin: the same blind version, newer than what runs, is a reason to wait
	sc = buildScene(t, []vspec{{"2", 20, "draft", "team"}, {"3", 30, "approved", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveScene(sc, plain, runOf(sc, "2", plain)); got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
}

// ---- the namespace being evaluated is always loaded -------------------------------------------------------------------

func TestTheNamespaceUnderEvaluationAlwaysCountsAsLoaded(t *testing.T) {
	srv := serverVersion("vulndb", "1", author, 0)
	p := profileVersion("lookup", "1", author, 10, pin(teamNS, srv))
	missing := func(pins []PinResult) bool {
		return len(pins) == 1 && pins[0].Stop && pins[0].Code == CodeReferenceNotFound && !pins[0].Unknown
	}
	// EvaluateItem, LoadedNamespaces unset: the server is absent from this namespace, which is loaded
	it := EvaluateItem(ItemInput{Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolProfileKind, Name: "lookup", Exists: true, Versions: []Version{p}})
	if !missing(it.Versions[0].Pins) {
		t.Fatalf("EvaluateItem: %+v", it.Versions[0].Pins)
	}
	// EvaluateNamespace, both unset
	r := EvaluateNamespace(NamespaceInput{Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, ToolProfiles: []Item{{Name: "lookup"}}, Versions: []Version{p}})
	if !missing(r.ToolProfiles[0].Versions[0].Pins) {
		t.Fatalf("EvaluateNamespace: %+v", r.ToolProfiles[0].Versions[0].Pins)
	}
	// the twin: another namespace that is not listed stays unknown
	far := serverVersion("shared", "1", author, 0)
	p2 := profileVersion("lookup", "2", author, 10, pin(platformNS, far))
	it = EvaluateItem(ItemInput{Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolProfileKind, Name: "lookup", Exists: true, Versions: []Version{p2}})
	if !it.Versions[0].Pins[0].Unknown {
		t.Fatalf("%+v", it.Versions[0].Pins)
	}
}
