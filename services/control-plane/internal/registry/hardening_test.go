package registry

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// Hardening after review (ADR 0033 Amendment 3). Each test names the decision it holds.

func knownOf(vs ...Version) map[KnownKey]bool {
	k := map[KnownKey]bool{}
	for _, v := range vs {
		k[KnownKey{v.Kind, v.Name, hashOf(v)}] = true
	}
	return k
}

func serverResults(t *testing.T, n Namespace, known map[KnownKey]bool, sv []Version, aps []Approval) map[ServerKey]VersionResult {
	t.Helper()
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: sv, Approvals: aps, Known: known})
	m := map[ServerKey]VersionResult{}
	for _, v := range r.Versions {
		m[ServerKey{teamNS, v.Name}] = v
	}
	return m
}

func profileOf(n Namespace, known map[KnownKey]bool, servers map[ServerKey]VersionResult, vs []Version, aps []Approval) ItemResult {
	return EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: vs, Approvals: aps, Known: known, Servers: servers, LoadedNamespaces: []string{teamNS, platformNS}})
}

func lookupRef() Reference { return Reference{Namespace: teamNS, Name: "lookup"} }

func resolveIn(item *ItemResult, run *Running, isNew bool) ResolveInput {
	return ResolveInput{Ref: lookupRef(), PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: item, RunningProfile: item, Running: run, New: isNew}
}

func runs(item *ItemResult, ver string) *Running {
	return &Running{Ref: lookupRef(), Profile: "lookup", Version: ver, Hash: item.Version("lookup." + ver).Hash}
}

// ---- D1: nothing remembered is ever a reason for a yes ---------------------------------------------------------

func TestD1KnownNeverMakesADraftServedOrUsable(t *testing.T) {
	s1 := serverVersion("vulndb", "1", author, 0)
	servers := serverResults(t, ns(api.ModeSelf), nil, []Version{s1}, []Approval{approval("s1ok", 1, s1, api.StateApproved, author)})
	p3 := profileVersion("lookup", "3", author, 10, pin(teamNS, s1))
	p4 := profileVersion("lookup", "4", author, 20, pin(teamNS, s1)) // never approved
	aps := []Approval{approval("p3ok", 11, p3, api.StateApproved, author)}
	known := knownOf(p4)

	it := profileOf(ns(api.ModeSelf), known, servers, []Version{p3, p4}, aps)
	if it.ServedObject != "lookup.3" || it.Version("lookup.4").State != api.StateLapsed || it.Version("lookup.4").Served {
		t.Fatalf("served %s, state of 4: %s", it.ServedObject, it.Version("lookup.4").State)
	}
	// the refusing twin: without the memory, the same
	if it0 := profileOf(ns(api.ModeSelf), nil, servers, []Version{p3, p4}, aps); it0.ServedObject != "lookup.3" || it0.Version("lookup.4").State != api.StateDraft {
		t.Fatal("without Known the answer is the same except for the name of the state")
	}
	// a new agent gets 3
	r := Resolve(resolveIn(&it, nil, true))
	want(t, r, OutcomeUse, "3", CodeAccepted)
	// a running agent whose version 3 is retired is not moved onto the lapsed 4
	it2 := profileOf(ns(api.ModeSelf), known, servers, []Version{p3, p4}, append(aps, approval("p3ret", 30, p3, api.StateRetired, author)))
	r2 := Resolve(resolveIn(&it2, runs(&it2, "3"), false))
	if r2.Version == "4" || r2.Outcome != OutcomeRefused || r2.Code != CodeToolRetired {
		t.Fatalf("%+v", r2)
	}
	// a running agent whose version is not in the cache (partial cache) is not moved either
	r3 := Resolve(resolveIn(&it, &Running{Ref: lookupRef(), Profile: "lookup", Version: "9", Hash: "sha256:x"}, false))
	if r3.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", r3)
	}
}

