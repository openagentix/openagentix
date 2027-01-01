package registry

import (
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// Second round of hardening after review (ADR 0033 Amendment 3).

func rr(item *ItemResult, ref Reference, run *Running) ResolveInput {
	in := input(item)
	in.Ref, in.New, in.Running = ref, false, run
	return in
}

// ---- R1: a stop never depends on the running hash -----------------------------------------------------------------

func TestR1AStopNeverDependsOnTheRunningHash(t *testing.T) {
	plain := Reference{Namespace: teamNS, Name: "lookup"}
	pinned := func(v string) Reference { return Reference{Namespace: teamNS, Name: "lookup", Version: v} }
	retired := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "retired"}, pv{"3", 30, "draft"})
	blocked := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example"}}, false, pv{"1", 10, "approved"})
	for _, h := range []struct{ name, hash string }{{"empty", ""}, {"wrong", "sha256:" + strings.Repeat("e", 64)}, {"right", "right"}} {
		hashOfRunning := func(item *ItemResult, ver string) string {
			if h.hash == "right" {
				return item.Version("lookup." + ver).Hash
			}
			return h.hash
		}
		// unchanged reference
		got := Resolve(rr(retired, pinned("2"), &Running{Ref: pinned("2"), Profile: "lookup", Version: "2", Hash: hashOfRunning(retired, "2")}))
		if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
			t.Errorf("unchanged, retired, %s hash: %+v", h.name, got)
		}
		// unpinned: the only version is retired
		only2 := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"2", 20, "retired"})
		got = Resolve(rr(only2, plain, &Running{Ref: plain, Profile: "lookup", Version: "2", Hash: hashOfRunning(only2, "2")}))
		if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
			t.Errorf("unpinned, retired, %s hash: %+v", h.name, got)
		}
		got = Resolve(rr(blocked, plain, &Running{Ref: plain, Profile: "lookup", Version: "1", Hash: hashOfRunning(blocked, "1")}))
		if got.Outcome != OutcomeRefused || got.Code != CodeToolBlocked {
			t.Errorf("unchanged, blocked, %s hash: %+v", h.name, got)
		}
		// changed reference: the new one names a draft, the old one is retired
		got = Resolve(rr(retired, pinned("3"), &Running{Ref: pinned("2"), Profile: "lookup", Version: "2", Hash: hashOfRunning(retired, "2")}))
		if got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
			t.Errorf("changed, retired, %s hash: %+v", h.name, got)
		}
		// narrowing: the allow list no longer admits the reference
		in := rr(retired, pinned("2"), &Running{Ref: pinned("2"), Profile: "lookup", Version: "2", Hash: hashOfRunning(retired, "2")})
		in.Allow = []string{"other/*"}
		if got := Resolve(in); got.Outcome != OutcomeRefused || got.Code != CodeToolRetired {
			t.Errorf("narrowed, retired, %s hash: %+v", h.name, got)
		}
	}
	// the refusing twin: a version that need not stop. Empty hash is Unknown, a wrong one HashMismatch, the right one is kept.
	ok := Resolve(rr(retired, pinned("1"), &Running{Ref: pinned("1"), Profile: "lookup", Version: "1", Hash: retired.Version("lookup.1").Hash}))
	if ok.Outcome != OutcomeUse || ok.Version != "1" {
		t.Fatalf("%+v", ok)
	}
	if g := Resolve(rr(retired, pinned("1"), &Running{Ref: pinned("1"), Profile: "lookup", Version: "1"})); g.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", g)
	}
	if g := Resolve(rr(retired, pinned("1"), &Running{Ref: pinned("1"), Profile: "lookup", Version: "1", Hash: "sha256:" + strings.Repeat("e", 64)})); g.Code != CodeHashMismatch {
		t.Fatalf("%+v", g)
	}
}

// ---- R5: the mode date grandfathers only objects with a creation time ---------------------------------------------

