package registry

import (
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

func approved(v Version, n string) Approval {
	return approval(n, v.Created2()+1, v, api.StateApproved, other)
}

// Created2 is the creation time of a test version in minutes.
func (v Version) Created2() int { return int(v.Created.Sub(base).Minutes()) }

// ---- the served version -----------------------------------------------------------------------------------------

func TestServedVersionIsTheNewestThatApprovedDeprecatedOrLapsedByCreationTime(t *testing.T) {
	v1 := serverVersion("vulndb", "1", author, 1)
	v2 := serverVersion("vulndb", "2", author, 2)
	v3 := serverVersion("vulndb", "3", author, 3) // draft: newest, never served
	v4 := serverVersion("vulndb", "4", author, 4) // retired
	aps := []Approval{approved(v1, "a1"), approved(v2, "a2"), approved(v4, "a4"), approval("r4", 20, v4, api.StateRetired, other)}
	r := evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v1, v2, v3, v4}, aps)
	checkCodes(t, r)
	if r.Served != "2" || r.ServedObject != "vulndb.2" || r.Code != CodeReady {
		t.Fatalf("served %q (%s)", r.Served, r.Code)
	}
	if r.Counts.Approved != 2 || r.Counts.Draft != 1 || r.Counts.Retired != 1 {
		t.Fatalf("%+v", r.Counts)
	}
	for i, v := range r.Versions { // newest first
		if want := []string{"4", "3", "2", "1"}[i]; v.Version != want {
			t.Fatalf("order: %s at %d", v.Version, i)
		}
		if v.Served != (v.Version == "2") {
			t.Fatalf("version %s served=%v", v.Version, v.Served)
		}
	}
	// a draft does not move it; approving it does
	aps = append(aps, approved(v3, "a3"))
	if r := evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v1, v2, v3, v4}, aps); r.Served != "3" {
		t.Fatalf("after approving 3: %q", r.Served)
	}
}

func TestServedVersionMayBeDeprecatedButNeverLapsed(t *testing.T) {
	v1 := serverVersion("vulndb", "1", author, 1)
	v2 := serverVersion("vulndb", "2", author, 2)
	// a deprecated version (it has a counting approval now) is served; a lapsed newer one never is
	r := evalWithKnown(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v1, v2}, []Approval{approved(v1, "a1"), approval("d1", 30, v1, api.StateDeprecated, other)}, v2)
	if r.Served != "1" || r.Versions[0].State != api.StateLapsed || r.Versions[1].State != api.StateDeprecated {
		t.Fatalf("served %q: %+v", r.Served, r.Counts)
	}
	// only a retired newest falls back to the older one
	r = evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v1, v2}, []Approval{approved(v1, "a1"), approved(v2, "a2"), approval("r2", 30, v2, api.StateRetired, other)})
	if r.Served != "1" {
		t.Fatal(r.Served)
	}
}

func TestServedTiesAreBrokenByVersionNumbersThenName(t *testing.T) {
	// same creation time: 10 is newer than 9, and 2.10 newer than 2.9
	for _, c := range []struct{ a, b, want string }{{"9", "10", "10"}, {"2.9", "2.10", "2.10"}, {"a", "b", "b"}, {"1.0", "1.0.1", "1.0.1"}, {"01", "1", "1"}} {
		va, vb := serverVersion("vulndb", c.a, author, 5), serverVersion("vulndb", c.b, author, 5)
		for _, order := range [][]Version{{va, vb}, {vb, va}} {
			r := evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, order, []Approval{approved(va, "a"), approved(vb, "b")})
			if r.Served != c.want {
				t.Fatalf("%s vs %s: served %s want %s", c.a, c.b, r.Served, c.want)
			}
		}
	}
	if !naturalLess("9", "10") || naturalLess("10", "9") || naturalLess("a", "a") {
		t.Fatal("naturalLess")
	}
}