func TestD1ADeprecatedDecisionNeedsACountingApprovedOneNow(t *testing.T) {
	s1 := serverVersion("vulndb", "1", author, 0)
	servers := serverResults(t, ns(api.ModeSelf), nil, []Version{s1}, []Approval{approval("s1ok", 1, s1, api.StateApproved, author)})
	p4 := profileVersion("lookup", "4", author, 20, pin(teamNS, s1))
	dep := approval("p4dep", 21, p4, api.StateDeprecated, author)
	for name, c := range map[string]struct {
		known map[KnownKey]bool
		state string
	}{"no memory": {nil, api.StateDraft}, "memory": {knownOf(p4), api.StateLapsed}} {
		it := profileOf(ns(api.ModeTwoPerson), c.known, servers, []Version{p4}, []Approval{dep})
		v := it.Version("lookup.4")
		if v.State != c.state || it.Served != "" || v.NewUse.Allowed {
			t.Fatalf("%s: %s served=%q", name, v.State, it.Served)
		}
	}
	// the twin: with a counting approval from a second person, the same decision deprecates and the version is served
	app := approval("p4ok", 22, p4, api.StateApproved, other)
	it := profileOf(ns(api.ModeTwoPerson), nil, servers, []Version{p4}, []Approval{dep, app})
	if it.Version("lookup.4").State != api.StateDeprecated || it.Served != "4" {
		t.Fatalf("%s %q", it.Version("lookup.4").State, it.Served)
	}
}

func TestD1KnownIsBoundToTheHash(t *testing.T) {
	old := serverVersion("vulndb", "2", author, 10)
	spec := serverSpec("vulndb", "2", author)
	spec.Source.Remote.URL = "https://other.example/mcp"
	recreated := serverVersionSpec(spec, 50)
	v := only(t, evalWithKnown(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{recreated}, nil, old))
	wantState(t, v, api.StateDraft, "")
	if v.Served {
		t.Fatal("served")
	}
	// the twin: the same memory about the same content names the state Lapsed
	wantState(t, only(t, evalWithKnown(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{old}, nil, old)), api.StateLapsed, "")
}

func TestD1APinToAServerVersionWithoutACountingApprovalIsNotUsableByANewAgent(t *testing.T) {
	s1 := serverVersion("vulndb", "1", author, 0) // never approved
	for _, known := range []map[KnownKey]bool{nil, knownOf(s1)} {
		servers := serverResults(t, ns(api.ModeTwoPerson), known, []Version{s1}, nil)
		p := profileVersion("lookup", "1", author, 10, pin(teamNS, s1))
		it := profileOf(ns(api.ModeTwoPerson), nil, servers, []Version{p}, []Approval{approval("ok", 11, p, api.StateApproved, other)})
		v := it.Version("lookup.1")
		if v.NewUse.Allowed || it.Served != "" {
			t.Fatalf("known=%v: %+v served=%q", known != nil, v.NewUse, it.Served)
		}
		r := Resolve(resolveIn(&it, nil, true))
		if r.Outcome != OutcomeAwaiting {
			t.Fatalf("%+v", r)
		}
		for _, s := range []string{api.RoleApprover, teamNS, "payments platform team"} { // the way forward is named (L4)
			if !strings.Contains(r.Message, s) {
				t.Errorf("%q does not name %q", r.Message, s)
			}
		}
		// agents that already run that profile version keep it: Keep never creates a gateway, it only refrains from removing one
		run := &Running{Ref: lookupRef(), Profile: "lookup", Version: "1", Hash: v.Hash}
		k := Resolve(resolveIn(&it, run, false))
		if k.Outcome != OutcomeKeep && k.Outcome != OutcomeUse || k.Version != "1" {
			t.Fatalf("an agent that runs it keeps it: %+v", k)
		}
	}
}

func TestD1KeepNeedsTheSameContent(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"})
	run := runs(item, "1")
	want(t, Resolve(resolveIn(item, run, false)), OutcomeUse, "1", CodeAccepted)
	run.Hash = "sha256:" + strings.Repeat("e", 64)
	if r := Resolve(resolveIn(item, run, false)); r.Outcome != OutcomeRefused || r.Code != CodeHashMismatch {
		t.Fatalf("%+v", r)
	}
	run.Hash = ""
	if r := Resolve(resolveIn(item, run, false)); r.Outcome != OutcomeUnknown {
		t.Fatalf("%+v", r)
	}
}

