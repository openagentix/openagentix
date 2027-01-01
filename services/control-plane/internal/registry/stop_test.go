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
	pin2    string // an optional second pin, same words
}

type scene struct {
	item     ItemResult
	policy   Policy
	versions map[string]Version
}

func deniedURL() string { return "https://denied.example/mcp" }

// sceneOpt: the phase of the namespace and the memory of stops (by version string) the scene is evaluated with.
type sceneOpt struct {
	terminating, unknown bool
	stopped              map[string]string
}

func buildScene(t *testing.T, specs []vspec, loaded []string, mode string, known bool, strictFrom int) *scene {
	return buildSceneOpt(t, specs, loaded, mode, known, strictFrom, sceneOpt{})
}

func buildSceneOpt(t *testing.T, specs []vspec, loaded []string, mode string, known bool, strictFrom int, opt sceneOpt) *scene {
	t.Helper()
	pol := Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://denied.example"}}
	team := serverVersion("vulndb", "1", author, 0)
	retiredSrv := serverVersion("oldsrv", "1", author, 0)
	denied := serverVersionSpec(func() api.ToolServerVersionSpec {
		s := serverSpec("badsrv", "1", author)
		s.Source.Remote.URL = deniedURL()
		return s
	}(), 0)
	far := serverVersion("shared", "1", "system:serviceaccount:platform:helm", 0)
	n := ns(mode)
	n.Terminating, n.TerminatingUnknown = opt.terminating, opt.unknown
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
	// server versions that must stop, in the platform namespace and by other causes (ADR 0033 Amendment 6, point 8): the pin rule carries the reason
	platOld := serverVersion("platold", "1", "system:serviceaccount:platform:helm", 0)
	platTerm := serverVersion("platterm", "1", "system:serviceaccount:platform:helm", 0)
	platDeny := serverVersion("platdeny", "1", "system:serviceaccount:platform:helm", 0)
	teamUnlisted := serverVersion("unlisted", "1", author, 0)
	pn := ns(mode)
	pn.Name = platformNS
	allow := append([]string{"https://mcp.platold.example", "https://mcp.platterm.example", "https://mcp.platdeny.example"}, testAllow...)
	polPlat := Policy{AllowOrigins: allow}
	for _, sv := range []struct {
		v   Version
		n   Namespace
		ns  string
		pol Policy
		aps []Approval
	}{
		{platOld, pn, platformNS, polPlat, []Approval{approval("o", 1, platOld, api.StateApproved, other), approval("or", 2, platOld, api.StateRetired, other)}},
		{platTerm, func() Namespace { x := pn; x.Terminating = true; return x }(), platformNS, polPlat, []Approval{approval("t", 1, platTerm, api.StateApproved, other)}},
		{platDeny, pn, platformNS, Policy{AllowOrigins: allow, DenyOrigins: []string{"https://mcp.platdeny.example"}}, []Approval{approval("d", 1, platDeny, api.StateApproved, other)}},
		{teamUnlisted, n, teamNS, Policy{AllowOrigins: testAllow}, []Approval{approval("u", 1, teamUnlisted, api.StateApproved, other)}},
	} {
		item, _ := splitObjectName(sv.v.Name)
		r := EvaluateItem(ItemInput{Namespace: sv.n, PlatformNamespace: platformNS, Policy: sv.pol, Kind: api.ToolServerKind, Name: item, Exists: true, Versions: []Version{sv.v}, Approvals: sv.aps})
		servers[ServerKey{sv.ns, sv.v.Name}] = r.Versions[0]
	}
	pins := map[string]Version{"team": team, "retiredServer": retiredSrv, "deniedServer": denied, "platRetired": platOld, "platTerminating": platTerm, "platDenied": platDeny, "teamUnlisted": teamUnlisted}
	pinNS := map[string]string{"platRetired": platformNS, "platTerminating": platformNS, "platDenied": platformNS}
	sc := &scene{policy: pol, versions: map[string]Version{}}
	var vs []Version
	var aps []Approval
	known2 := map[KnownKey]bool{}
	stopped2 := map[KnownKey]string{}
	for _, s := range specs {
		mk := func(kind string) api.ProfileServer {
			if kind == "far" {
				return pin(platformNS, far)
			}
			if kind == "" {
				return pin(teamNS, team)
			}
			if ns, ok := pinNS[kind]; ok {
				return pin(ns, pins[kind])
			}
			return pin(teamNS, pins[kind])
		}
		list := []api.ProfileServer{mk(s.pin)}
		if s.pin2 != "" {
			list = append(list, mk(s.pin2))
		}
		v := profileVersion("lookup", s.ver, author, s.created, list...)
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
		if m := opt.stopped[s.ver]; m != "" {
			stopped2[KnownKey{v.Kind, v.Name, hashOf(v)}] = m
		}
	}
	sc.item = EvaluateItem(ItemInput{Namespace: n, PlatformNamespace: platformNS, Policy: pol, Now: at(1000), Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: vs, Approvals: aps, Known: known2, Stopped: stopped2, Servers: servers, LoadedNamespaces: loaded})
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
	seen := map[string]int{}
	for i := 0; i < cases; i++ {
		// the running version R is stopped by construction, in one of eleven ways; the sixth is that its object is gone (ADR 0033 Amendment 6, point 2) and the seventh that its namespace is being deleted
		cause := []struct {
			state, pin, pin2, code string
			gone                   bool
			term                   bool
		}{
			{"retired", "team", "", CodeToolRetired, false, false}, {"approved", "deniedServer", "", CodeToolBlocked, false, false}, {"approved", "retiredServer", "", CodeToolRetired, false, false},
			{"retired", "team", "far", CodeToolRetired, false, false}, {"approved", "retiredServer", "far", CodeToolRetired, false, false}, {"", "", "", CodeReferenceNotFound, true, false},
			{"approved", "team", "", CodeNamespaceTerminating, false, true}, // the namespace is being deleted (ADR 0033 Amendment 6, point 8)
			// a pinned server version that must stop, in the platform namespace and by each cause
			{"approved", "platRetired", "", CodeToolRetired, false, false}, {"approved", "platTerminating", "", CodeNamespaceTerminating, false, false},
			{"approved", "platDenied", "", CodeToolBlocked, false, false}, {"approved", "teamUnlisted", "", CodeToolBlocked, false, false},
		}[rnd.Intn(11)]
		var specs []vspec
		if !cause.gone {
			specs = []vspec{{ver: "5", created: 50, state: cause.state, pin: cause.pin, pin2: cause.pin2}}
		}
		judged := map[string]vspec{} // the versions that are approved or deprecated with every pin fine: the only ones that can be served
		for k, ver := range []string{"1", "2", "3", "4", "6", "7", "8"} {
			if rnd.Intn(3) == 0 {
				continue
			}
			created := 10 + k*3
			if ver > "5" {
				created = 60 + k*3
			}
			sp := vspec{ver: ver, created: created, state: others[rnd.Intn(len(others))], pin: "team"}
			switch rnd.Intn(5) {
			case 0:
				sp.pin = "far"
			case 1:
				sp.pin2 = []string{"far", "retiredServer"}[rnd.Intn(2)]
			}
			specs = append(specs, sp)
			if !cause.term && (sp.state == "approved" || sp.state == "deprecated") && sp.pin == "team" && sp.pin2 == "" {
				judged[ver] = sp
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
		sc := buildSceneOpt(t, specs, loaded, mode, rnd.Intn(2) == 0, strictFrom, sceneOpt{terminating: cause.term})
		r5 := sc.item.Version("lookup.5")
		if cause.gone && r5 != nil || !cause.gone && (r5 == nil || r5.KeepRunning.Allowed) {
			t.Fatalf("case %d: the scene is wrong, version 5 must be stopped (or gone) by construction: %+v", i, r5)
		}
		hash := []string{"", "sha256:" + strings.Repeat("e", 64)}[rnd.Intn(2)]
		if !cause.gone && rnd.Intn(3) == 0 {
			hash = sc.hash("5")
		}
		plain := Reference{Namespace: teamNS, Name: "lookup"}
		pinned := func(v string) Reference { return Reference{Namespace: teamNS, Name: "lookup", Version: v} }
		var ref, runRef Reference
		allow := []string{"*"}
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
		if ref != runRef && rnd.Intn(5) == 0 { // changed to a reference the allow-list does not admit
			allow = []string{"other/*"}
		}
		changed := ref != runRef
		in := ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: allow, Profile: &sc.item, RunningProfile: &sc.item,
			Running: &Running{Ref: runRef, Profile: "lookup", Version: "5", Hash: hash}, RunningGone: cause.gone}
		got := Resolve(in)
		newAgent := in
		newAgent.New, newAgent.Running = true, nil
		fresh := Resolve(newAgent)
		desc := fmt.Sprintf("case %d: gone=%v cause=%s hash=%q ref=%+v run=%+v allow=%v loaded=%v mode=%s specs=%+v -> %s %s %s (%s)", i, cause.gone, cause.pin+"/"+cause.state, hash, ref, runRef, allow, loaded, mode, specs, got.Outcome, got.Version, got.Code, got.Message)
		// classes that must occur
		if changed {
			seen["changed"]++
		}
		if allow[0] != "*" {
			seen["narrowed or gated"]++
		}
		if cause.pin == "retiredServer" || cause.pin == "deniedServer" || strings.HasPrefix(cause.pin, "plat") || cause.pin == "teamUnlisted" {
			seen["server-pin stop"]++
		}
		if cause.gone {
			seen["gone"]++
			if changed {
				seen["gone and changed"]++
			}
		}
		if cause.pin2 == "far" && !contains(loaded, platformNS) {
			seen["stop plus own unknown pin"]++
		}
		for ver, sp := range specs2(specs) {
			if ver > "5" && sp.pin == "far" && sp.state == "approved" && !contains(loaded, platformNS) {
				seen["blind newer"]++
				break
			}
		}
		switch got.Outcome {
		case OutcomeRefused:
			if got.Code != cause.code {
				t.Fatalf("%s\nthe stop's code is %s", desc, cause.code)
			}
		case OutcomeUse:
			if changed {
				// a changed reference gets exactly what a new agent with that reference gets
				if fresh.Outcome != OutcomeUse || fresh.Version != got.Version || fresh.Hash != got.Hash {
					t.Fatalf("%s\na new agent with this reference gets %s %s", desc, fresh.Outcome, fresh.Version)
				}
				break
			}
			// unchanged: only the version the profile serves now, which must be judged, counting and have all its pins fine
			if ref.Version != "" || allow[0] != "*" {
				t.Fatalf("%s\na pinned or narrowed agent never moves", desc)
			}
			newest := ""
			for ver, sp := range judged {
				if newest == "" || sp.created > judged[newest].created {
					newest = ver
				}
			}
			if got.Version != newest {
				t.Fatalf("%s\nthe profile serves %q now", desc, newest)
			}
			if judged[newest].state == "deprecated" {
				seen["deprecated served"]++
				if got.Current || got.Code != CodeDeprecated {
					t.Fatalf("%s\na deprecated fallback is marked not current and says Deprecated", desc)
				}
			}
		default:
			t.Fatalf("%s\na stop is never kept, never unknown, never a wait", desc)
		}
	}
	for _, class := range []string{"changed", "narrowed or gated", "server-pin stop", "stop plus own unknown pin", "blind newer", "deprecated served", "gone", "gone and changed"} {
		if seen[class] == 0 {
			t.Errorf("the class %q never occurred", class)
		}
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func specs2(l []vspec) map[string]vspec {
	m := map[string]vspec{}
	for _, s := range l {
		m[s.ver] = s
	}
	return m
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
	sc := buildScene(t, []vspec{{"3", 30, "retired", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := resolveScene(sc, plain, runOf(sc, "3", plain))
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("no judged version to fall back to: %+v", got)
	}
	// with a judged older version the agent moves to it
	sc = buildScene(t, []vspec{{"2", 20, "approved", "team", ""}, {"3", 30, "retired", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	got = resolveScene(sc, plain, runOf(sc, "3", plain))
	if got.Outcome != OutcomeUse || got.Version != "2" {
		t.Fatalf("%+v", got)
	}
	// the twin: when 3 need not stop, the blind newer version 4 makes the answer Unknown, and nothing is moved
	sc = buildScene(t, []vspec{{"2", 20, "approved", "team", ""}, {"3", 30, "approved", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveScene(sc, plain, runOf(sc, "3", plain)); got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
	// ... and the same with 4 loaded and judged: the agent moves forward
	sc = buildScene(t, []vspec{{"3", 30, "approved", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS, platformNS}, api.ModeSelf, false, 0)
	_ = sc // the server is absent in a loaded namespace: 4 is stopped (not found), so 3 stays
	if got := resolveScene(sc, plain, runOf(sc, "3", plain)); got.Outcome == OutcomeRefused || got.Outcome == OutcomeUnknown || got.Version != "3" {
		t.Fatalf("%+v", got)
	}
}

func TestAChangedReferenceToABlindVersionStillAppliesTheStopOfThePreviousOne(t *testing.T) {
	pinned := func(v string) Reference { return Reference{Namespace: teamNS, Name: "lookup", Version: v} }
	sc := buildScene(t, []vspec{{"3", 30, "retired", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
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
	sc = buildScene(t, []vspec{{"3", 30, "approved", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveScene(sc, pinned("4"), runOf(sc, "3", pinned("3"))); got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
}

func TestANewAgentThatNamesABlindVersionIsUnknown(t *testing.T) {
	sc := buildScene(t, []vspec{{"3", 30, "approved", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := Resolve(ResolveInput{Ref: Reference{Namespace: teamNS, Name: "lookup", Version: "4"}, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, New: true})
	if got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
}

func TestABlindVersionThatIsOlderThanWhatRunsChangesNothing(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	// 3 runs and is a draft again (no counting approval): nothing is served; 2 is blind and older, so it is no reason to wait
	sc := buildScene(t, []vspec{{"2", 20, "approved", "far", ""}, {"3", 30, "draft", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := resolveScene(sc, plain, runOf(sc, "3", plain))
	if got.Outcome != OutcomeKeep || got.Version != "3" {
		t.Fatalf("%+v", got)
	}
	// the twin: the same blind version, newer than what runs, is a reason to wait
	sc = buildScene(t, []vspec{{"2", 20, "draft", "team", ""}, {"3", 30, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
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
	it := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolProfileKind, Name: "lookup", Exists: true, Versions: []Version{p}})
	if !missing(it.Versions[0].Pins) {
		t.Fatalf("EvaluateItem: %+v", it.Versions[0].Pins)
	}
	// EvaluateNamespace, both unset
	r := EvaluateNamespace(NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, ToolProfiles: []Item{{Name: "lookup"}}, Versions: []Version{p}})
	if !missing(r.ToolProfiles[0].Versions[0].Pins) {
		t.Fatalf("EvaluateNamespace: %+v", r.ToolProfiles[0].Versions[0].Pins)
	}
	// the twin: another namespace that is not listed stays unknown
	far := serverVersion("shared", "1", author, 0)
	p2 := profileVersion("lookup", "2", author, 10, pin(platformNS, far))
	it = EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolProfileKind, Name: "lookup", Exists: true, Versions: []Version{p2}})
	if !it.Versions[0].Pins[0].Unknown {
		t.Fatalf("%+v", it.Versions[0].Pins)
	}
}

// ---- the closing round -----------------------------------------------------------------------------------------------

// a second cache for the reference: the profile the reference names is not the profile the agent runs from
func resolveTwo(runScene, refScene *scene, ref Reference, run *Running, allow ...string) Resolution {
	if len(allow) == 0 {
		allow = []string{"*"}
	}
	return Resolve(ResolveInput{Ref: ref, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS, "team-b"}, Allow: allow, Profile: &refScene.item, RunningProfile: &runScene.item, Running: run})
}

func TestAStopAndAChangedReferenceGiveWhatANewAgentGets(t *testing.T) {
	pinned5 := Reference{Namespace: teamNS, Name: "lookup", Version: "5"}
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	runScene := buildScene(t, []vspec{{"5", 50, "retired", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	run := runOf(runScene, "5", pinned5)
	// the new reference names a profile that has only a deprecated version: a new agent is refused, so the stopped agent stops
	depOnly := buildScene(t, []vspec{{"4", 40, "deprecated", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	newAgent := Resolve(ResolveInput{Ref: plain, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &depOnly.item, New: true})
	if newAgent.Outcome != OutcomeRefused || newAgent.Code != CodeDeprecated {
		t.Fatalf("the new agent: %+v", newAgent)
	}
	got := resolveTwo(runScene, depOnly, plain, run)
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("%+v", got)
	}
	if !strings.Contains(got.Message, "deprecated") { // item 7: the stop keeps the reason the change was refused
		t.Fatalf("the message does not keep the reason of the refusal: %s", got.Message)
	}
	// the twin: an approved version on the other profile is what a new agent gets, so the agent moves to it
	okScene := buildScene(t, []vspec{{"4", 40, "approved", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	got = resolveTwo(runScene, okScene, plain, run)
	if got.Outcome != OutcomeUse || got.Version != "4" || got.Code != CodeAccepted {
		t.Fatalf("%+v", got)
	}
	// the pinned variant, reference unchanged: stop
	got = resolveTwo(runScene, runScene, pinned5, run)
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("%+v", got)
	}
}

func TestADeprecatedFallbackIsMarkedAndSaysWhy(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	sc := buildScene(t, []vspec{{"4", 40, "deprecated", "team", ""}, {"5", 50, "retired", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := resolveScene(sc, plain, runOf(sc, "5", plain))
	if got.Outcome != OutcomeUse || got.Version != "4" || got.Current || got.Code != CodeDeprecated || strings.Contains(got.Message, "is approved") ||
		!strings.Contains(got.Message, "deprecated") || !strings.Contains(got.Message, "newer") {
		t.Fatalf("%+v", got)
	}
}

func TestTheStoppedVersionOfAnotherProfileIsNotItsOwnFallback(t *testing.T) {
	runScene := buildScene(t, []vspec{{"5", 50, "retired", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	other := buildScene(t, []vspec{{"5", 50, "approved", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	from := Reference{Namespace: teamNS, Name: "lookup"}
	to := Reference{Namespace: "team-b", Name: "lookup"}
	// team-b/lookup.5 is not team-a/lookup.5: a new agent gets it, so the agent moves
	got := resolveTwo(runScene, other, to, runOf(runScene, "5", from))
	if got.Outcome != OutcomeUse || got.Version != "5" || got.Namespace != "team-b" {
		t.Fatalf("%+v", got)
	}
	// the same item and version is never its own fallback
	got = resolveTwo(runScene, runScene, from, runOf(runScene, "5", from))
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("%+v", got)
	}
}

// The caller gives two copies of the same item, one for what runs and one for the reference. When the two disagree (one copy is older),
// the stop known from one copy wins: a change of the reference never hands the stopped version back.
func TestAChangedReferenceNeverHandsTheStoppedVersionBack(t *testing.T) {
	runScene := buildScene(t, []vspec{{"5", 50, "retired", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	older := buildScene(t, []vspec{{"5", 50, "approved", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	pinned := Reference{Namespace: teamNS, Name: "lookup", Version: "5"}
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	for name, c := range map[string]struct{ from, to Reference }{
		"a pin on 5 to no pin": {pinned, plain},
		"no pin to a pin on 5": {plain, pinned},
	} {
		got := resolveTwo(runScene, older, c.to, runOf(runScene, "5", c.from))
		if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// the twin: the older copy serves another version, which a new agent would get, so the agent moves to it
	older = buildScene(t, []vspec{{"5", 50, "approved", "team", ""}, {"6", 60, "approved", "team", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveTwo(runScene, older, plain, runOf(runScene, "5", pinned)); got.Outcome != OutcomeUse || got.Version != "6" {
		t.Errorf("%+v", got)
	}
}

func TestAKnownStopIsNotHiddenByTheRunningVersionsOwnUnknownPin(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	sc := buildScene(t, []vspec{{"5", 50, "approved", "retiredServer", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	if !hasUnknownPin(sc.item.Version("lookup.5")) {
		t.Fatal("the scene must hold an unknown pin")
	}
	got := resolveScene(sc, plain, runOf(sc, "5", plain))
	if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
		t.Fatalf("%+v", got)
	}
	// the twin: with no stop known, the unknown pin is Unknown and nothing changes
	sc = buildScene(t, []vspec{{"5", 50, "approved", "team", "far"}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveScene(sc, plain, runOf(sc, "5", plain)); got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
}

func TestANewerVersionWithoutACountingApprovalIsNeverAYes(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	// 4 is a draft that pins a server in a namespace that is not loaded: it has no counting approval, so it is not a reason to wait and not a target
	sc := buildScene(t, []vspec{{"3", 30, "approved", "team", ""}, {"4", 40, "draft", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	got := resolveScene(sc, plain, runOf(sc, "3", plain))
	if got.Outcome != OutcomeUse || got.Version != "3" {
		t.Fatalf("%+v", got)
	}
	// the twin: the same version with an approval that counts is a version that cannot be judged, so the answer is Unknown
	sc = buildScene(t, []vspec{{"3", 30, "approved", "team", ""}, {"4", 40, "approved", "far", ""}}, []string{teamNS}, api.ModeSelf, false, 0)
	if got := resolveScene(sc, plain, runOf(sc, "3", plain)); got.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", got)
	}
}