func TestR5ZeroCreationTimesAreNeverGrandfathered(t *testing.T) {
	n := ns(api.ModeTwoPerson)
	n.StrictFrom = at(100)
	v := serverVersion("vulndb", "1", author, 10)
	a := approval("own", 20, v, api.StateApproved, author)
	if got := only(t, evalServer(n, Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{a})); got.State != api.StateApproved {
		t.Fatal("twin: both dated before the date must count under self")
	}
	vz := v
	vz.Created = zeroTime()
	az := a
	az.Created = zeroTime()
	for name, c := range map[string]struct {
		v Version
		a Approval
	}{"zero version time": {vz, a}, "zero approval time": {v, az}, "both zero": {vz, az}} {
		c.a.Spec.Subject.Name = c.v.Name
		got := only(t, evalServer(n, Policy{AllowOrigins: testAllow}, []Version{c.v}, []Approval{c.a}))
		if got.State == api.StateApproved || approvalByName(got, "own").Code != CodeSelfApproval {
			t.Errorf("%s: %s", name, got.State)
		}
	}
	// a date in the future grandfathers everything created before it: the date is a promise that self lasts until then
	future := ns(api.ModeTwoPerson)
	future.StrictFrom = at(100000)
	if got := only(t, evalServer(future, Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{a})); got.State != api.StateApproved {
		t.Fatal("a date in the future means self until that date")
	}
}

// ---- R3: a deny list entry without a normal form is reported -----------------------------------------------------

func TestR3InvalidDenyEntriesAreReportedAndTheValidOnesStillWork(t *testing.T) {
	pol := Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://evil.example", "evil.example", "*.evil.example", "https://b\u00fccher.example", "https://010.0.0.1", "HTTPS://Fine.Example:443"}}
	bad := InvalidDenyEntries(pol)
	var got []string
	for _, b := range bad {
		if b.Reason == "" || b.List != "denyOrigins" {
			t.Errorf("%+v", b)
		}
		got = append(got, b.Entry)
	}
	sort.Strings(got)
	want := []string{"*.evil.example", "evil.example", "https://010.0.0.1", "https://b\u00fccher.example"}
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q want %q", got, want)
	}
	if len(InvalidDenyEntries(Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://evil.example", "http://[::1]:8080"}})) != 0 {
		t.Fatal("valid entries are not reported")
	}
	// the evaluation carries them and keeps using the valid entries
	v := serverVersion("vulndb", "1", author, 1)
	spec := serverSpec("vulndb", "1", author)
	spec.Source.Remote.URL = "https://evil.example/mcp"
	v = serverVersionSpec(spec, 1)
	r := EvaluateItem(ItemInput{Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Policy: pol, Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: []Version{v}})
	if !r.Versions[0].Blocked || len(r.PolicyProblems) != 4 {
		t.Fatalf("blocked=%v problems=%d", r.Versions[0].Blocked, len(r.PolicyProblems))
	}
	nr := EvaluateNamespace(NamespaceInput{Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Policy: pol})
	if len(nr.PolicyProblems) != 4 {
		t.Fatalf("%d", len(nr.PolicyProblems))
	}
}

// ---- R4: a namespace that is not loaded is Unknown, an absent object in a loaded one is not found ----------------

func r4Item(t *testing.T, loaded []string, pinNS string) (ItemResult, Version) {
	t.Helper()
	srv := serverVersion("shared", "1", "system:serviceaccount:platform:helm", 0)
	p := profileVersion("lookup", "1", author, 10, pin(pinNS, srv))
	it := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: []Version{p}, Approvals: []Approval{approval("p", 11, p, api.StateApproved, other)}, LoadedNamespaces: loaded})
	return it, p
}

func TestR4APinInAnUnloadedNamespaceIsUnknownNotAStop(t *testing.T) {
	it, p := r4Item(t, []string{teamNS}, platformNS)
	v := it.Version(p.Name)
	if v.Pins[0].Stop || v.Pins[0].OK || !v.Pins[0].Unknown || v.Pins[0].Code != CodeUnknown || !v.KeepRunning.Allowed || v.NewUse.Allowed || it.Served != "" {
		t.Fatalf("%+v keep=%+v", v.Pins[0], v.KeepRunning)
	}
	run := &Running{Ref: lookupRef(), Profile: "lookup", Version: "1", Hash: v.Hash}
	if r := Resolve(resolveIn(&it, run, false)); r.Outcome != OutcomeUnknown || r.Code != CodeUnknown {
		t.Fatalf("running: %+v", r)
	}
	if r := Resolve(resolveIn(&it, nil, true)); r.Outcome != OutcomeUnknown {
		t.Fatalf("new: %+v", r)
	}
	// a changed definition does not fall back on a guess either
	in := resolveIn(&it, run, false)
	in.Ref.Version = "1"
	in.Running = &Running{Ref: lookupRef(), Profile: "lookup", Version: "1", Hash: v.Hash}
	if r := Resolve(in); r.Outcome != OutcomeUnknown {
		t.Fatalf("pinned: %+v", r)
	}
}