// ---- D2: forward only --------------------------------------------------------------------------------------------

func TestD2AnUnpinnedAgentMovesOnlyForward(t *testing.T) {
	s1 := serverVersion("vulndb", "1", author, 0)
	servers := serverResults(t, ns(api.ModeTwoPerson), nil, []Version{s1}, []Approval{approval("s1ok", 1, s1, api.StateApproved, other)})
	p3 := profileVersion("lookup", "3", author, 10, pin(teamNS, s1))
	p4 := profileVersion("lookup", "4", author, 20, pin(teamNS, s1, "query", "list"))
	// 3 approved by a second person; 4 self-approved, and the namespace is now two-person: 4 has no counting approval
	aps := []Approval{approval("p3ok", 11, p3, api.StateApproved, other), approval("p4ok", 21, p4, api.StateApproved, author)}
	it := profileOf(ns(api.ModeTwoPerson), nil, servers, []Version{p3, p4}, aps)
	r := Resolve(resolveIn(&it, runs(&it, "4"), false))
	if r.Version != "4" || r.Outcome != OutcomeKeep || r.Current {
		t.Fatalf("an agent on 4 must keep 4, not move back to 3: %+v", r)
	}
	// moving forward to a newer approved version
	it = profileOf(ns(api.ModeSelf), nil, servers, []Version{p3, p4}, aps)
	want(t, Resolve(resolveIn(&it, runs(&it, "3"), false)), OutcomeUse, "4", CodeAccepted)
	// never forward to a version that is only deprecated: it is not a new use
	apsDep := append([]Approval{}, aps...)
	apsDep = append(apsDep, approval("p4dep", 30, p4, api.StateDeprecated, other))
	it = profileOf(ns(api.ModeSelf), nil, servers, []Version{p3, p4}, apsDep)
	if r := Resolve(resolveIn(&it, runs(&it, "3"), false)); r.Version != "3" {
		t.Fatalf("an agent never moves onto a deprecated version: %+v", r)
	}
	// back only when its own version must stop
	apsRet := append([]Approval{}, aps...)
	apsRet = append(apsRet, approval("p4ret", 30, p4, api.StateRetired, other))
	it = profileOf(ns(api.ModeSelf), nil, servers, []Version{p3, p4}, apsRet)
	want(t, Resolve(resolveIn(&it, runs(&it, "4"), false)), OutcomeUse, "3", CodeAccepted)
}

func TestD2AnUnpinnedAgentNeverMovesOntoALapsedVersion(t *testing.T) {
	s1 := serverVersion("vulndb", "1", author, 0)
	servers := serverResults(t, ns(api.ModeSelf), nil, []Version{s1}, []Approval{approval("s1ok", 1, s1, api.StateApproved, author)})
	p3 := profileVersion("lookup", "3", author, 10, pin(teamNS, s1))
	p4 := profileVersion("lookup", "4", author, 20, pin(teamNS, s1))
	aps := []Approval{approval("p3ok", 11, p3, api.StateApproved, author)}
	it := profileOf(ns(api.ModeSelf), knownOf(p4), servers, []Version{p3, p4}, aps)
	if r := Resolve(resolveIn(&it, runs(&it, "3"), false)); r.Version != "3" {
		t.Fatalf("%+v", r)
	}
}

func TestD2TheChangeOfAPinnedVersionIsAChangedReference(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "draft"})
	pinned := func(v string) Reference { return Reference{Namespace: teamNS, Name: "lookup", Version: v} }
	in := resolveIn(item, &Running{Ref: pinned("1"), Profile: "lookup", Version: "1", Hash: item.Version("lookup.1").Hash}, false)
	in.Ref = pinned("2") // the version in the reference changed: the draft is a new reference, the old one keeps running
	want(t, Resolve(in), OutcomeKeep, "1", CodePreviousGenerationRunning)
	in.Ref = pinned("1")
	want(t, Resolve(in), OutcomeUse, "1", CodeAccepted)
	// the string form compares the version as well
	a, b := Reference{Name: "lookup", FromString: true}, Reference{Name: "lookup", Version: "1", FromString: true}
	if sameRef(a, b) || !sameRef(a, a) {
		t.Fatal("sameRef")
	}
}