func TestAHeldVersionIsNeverServedAndTheOldOneStays(t *testing.T) {
	v1 := serverVersion("vulndb", "1", author, 1)
	v2 := serverVersion("vulndb", "2", author, 2)
	in := ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{v1, v2}, Approvals: []Approval{approved(v1, "a1"), approved(v2, "a2")}}
	if r := EvaluateItem(in); r.Served != "2" {
		t.Fatal(r.Served)
	}
	in.Held = Held{{api.ToolServerVersionKind, "vulndb.2"}: "the cap of 20 gateways in this namespace holds it back"}
	r := EvaluateItem(in)
	if r.Served != "1" {
		t.Fatalf("a held version moved the served version: %q", r.Served)
	}
	if v := r.Version("vulndb.2"); v.NewUse.Allowed || v.NewUse.Code != CodeNotRendered || !strings.Contains(v.NewUse.Message, "cap") {
		t.Fatalf("%+v", v.NewUse)
	}
	// when nothing else is servable the item says why
	in.Versions = []Version{v2}
	in.Approvals = []Approval{approved(v2, "a2")}
	r = EvaluateItem(in)
	if r.Served != "" || r.Code != CodeNotRendered {
		t.Fatalf("%q %s", r.Served, r.Code)
	}
}

func TestItemReasons(t *testing.T) {
	v1 := serverVersion("vulndb", "1", author, 1)
	n := ns(api.ModeTwoPerson)
	cases := []struct {
		name     string
		versions []Version
		aps      []Approval
		pol      Policy
		code     string
		contains string
	}{
		{"no version", nil, nil, Policy{AllowOrigins: testAllow}, CodeAwaitingApproval, "payments platform team"},
		{"only a draft", []Version{v1}, nil, Policy{AllowOrigins: testAllow}, CodeAwaitingApproval, api.RoleApprover},
		{"only a self-approved draft", []Version{v1}, []Approval{approval("a", 2, v1, api.StateApproved, author)}, Policy{AllowOrigins: testAllow}, CodeAwaitingApproval, "not the publisher"},
		{"all retired", []Version{v1}, []Approval{approval("r", 2, v1, api.StateRetired, other)}, Policy{AllowOrigins: testAllow}, CodeAllRetired, "retired"},
		{"all blocked", []Version{v1}, []Approval{approval("a", 2, v1, api.StateApproved, other)}, Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example"}}, CodeBlocked, "deny list"},
		{"approved", []Version{v1}, []Approval{approval("a", 2, v1, api.StateApproved, other)}, Policy{AllowOrigins: testAllow}, CodeReady, "1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := evalServer(n, c.pol, c.versions, c.aps)
			checkCodes(t, r)
			if r.Code != c.code || !strings.Contains(r.Message, c.contains) {
				t.Fatalf("%s: %s", r.Code, r.Message)
			}
		})
	}
	// an item that does not exist
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, Kind: api.ToolServerKind, Name: "ghost"})
	if r.Exists || r.Code != CodeReferenceNotFound {
		t.Fatalf("%+v", r)
	}
}

// ---- profiles and their pins --------------------------------------------------------------------------------------

type fixture struct {
	srv     Version
	srvAp   Approval
	prof    Version
	profAp  Approval
	pol     Policy
	in      NamespaceInput
	platSrv Version
}

func newFixture() fixture {
	f := fixture{}
	f.srv = serverVersion("vulndb", "1", author, 1)
	f.srvAp = approval("srv-ok", 2, f.srv, api.StateApproved, other)
	f.prof = profileVersion("lookup", "1", author, 3, pin(teamNS, f.srv))
	f.profAp = approval("prof-ok", 4, f.prof, api.StateApproved, other)
	f.in = NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Now: at(100),
		ToolServers: []Item{{Name: "vulndb"}}, ToolProfiles: []Item{{Name: "lookup"}},
		Versions: []Version{f.srv, f.prof}, Approvals: []Approval{f.srvAp, f.profAp}}
	return f
}

func profile(t *testing.T, in NamespaceInput) ItemResult {
	t.Helper()
	r := EvaluateNamespace(in)
	if len(r.ToolProfiles) != 1 {
		t.Fatalf("%d profiles", len(r.ToolProfiles))
	}
	checkCodes(t, r.ToolProfiles[0])
	return r.ToolProfiles[0]
}