func TestR4AnAbsentObjectInALoadedNamespaceStaysNotFound(t *testing.T) {
	it, p := r4Item(t, []string{teamNS, platformNS}, platformNS)
	v := it.Version(p.Name)
	if !v.Pins[0].Stop || v.Pins[0].Code != CodeReferenceNotFound || v.Pins[0].Unknown {
		t.Fatalf("%+v", v.Pins[0])
	}
	if r := Resolve(resolveIn(&it, nil, true)); r.Outcome == OutcomeUnknown || r.Code != CodeReferenceNotFound && r.Code != CodeToolRetired {
		t.Fatalf("new: %+v", r)
	}
}

func TestR4ANewerVersionWithAnUnknownPinMeansNotAnOlderOne(t *testing.T) {
	srv := serverVersion("vulndb", "1", author, 0)
	plat := serverVersion("shared", "1", "system:serviceaccount:platform:helm", 0)
	p1 := profileVersion("lookup", "1", author, 10, pin(teamNS, srv))
	p2 := profileVersion("lookup", "2", author, 20, pin(platformNS, plat))
	servers := serverResults(t, ns(api.ModeSelf), nil, []Version{srv}, []Approval{approval("s", 1, srv, api.StateApproved, other)})
	it := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: []Version{p1, p2}, Servers: servers, LoadedNamespaces: []string{teamNS},
		Approvals: []Approval{approval("a1", 11, p1, api.StateApproved, other), approval("a2", 21, p2, api.StateApproved, other)}})
	if r := Resolve(resolveIn(&it, nil, true)); r.Outcome != OutcomeUnknown {
		t.Fatalf("a new agent must not get version 1 while version 2 cannot be judged: %+v", r)
	}
}

// ---- R7: Known changes names and sentences, never an outcome --------------------------------------------------

func TestR7KnownNeverChangesAnOutcome(t *testing.T) {
	states := []string{"approved", "draft", "retired", "deprecated"}
	checked := 0
	for _, mode := range []string{api.ModeSelf, api.ModeTwoPerson} {
		for _, s1 := range states {
			for _, s2 := range states {
				for _, ownApproval := range []bool{false, true} {
					build := func(known bool) *ItemResult {
						srv := serverVersion("vulndb", "1", author, 1)
						in := NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(mode), PlatformNamespace: platformNS, Now: at(1000), ToolServers: []Item{{Name: "vulndb"}}, ToolProfiles: []Item{{Name: "lookup"}},
							Versions: []Version{srv}, Approvals: []Approval{approval("srv", 2, srv, api.StateApproved, other)}, Known: map[KnownKey]bool{}}
						for i, s := range []string{s1, s2} {
							ver := string(rune('1' + i))
							v := profileVersion("lookup", ver, author, 10*(i+1), pin(teamNS, srv))
							in.Versions = append(in.Versions, v)
							by := other
							if ownApproval {
								by = author
							}
							app := approval("a"+ver, 10*(i+1)+1, v, api.StateApproved, by)
							switch s {
							case "approved":
								in.Approvals = append(in.Approvals, app)
							case "deprecated":
								in.Approvals = append(in.Approvals, app, approval("d"+ver, 10*(i+1)+2, v, api.StateDeprecated, other))
							case "retired":
								in.Approvals = append(in.Approvals, app, approval("r"+ver, 10*(i+1)+2, v, api.StateRetired, other))
							}
							if known {
								in.Known[KnownKey{v.Kind, v.Name, hashOf(v)}] = true
							}
						}
						r := EvaluateNamespace(in)
						return &r.ToolProfiles[0]
					}
					with, without := build(true), build(false)
					refs := []Reference{{Namespace: teamNS, Name: "lookup"}, {Namespace: teamNS, Name: "lookup", Version: "1"}, {Namespace: teamNS, Name: "lookup", Version: "2"}}
					runs := []string{"", "1", "2"}
					for _, ref := range refs {
						for _, run := range runs {
							res := func(item *ItemResult) Resolution {
								in := rr(item, ref, nil)
								if run == "" {
									in.New = true
								} else {
									in.Running = &Running{Ref: ref, Profile: "lookup", Version: run, Hash: item.Version("lookup." + run).Hash}
								}
								return Resolve(in)
							}
							a, b := res(with), res(without)
							checked++
							if a.Outcome != b.Outcome || a.Version != b.Version || a.Hash != b.Hash {
								t.Errorf("mode=%s %s/%s own=%v ref=%+v run=%q: with Known %s %s, without %s %s", mode, s1, s2, ownApproval, ref, run, a.Outcome, a.Version, b.Outcome, b.Version)
							}
						}
					}
					if with.Served != without.Served {
						t.Errorf("served differs: %q %q", with.Served, without.Served)
					}
				}
			}
		}
	}
	if checked < 200 {
		t.Fatal(checked)
	}
	// and the named case: a new agent that names a lapsed version waits, with the way forward, as for a draft
	lapsed := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "lapsed"})
	in := input(lapsed)
	in.Ref.Version = "1"
	got := Resolve(in)
	if got.Outcome != OutcomeAwaiting || !strings.Contains(got.Message, api.RoleApprover) {
		t.Fatalf("%+v", got)
	}
}