// ---- D3: unknown is not a refusal --------------------------------------------------------------------------------

func TestD3AMissingCacheEntryIsUnknownAndAMissingItemKeepsWhatRuns(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"})
	run := runs(item, "1")
	for _, isNew := range []bool{true, false} {
		in := resolveIn(nil, run, isNew)
		if r := Resolve(in); r.Outcome != OutcomeUnknown || r.Code != CodeUnknown {
			t.Fatalf("%+v", r)
		}
	}
	// the item object is gone but the version is there: what runs keeps running, new use is refused
	gone := *item
	gone.Exists = false
	for i := range gone.Versions {
		gone.Versions[i].Accepted, gone.Versions[i].AcceptedCode = false, CodeReferenceNotFound
	}
	in := resolveIn(&gone, run, false)
	if r := Resolve(in); r.Outcome != OutcomeKeep || r.Version != "1" || r.Code != CodeReferenceNotFound || r.Current {
		t.Fatalf("%+v", r)
	}
	in.New, in.Running = true, nil
	if r := Resolve(in); r.Outcome != OutcomeRefused || r.Code != CodeReferenceNotFound {
		t.Fatalf("%+v", r)
	}
}

func TestD3AVersionWhoseItemIsMissingCanBeKeptAndIsNotNew(t *testing.T) {
	v := serverVersion("vulndb", "1", author, 1)
	res := EvaluateNamespace(NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Versions: []Version{v}, Approvals: []Approval{approval("a", 2, v, api.StateApproved, other)}})
	got := res.ToolServers[0].Versions[0]
	if !got.KeepRunning.Allowed || got.NewUse.Allowed || got.NewUse.Code != CodeReferenceNotFound || got.Served {
		t.Fatalf("%+v", got)
	}
}

// ---- D4: caps ----------------------------------------------------------------------------------------------------

func TestD4DraftsNeverPushAnApprovedVersionOutOfTheServedPlace(t *testing.T) {
	good := serverVersion("vulndb", "1", author, 0)
	vs := []Version{good}
	for i := 0; i < MaxVersionsPerItem+20; i++ {
		vs = append(vs, serverVersion("vulndb", fmt.Sprintf("d%d", i), other, 10+i))
	}
	r := evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, vs, []Approval{approval("ok", 1, good, api.StateApproved, author)})
	g := r.Version(good.Name)
	if r.Served != "1" || g.BeyondCap || !g.NewUse.Allowed || r.Code != CodeReady {
		t.Fatalf("served %q beyond=%v code=%s: %s", r.Served, g.BeyondCap, r.Code, r.Message)
	}
	for _, v := range r.Versions {
		if v.BeyondCap {
			t.Fatalf("a draft is beyond the cap: %s", v.Name)
		}
	}
}

func TestD4AVersionBeyondTheCapOfApprovedVersionsIsNeverServed(t *testing.T) {
	// every version approved; the oldest ones are beyond the cap. If the newest 500 are all held back, the older ones are still not served.
	n := MaxVersionsPerItem + 5
	var vs []Version
	var aps []Approval
	held := Held{}
	for i := 0; i < n; i++ {
		v := serverVersion("vulndb", fmt.Sprint(i), author, i)
		vs = append(vs, v)
		aps = append(aps, approved(v, fmt.Sprintf("a%d", i)))
		if i >= n-MaxVersionsPerItem {
			held[VersionKey{v.Kind, v.Name}] = "held by the cap of gateways"
		}
	}
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: vs, Approvals: aps, Held: held})
	if r.Served != "" {
		t.Fatalf("a version beyond the cap was served: %q", r.Served)
	}
	if r.Code != CodeNotRendered {
		t.Fatalf("%s: %s", r.Code, r.Message)
	}
}