func TestAProfileVersionServesOnlyWhenEveryPinnedServerVersionResolves(t *testing.T) {
	f := newFixture()
	if p := profile(t, f.in); p.Served != "1" || p.Code != CodeReady {
		t.Fatalf("the accepting case: %q %s %s", p.Served, p.Code, p.Message)
	}

	type tc struct {
		name   string
		mutate func(in *NamespaceInput, f fixture)
		code   string
	}
	for _, c := range []tc{
		{"server version still a draft", func(in *NamespaceInput, f fixture) { in.Approvals = []Approval{f.profAp} }, CodeAwaitingApproval},
		{"server version retired", func(in *NamespaceInput, f fixture) {
			in.Approvals = append(in.Approvals, approval("r", 9, f.srv, api.StateRetired, other))
		}, CodeServerRetired},
		{"server version blocked", func(in *NamespaceInput, f fixture) { in.Policy.DenyOrigins = []string{"https://mcp.vulndb.example"} }, CodeBlocked},
		{"server version missing", func(in *NamespaceInput, f fixture) {
			in.Versions = []Version{f.prof}
			in.Approvals = []Approval{f.profAp}
		}, CodeReferenceNotFound},
		{"pinned hash differs", func(in *NamespaceInput, f fixture) {
			spec := serverSpec("vulndb", "1", author)
			spec.Tools = spec.Tools[:1]
			in.Versions = []Version{serverVersionSpec(spec, 1), f.prof}
			in.Approvals = []Approval{approval("srv-ok", 2, in.Versions[0], api.StateApproved, other), f.profAp}
		}, CodeHashMismatch},
		{"server version in another team's namespace", func(in *NamespaceInput, f fixture) {
			p := profileVersion("lookup", "1", author, 3, pin("team-b", f.srv))
			in.Versions = []Version{f.srv, p}
			in.Approvals = []Approval{f.srvAp, approval("prof-ok", 4, p, api.StateApproved, other)}
		}, CodePolicyViolation},
		{"a tool the server version does not offer", func(in *NamespaceInput, f fixture) {
			p := profileVersion("lookup", "1", author, 3, pin(teamNS, f.srv, "query", "delete_everything"))
			in.Versions = []Version{f.srv, p}
			in.Approvals = []Approval{f.srvAp, approval("prof-ok", 4, p, api.StateApproved, other)}
		}, CodePolicyViolation},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture()
			c.mutate(&f.in, f)
			p := profile(t, f.in)
			if p.Served != "" || p.Code != c.code {
				t.Fatalf("served %q code %s (%s), want nothing served and %s", p.Served, p.Code, p.Message, c.code)
			}
			if v := p.Versions[0]; v.NewUse.Allowed {
				t.Fatal("new use allowed")
			}
		})
	}
}

func TestADeprecatedServerVersionDoesNotStopTheProfile(t *testing.T) {
	f := newFixture()
	f.in.Approvals = append(f.in.Approvals, approval("d", 9, f.srv, api.StateDeprecated, other))
	p := profile(t, f.in)
	if p.Served != "1" || !p.Versions[0].NewUse.Allowed {
		t.Fatalf("%q %+v", p.Served, p.Versions[0].NewUse)
	}
}

func TestAProfileMayPinAPlatformServerVersion(t *testing.T) {
	f := newFixture()
	plat := serverVersion("shared", "1", "system:serviceaccount:platform:helm", 1)
	platRes := EvaluateNamespace(NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: Namespace{Name: platformNS, Mode: api.ModeSelf}, PlatformNamespace: platformNS, Now: at(100),
		ToolServers: []Item{{Name: "shared"}}, Versions: []Version{plat}, Approvals: []Approval{platformApproval("ok", 2, plat, "")}})
	p := profileVersion("lookup", "1", author, 3, pin(platformNS, plat))
	f.in.Versions = []Version{p}
	f.in.Approvals = []Approval{approval("prof-ok", 4, p, api.StateApproved, other)}
	f.in.ToolServers = nil
	f.in.PlatformServers = platRes.Servers(platformNS)
	if r := profile(t, f.in); r.Served != "1" {
		t.Fatalf("%s %s", r.Code, r.Message)
	}
	// the twin: the platform's server version is retired there
	platRes2 := EvaluateNamespace(NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: Namespace{Name: platformNS, Mode: api.ModeSelf}, PlatformNamespace: platformNS, Now: at(100),
		ToolServers: []Item{{Name: "shared"}}, Versions: []Version{plat}, Approvals: []Approval{platformApproval("ok", 2, plat, ""), approval("r", 3, plat, api.StateRetired, "user:root")}})
	f.in.PlatformServers = platRes2.Servers(platformNS)
	if r := profile(t, f.in); r.Served != "" || r.Code != CodeServerRetired {
		t.Fatalf("%s %s", r.Code, r.Message)
	}
}