// ---- R8: the strict readers know exactly the properties of the CRDs ---------------------------------------------

func crdSpecKeys(t *testing.T, file string) *node {
	t.Helper()
	if _, err := exec.LookPath("yq"); err != nil {
		if os.Getenv("CI") == "true" { // the CI job installs yq: a missing tool there is a failure, not a skip
			t.Fatal("yq is not installed, and the CI job must install it (hack/ci/install-tools.sh yq)")
		}
		t.Skip("yq not installed")
	}
	out, err := exec.Command("yq", "-c", ".spec.versions[0].schema.openAPIV3Schema.properties.spec", "../../crd/"+file).Output()
	if err != nil {
		t.Fatalf("yq: %v", err)
	}
	var schema map[string]any
	if err := json.Unmarshal(out, &schema); err != nil {
		t.Fatal(err)
	}
	var walk func(s map[string]any) *node
	walk = func(s map[string]any) *node {
		switch s["type"] {
		case "object":
			props, _ := s["properties"].(map[string]any)
			n := &node{keys: map[string]*node{}}
			for k, v := range props {
				n.keys[k] = walk(v.(map[string]any))
			}
			return n
		case "array":
			return &node{elem: walk(s["items"].(map[string]any))}
		}
		return leaf
	}
	return walk(schema)
}

func shapeDiffs(got, want *node) []string {
	var out []string
	var walk func(path string, got, want *node)
	walk = func(path string, got, want *node) {
		if (got.keys == nil) != (want.keys == nil) || (got.elem == nil) != (want.elem == nil) {
			out = append(out, path+": the kind of node differs")
			return
		}
		for k, w := range want.keys {
			g, ok := got.keys[k]
			if !ok {
				out = append(out, path+"."+k+": in the CRD, unknown to the strict reader (every version that uses it would be blocked)")
				continue
			}
			walk(path+"."+k, g, w)
		}
		for k := range got.keys {
			if _, ok := want.keys[k]; !ok {
				out = append(out, path+"."+k+": known to the strict reader, not in the CRD")
			}
		}
		if want.elem != nil {
			walk(path+"[]", got.elem, want.elem)
		}
	}
	walk("spec", got, want)
	sort.Strings(out)
	return out
}

func TestR8TheStrictReadersEqualTheCRDSchemas(t *testing.T) {
	for _, c := range []struct {
		file string
		got  *node
	}{{"toolserverversion.yaml", serverSpecShape}, {"toolprofileversion.yaml", profileSpecShape}} {
		for _, d := range shapeDiffs(c.got, crdSpecKeys(t, c.file)) {
			t.Errorf("%s %s", c.file, d)
		}
	}
}

// the comparison can fail: a reader with a property too few or too many is reported
func TestR8TheComparisonSeesADifference(t *testing.T) {
	probe := &testing.T{}
	_ = probe
	want := obj(map[string]*node{"a": leaf, "b": leaf})
	missing := obj(map[string]*node{"a": leaf})
	extra := obj(map[string]*node{"a": leaf, "b": leaf, "c": leaf})
	if d := shapeDiffs(missing, want); len(d) != 1 {
		t.Fatalf("%v", d)
	}
	if d := shapeDiffs(extra, want); len(d) != 1 {
		t.Fatalf("%v", d)
	}
	if d := shapeDiffs(want, want); len(d) != 0 {
		t.Fatalf("%v", d)
	}
}