func TestD4ARetirementAndTheDenyListAreFoundWhateverFillsTheApprovals(t *testing.T) {
	v := serverVersion("vulndb", "1", author, 1)
	var aps []Approval
	// 200 malformed Retired approvals (no approver), 200 malformed Approved ones, and 300 valid Approved ones from the author in two-person
	for i := 0; i < 200; i++ {
		aps = append(aps, approval(fmt.Sprintf("bad-r%03d", i), i, v, api.StateRetired, ""))
		aps = append(aps, approval(fmt.Sprintf("bad-a%03d", i), i, v, api.StateApproved, ""))
	}
	for i := 0; i < 300; i++ {
		aps = append(aps, approval(fmt.Sprintf("own%03d", i), i, v, api.StateApproved, author))
	}
	good := approval("zz-valid-approved", 5000, v, api.StateApproved, other)
	aps = append(aps, good)
	got := only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, aps))
	// 64 judged Approved places go to the first valid-shaped ones; the malformed ones used no place; the retirement search is uncapped
	over := 0
	for _, a := range got.Approvals {
		if a.Code == CodeNotConsidered {
			over++
		}
		if strings.HasPrefix(a.Name, "bad-") && a.Code == CodeNotConsidered {
			t.Fatalf("a malformed approval used a place: %s", a.Name)
		}
	}
	if over != 300+1-MaxApprovalsPerVersion {
		t.Fatalf("not considered: %d", over)
	}
	aps = append(aps, approval("zz-ret", 9000, v, api.StateRetired, author))
	got = only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, aps))
	wantState(t, got, api.StateRetired, "")
	wantApproval(t, got, "zz-ret", true, CodeAccepted)
	// the twin: without the valid Retired approval, 200 malformed ones hide nothing and nothing is retired
	got = only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, aps[:len(aps)-1]))
	if got.State == api.StateRetired {
		t.Fatal("malformed Retired approvals retire a version")
	}
}

// ---- D5: origins in normal form ---------------------------------------------------------------------------------

func TestD5DenyListMatchesEveryFormOfAnOrigin(t *testing.T) {
	pol := Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://evil.example", "https://10.0.0.1:8443", "https://[::1]"}}
	cases := map[string]bool{
		"https://evil.example./mcp":       true,
		"https://EVIL.example:443/x":      true,
		"https://user@evil.example/":      true,
		"https://evil.example:0443/":      true,
		"https://10.0.0.01:08443/mcp":     true,
		"https://[0:0:0:0:0:0:0:1]:443/":  true,
		"https://good.example/":           false,
		"https://evil.example.good.test/": false,
		"http://evil.example/":            false,
	}
	for url, blocked := range cases {
		spec := serverSpec("vulndb", "1", author)
		spec.Source.Remote.URL = url
		v := only(t, evalServer(ns(api.ModeSelf), pol, []Version{serverVersionSpec(spec, 0)}, nil))
		if denied := v.Blocked && v.BlockedBy == "origin"; denied != blocked { // the deny list, not the origin allow-list
			t.Errorf("%s: denied=%v want %v (blocked=%v by %s)", url, denied, blocked, v.Blocked, v.BlockedBy)
		}
	}
	// the deny entry is written in another form than the source
	pol2 := Policy{AllowOrigins: testAllow, DenyOrigins: []string{"HTTPS://Evil.Example.:443/anything"}}
	spec := serverSpec("vulndb", "1", author)
	spec.Source.Remote.URL = "https://evil.example/mcp"
	if v := only(t, evalServer(ns(api.ModeSelf), pol2, []Version{serverVersionSpec(spec, 0)}, nil)); !v.Blocked {
		t.Fatal("a deny entry in another form must match")
	}
}

func TestD5ASourceWithoutANormalFormIsBlocked(t *testing.T) {
	for _, url := range []string{"https://%65vil.example/", "https://b\u00fccher.example/", "https://10.1/", "https://2130706433/", "https://evil.example:0/", "https://[fe80::1%25eth0]/"} {
		spec := serverSpec("vulndb", "1", author)
		spec.Source.Remote.URL = url
		v := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{serverVersionSpec(spec, 0)}, []Approval{approval("a", 1, serverVersionSpec(spec, 0), api.StateApproved, other)}))
		if !v.Blocked || v.BlockedBy != "origin" || v.Served || v.KeepRunning.Allowed || v.NewUse.Code != CodeBlocked {
			t.Errorf("%s: %+v", url, v)
		}
	}
}