// ---- limits ---------------------------------------------------------------------------------------------------

func TestVersionsBeyondTheCapAreEvaluatedButNotServedOrReferenced(t *testing.T) {
	n := MaxVersionsPerItem + 3
	var versions []Version
	var aps []Approval
	for i := 0; i < n; i++ {
		v := serverVersion("vulndb", fmt.Sprint(i), author, i)
		versions = append(versions, v)
		aps = append(aps, approved(v, fmt.Sprintf("a%d", i)))
	}
	// the oldest version is retired: that must still apply beyond the cap
	aps = append(aps, approval("r0", 5000, versions[0], api.StateRetired, other))
	r := evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, versions, aps)
	if r.Served != fmt.Sprint(n-1) {
		t.Fatalf("served %s", r.Served)
	}
	old := r.Version("vulndb.0")
	if old.State != api.StateRetired || old.KeepRunning.Allowed || old.NewUse.Allowed {
		t.Fatalf("a retirement beyond the cap: %+v", old)
	}
	mid := r.Version("vulndb.1")
	if !mid.BeyondCap || mid.State != api.StateApproved || mid.NewUse.Allowed || mid.NewUse.Code != CodeNotConsidered || !mid.KeepRunning.Allowed {
		t.Fatalf("beyond the cap: %+v", mid)
	}
	// version 0 is retired and so is not counted: the counting versions are 1..n-1 and the newest 500 of them are considered
	edge := r.Version(fmt.Sprintf("vulndb.%d", n-MaxVersionsPerItem))
	if edge.BeyondCap || !edge.NewUse.Allowed {
		t.Fatalf("the %dth newest must still be considered: %+v", MaxVersionsPerItem, edge)
	}
	if edge2 := r.Version(fmt.Sprintf("vulndb.%d", n-MaxVersionsPerItem-1)); !edge2.BeyondCap {
		t.Fatal("the one before it is beyond the cap")
	}
}

func TestApprovalsBeyondTheCapNeverHideARetirementOrADeprecation(t *testing.T) {
	v := serverVersion("vulndb", "1", author, 1)
	var aps []Approval
	for i := 0; i < MaxApprovalsPerVersion+10; i++ {
		aps = append(aps, approval(fmt.Sprintf("a%03d", i), 10+i, v, api.StateApproved, other))
	}
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, aps))
	if len(got.Approvals) != MaxApprovalsPerVersion+10 {
		t.Fatal(len(got.Approvals))
	}
	over := 0
	for _, a := range got.Approvals {
		if a.Code == CodeNotConsidered {
			over++
			if a.Accepted {
				t.Fatal("an approval beyond the cap counts")
			}
		}
	}
	if over != 10 || got.State != api.StateApproved || got.DecidedBy != "a000" {
		t.Fatalf("over=%d state=%s by=%s", over, got.State, got.DecidedBy)
	}
	// the newest approval of the flood is the one that is left out, so it is never the one that decides
	if a := approvalByName(got, fmt.Sprintf("a%03d", MaxApprovalsPerVersion+9)); a.Code != CodeNotConsidered {
		t.Fatalf("%+v", a)
	}
	// a Retired and a Deprecated decision created after the flood are still looked at first
	aps = append(aps, approval("zz-dep", 5000, v, api.StateDeprecated, other), approval("zz-ret", 6000, v, api.StateRetired, other))
	got = only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, aps))
	wantState(t, got, api.StateRetired, "")
	wantApproval(t, got, "zz-ret", true, CodeAccepted)
	aps = aps[:len(aps)-1]
	got = only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, aps))
	wantState(t, got, api.StateDeprecated, "")
}