// ---- D6: the mode and its date -----------------------------------------------------------------------------------

func TestD6AnApprovalIsJudgedUnderSelfOnlyWhenItAndItsVersionAreOlderThanTheDate(t *testing.T) {
	n := ns(api.ModeTwoPerson)
	n.StrictFrom = at(100)
	run := func(versionAt, approvalAt int) *VersionResult {
		v := serverVersion("vulndb", "1", author, versionAt)
		return only(t, evalServer(n, Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("own", approvalAt, v, api.StateApproved, author)}))
	}
	if v := run(10, 20); v.State != api.StateApproved || approvalByName(v, "own").Mode != api.ModeSelf {
		t.Fatalf("both before the date: %s", v.State)
	}
	for name, c := range map[string][2]int{"approval after": {10, 150}, "version after (an approval written before its version exists)": {150, 20}, "both after": {150, 160}, "approval at the date": {10, 100}} {
		if v := run(c[0], c[1]); v.State == api.StateApproved || approvalByName(v, "own").Code != CodeSelfApproval {
			t.Errorf("%s: %s", name, v.State)
		}
	}
	// without a date the stricter mode applies to every approval, and the version is lapsed when the caller knew it
	v := serverVersion("vulndb", "1", author, 1)
	n2 := ns(api.ModeTwoPerson)
	got := only(t, evalWithKnown(n2, Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("own", 2, v, api.StateApproved, author)}, v))
	wantState(t, got, api.StateLapsed, CodeLapsed)
	if !strings.Contains(got.StateMessage, api.RoleApprover) || !got.KeepRunning.Allowed || got.NewUse.Allowed {
		t.Fatalf("%+v", got)
	}
}

// ---- D7: seeded versions ----------------------------------------------------------------------------------------

func TestD7AnEmptyOrMissingSeedListServesNoChartVersion(t *testing.T) {
	v := serverVersion("vulndb", "chart-deadbeef", "system:serviceaccount:platform:applier", 0)
	pn := Namespace{Name: platformNS, Mode: api.ModeSelf}
	for name, seeds := range map[string]map[string]bool{"missing": nil} { // an empty list retires the versions: TestAnEmptySeedListRetiresAndAMissingOneOnlyHolds
		r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
			Versions: []Version{v}, Approvals: []Approval{platformApproval("p", 1, v, "")}, Seeds: seeds})
		got := r.Versions[0]
		if r.Served != "" || got.NewUse.Allowed || !got.KeepRunning.Allowed {
			t.Errorf("%s: served %q newuse %v keep %v", name, r.Served, got.NewUse.Allowed, got.KeepRunning.Allowed)
		}
	}
	// the twin: with the hash in the list it is served; the suffix is only a name
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{v}, Approvals: []Approval{platformApproval("p", 1, v, "")}, Seeds: map[string]bool{hashOf(v): true}})
	if r.Served != "chart-deadbeef" {
		t.Fatal(r.Served)
	}
}

// ---- D8: identities --------------------------------------------------------------------------------------------

func TestD8AnyNameThatStartsWithSystemIsASharedIdentity(t *testing.T) {
	for _, name := range []string{"system:admin", "system:anonymous", "system:node:n1", "system:kube-controller-manager", saApprover} {
		for _, side := range []string{"publisher", "approver"} {
			pub, appr := author, other
			if side == "publisher" {
				pub = name
			} else {
				appr = name
			}
			v := serverVersion("vulndb", "1", pub, 0)
			got := only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("a", 1, v, api.StateApproved, appr)}))
			wantApproval(t, got, "a", false, CodeSharedIdentity)
			// the twin: in mode self it counts; and both listed GitOps identities count
			wantApproval(t, only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("a", 1, v, api.StateApproved, appr)})), "a", true, CodeAccepted)
			wantApproval(t, only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow, GitOps: []string{pub, appr}}, []Version{v}, []Approval{approval("a", 1, v, api.StateApproved, appr)})), "a", true, CodeAccepted)
		}
	}
	// a name that only contains system: is a person
	v := serverVersion("vulndb", "1", "user:system:x", 0)
	wantApproval(t, only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("a", 1, v, api.StateApproved, other)})), "a", true, CodeAccepted)
}