// ---- determinism ----------------------------------------------------------------------------------------------

func TestTheSameInputInAnyOrderGivesTheSameOutput(t *testing.T) {
	r := rand.New(rand.NewSource(3))
	var in NamespaceInput
	in.Namespace, in.PlatformNamespace, in.Now = ns(api.ModeTwoPerson), platformNS, at(500)
	in.Policy = Policy{AllowOrigins: testAllow, GitOps: []string{saPublisher, saApprover}, DenyOrigins: []string{"https://mcp.s3.example"}}
	var servers []Version
	for s := 0; s < 6; s++ {
		item := fmt.Sprintf("s%d", s)
		in.ToolServers = append(in.ToolServers, Item{Name: item})
		for k := 0; k < 5; k++ {
			pub := []string{author, saPublisher}[r.Intn(2)]
			v := serverVersion(item, fmt.Sprint(k), pub, r.Intn(5)) // many ties on the creation time
			servers = append(servers, v)
			in.Versions = append(in.Versions, v)
			for a := 0; a < r.Intn(5); a++ {
				state := []string{api.StateApproved, api.StateApproved, api.StateDeprecated, api.StateRetired}[r.Intn(4)]
				user := []string{author, other, saApprover, "user:third"}[r.Intn(4)]
				in.Approvals = append(in.Approvals, approval(fmt.Sprintf("%s-%d-%d", item, k, a), r.Intn(5), v, state, user))
			}
		}
	}
	for p := 0; p < 4; p++ {
		item := fmt.Sprintf("p%d", p)
		in.ToolProfiles = append(in.ToolProfiles, Item{Name: item})
		for k := 0; k < 3; k++ {
			v := profileVersion(item, fmt.Sprint(k), author, r.Intn(4), pin(teamNS, servers[r.Intn(len(servers))]))
			in.Versions = append(in.Versions, v)
			in.Approvals = append(in.Approvals, approval(fmt.Sprintf("%s-%d", item, k), 1, v, api.StateApproved, other))
		}
	}
	want := EvaluateNamespace(in)
	for round := 0; round < 40; round++ {
		sh := in
		sh.Versions = append([]Version(nil), in.Versions...)
		sh.Approvals = append([]Approval(nil), in.Approvals...)
		sh.ToolServers = append([]Item(nil), in.ToolServers...)
		sh.ToolProfiles = append([]Item(nil), in.ToolProfiles...)
		r.Shuffle(len(sh.Versions), func(i, j int) { sh.Versions[i], sh.Versions[j] = sh.Versions[j], sh.Versions[i] })
		r.Shuffle(len(sh.Approvals), func(i, j int) { sh.Approvals[i], sh.Approvals[j] = sh.Approvals[j], sh.Approvals[i] })
		r.Shuffle(len(sh.ToolServers), func(i, j int) { sh.ToolServers[i], sh.ToolServers[j] = sh.ToolServers[j], sh.ToolServers[i] })
		r.Shuffle(len(sh.ToolProfiles), func(i, j int) { sh.ToolProfiles[i], sh.ToolProfiles[j] = sh.ToolProfiles[j], sh.ToolProfiles[i] })
		got := EvaluateNamespace(sh)
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d: the output depends on the order of the input", round)
		}
	}
	// and some of the cases above must have been in the mix, or the test proves nothing
	seen := map[string]bool{}
	for _, it := range want.ToolServers {
		for _, v := range it.Versions {
			seen[v.State] = true
			for _, a := range v.Approvals {
				seen[a.Code] = true
			}
		}
	}
	for _, k := range []string{api.StateApproved, api.StateRetired, api.StateDraft, CodeSelfApproval, CodeSharedIdentity, CodeAccepted} {
		if !seen[k] {
			t.Errorf("the random input never produced %s", k)
		}
	}
}