func TestD8AnEmptyPlatformNamespaceNameMatchesNoNamespace(t *testing.T) {
	v := serverVersion("vulndb", "1", author, 0)
	a := platformApproval("p", 1, v, "")
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: Namespace{Name: "", Mode: api.ModeTwoPerson}, PlatformNamespace: "", Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: []Version{v}, Approvals: []Approval{a}})
	wantApproval(t, only(t, r), "p", false, CodePlatformApprovalNotAllowed)
	// a profile may not pin a server in the namespace "" either
	p := profileVersion("lookup", "1", author, 1, pin("", v))
	r2 := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: "", Kind: api.ToolProfileKind, Name: "lookup", Exists: true, Versions: []Version{p}})
	if pn := r2.Versions[0].Pins[0]; pn.Code != CodePolicyViolation {
		t.Fatalf("%+v", pn)
	}
}

// ---- strict reading of a spec ---------------------------------------------------------------------------------

func TestAnUnknownOrDifferentlyCasedFieldBlocksTheVersion(t *testing.T) {
	good := `{"toolServer":"vulndb","version":"1","publishedBy":"user:author","source":{"remote":{"url":"https://good.example/mcp","transport":"streamable-http"}},"tools":[{"name":"query","effect":"read"}]}`
	cases := map[string]string{
		"a case variant of a key": strings.Replace(good, `"source":{"remote"`, `"source":{"Remote"`, 1),
		"both spellings":          strings.Replace(good, `"remote":{"url":"https://good.example/mcp","transport":"streamable-http"}`, `"remote":{"url":"https://good.example/mcp","transport":"streamable-http"},"Remote":{"url":"https://evil.example/mcp","transport":"streamable-http"}`, 1),
		"an unknown top field":    strings.Replace(good, `"version":"1",`, `"version":"1","extra":"x",`, 1),
		"an unknown nested field": strings.Replace(good, `"effect":"read"`, `"effect":"read","hidden":true`, 1),
		"a wrong type":            strings.Replace(good, `"tools":[`, `"tools":{"a":`, 1) + "",
	}
	for name, raw := range cases {
		v := Version{Kind: api.ToolServerVersionKind, Name: "vulndb.1", Created: at(0), Spec: json.RawMessage(raw)}
		got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://evil.example"}}, []Version{v}, nil))
		if got.Accepted || !got.Blocked || got.BlockedBy != "spec" || got.NewUse.Allowed || got.KeepRunning.Allowed {
			t.Errorf("%s: %+v", name, got)
		}
	}
	v := Version{Kind: api.ToolServerVersionKind, Name: "vulndb.1", Created: at(0), Spec: json.RawMessage(good)}
	if got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, nil)); !got.Accepted || got.Blocked {
		t.Fatalf("the plain spec: %+v", got)
	}
}

// ---- the other fixes -------------------------------------------------------------------------------------------

func TestAProfileWithANewDraftServerNamesTheWayForwardInTheItemMessage(t *testing.T) {
	s1 := serverVersion("vulndb", "1", author, 0)
	servers := serverResults(t, ns(api.ModeTwoPerson), nil, []Version{s1}, nil)
	p := profileVersion("lookup", "1", author, 10, pin(teamNS, s1))
	it := profileOf(ns(api.ModeTwoPerson), nil, servers, []Version{p}, []Approval{approval("ok", 11, p, api.StateApproved, other)})
	for _, s := range []string{"vulndb.1", api.RoleApprover, "two-person", "payments platform team"} {
		if !strings.Contains(it.Message, s) {
			t.Errorf("%q does not name %q", it.Message, s)
		}
	}
	// a platform server version: the way forward names the platform namespace
	plat := serverVersion("shared", "1", "system:serviceaccount:platform:helm", 0)
	p2 := profileVersion("lookup", "1", author, 10, pin(platformNS, plat))
	it2 := profileOf(ns(api.ModeSelf), nil, map[ServerKey]VersionResult{{platformNS, plat.Name}: {Name: plat.Name, Hash: hashOf(plat), Accepted: true, State: api.StateDraft, KeepRunning: Decision{Allowed: true, Code: CodeAccepted}, Tools: []string{"query"}}},
		[]Version{p2}, []Approval{approval("ok", 11, p2, api.StateApproved, other)})
	if !strings.Contains(it2.Message, "platform namespace "+platformNS) {
		t.Fatal(it2.Message)
	}
}

func TestTheOutputIsTheSameForInputsWithDuplicateNames(t *testing.T) {
	good := serverVersion("vulndb", "1", author, 3)
	bad := good
	bad.Spec = json.RawMessage(`{"toolServer":"vulndb","version":"1","publishedBy":"user:author","extra":1}`)
	a1 := approval("x", 5, good, api.StateApproved, other)
	a2 := approval("x", 5, good, api.StateApproved, author)
	a3 := approval("x", 5, good, api.StateRetired, other)
	r := rand.New(rand.NewSource(5))
	var want ItemResult
	for round := 0; round < 60; round++ {
		vs := []Version{good, bad}
		aps := []Approval{a1, a2, a3}
		r.Shuffle(len(vs), func(i, j int) { vs[i], vs[j] = vs[j], vs[i] })
		r.Shuffle(len(aps), func(i, j int) { aps[i], aps[j] = aps[j], aps[i] })
		got := evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, vs, aps)
		if round == 0 {
			want = got
		} else if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: the output depends on the order of duplicate names", round)
		}
	}
}

func TestAProfileVersionMayOfferAtMost256ToolsInTotal(t *testing.T) {
	var servers []Version
	var pins []api.ProfileServer
	results := map[ServerKey]VersionResult{}
	for i := 0; i < 3; i++ {
		spec := serverSpec(fmt.Sprintf("s%d", i), "1", author)
		spec.Tools = nil
		var names []string
		for k := 0; k < 100; k++ {
			spec.Tools = append(spec.Tools, api.ToolEntry{Name: fmt.Sprintf("t%d", k), Effect: api.EffectRead})
			names = append(names, fmt.Sprintf("t%d", k))
		}
		sv := serverVersionSpec(spec, 0)
		servers = append(servers, sv)
		r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: []string{fmt.Sprintf("https://mcp.s%d.example", i)}}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: spec.ToolServer, Exists: true,
			Versions: []Version{sv}, Approvals: []Approval{approval("a", 1, sv, api.StateApproved, other)}})
		results[ServerKey{teamNS, sv.Name}] = r.Versions[0]
		pins = append(pins, pin(teamNS, sv, names...))
	}
	mk := func(n int) ItemResult {
		p := profileVersion("lookup", "1", author, 5, pins[:n]...)
		return profileOf(ns(api.ModeSelf), nil, results, []Version{p}, []Approval{approval("p", 6, p, api.StateApproved, other)})
	}
	if it := mk(2); it.Served != "1" { // 200 tools
		t.Fatalf("200 tools: %s %s", it.Code, it.Message)
	}
	if it := mk(3); it.Served != "" || it.Versions[0].Pins[0].Code != CodePolicyViolation { // 300 tools
		t.Fatalf("300 tools must be refused: %+v", it.Versions[0].Pins)
	}
	_ = servers
}

func TestAVersionThatNamesAnotherItemIsNotAccepted(t *testing.T) {
	other := serverVersion("other", "1", author, 1)
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{other}, Approvals: []Approval{approval("a", 2, other, api.StateApproved, "user:third")}})
	got := r.Versions[0]
	if got.Accepted || got.NewUse.Allowed || got.Served || got.AcceptedCode != CodePolicyViolation {
		t.Fatalf("%+v", got)
	}
}
