package registry

import (
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

type pv struct {
	ver     string
	created int
	state   string // draft, approved, deprecated, lapsed, retired
}

// profileItem evaluates a profile "lookup" with the given versions in namespace team-a, over one approved server version.
func profileItem(t *testing.T, mode string, pol Policy, terminating bool, versions ...pv) *ItemResult {
	t.Helper()
	srv := serverVersion("vulndb", "1", author, 1)
	in := NamespaceInput{Namespace: ns(mode), PlatformNamespace: platformNS, Now: at(1000), Policy: pol,
		ToolServers: []Item{{Name: "vulndb"}}, ToolProfiles: []Item{{Name: "lookup"}},
		Versions: []Version{srv}, Approvals: []Approval{approval("srv", 2, srv, api.StateApproved, other)}, Known: map[KnownKey]bool{}}
	in.Namespace.Terminating = terminating
	for _, x := range versions {
		v := profileVersion("lookup", x.ver, author, x.created, pin(teamNS, srv))
		in.Versions = append(in.Versions, v)
		app := approval("a-"+x.ver, x.created+1, v, api.StateApproved, other)
		switch x.state {
		case "approved":
			in.Approvals = append(in.Approvals, app)
		case "deprecated":
			in.Approvals = append(in.Approvals, app, approval("d-"+x.ver, x.created+2, v, api.StateDeprecated, other))
		case "retired":
			in.Approvals = append(in.Approvals, app, approval("r-"+x.ver, x.created+2, v, api.StateRetired, other))
		case "lapsed":
			in.Known[KnownKey{v.Kind, v.Name, hashOf(v)}] = true
		}
	}
	r := EvaluateNamespace(in)
	checkCodes(t, r.ToolProfiles[0])
	return &r.ToolProfiles[0]
}

func input(item *ItemResult) ResolveInput {
	return ResolveInput{Ref: Reference{Namespace: teamNS, Name: "lookup"}, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS, platformNS},
		Allow: []string{teamNS + "/*"}, Profile: item, RunningProfile: item, New: true}
}

// resolve fills in the hash of what runs (the controller renders it and knows it) from the item the agent runs from, then resolves.
func resolve(in ResolveInput) Resolution {
	if in.Running != nil && in.Running.Hash == "" {
		r := *in.Running
		item := in.RunningProfile
		if item == nil || sameRef(r.Ref, in.Ref) {
			item = in.Profile
		}
		if item != nil {
			if v := item.Version(r.Profile + "." + r.Version); v != nil {
				r.Hash = v.Hash
			}
		}
		in.Running = &r
	}
	return Resolve(in)
}

func running(ref Reference, ver string) *Running {
	return &Running{Ref: ref, Profile: "lookup", Version: ver}
}

func want(t *testing.T, got Resolution, o Outcome, version, code string) {
	t.Helper()
	if got.Outcome != o || got.Version != version || got.Code != code || !codeKnown(got.Code) || !codeKnown(got.CurrentCode) && got.CurrentCode != "" {
		t.Fatalf("got %s version=%q code=%s (%s); want %s version=%q code=%s", got.Outcome, got.Version, got.Code, got.Message, o, version, code)
	}
}

// ---- a new agent --------------------------------------------------------------------------------------------------

func TestNewAgentUsesTheServedVersion(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "approved"}, pv{"3", 30, "draft"})
	got := resolve(input(item))
	want(t, got, OutcomeUse, "2", CodeAccepted)
	if !got.Current || got.Namespace != teamNS || got.Profile != "lookup" || len(got.Servers) != 1 || got.Servers[0].Name != "vulndb.1" || got.Hash == "" {
		t.Fatalf("%+v", got)
	}
}

func TestNewAgentWithOnlyADraftWaitsAndNamesTheWayForward(t *testing.T) {
	item := profileItem(t, api.ModeTwoPerson, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "draft"})
	got := resolve(input(item))
	want(t, got, OutcomeAwaiting, "", CodeAwaitingApproval)
	for _, s := range []string{"two-person", api.RoleApprover, teamNS, "payments platform team", "version 1"} {
		if !strings.Contains(got.Message, s) {
			t.Errorf("the sentence %q does not name %q", got.Message, s)
		}
	}
	// the twin: the same draft, approved
	item = profileItem(t, api.ModeTwoPerson, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"})
	want(t, resolve(input(item)), OutcomeUse, "1", CodeAccepted)
	// no version at all: also a wait
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false)
	got = resolve(input(item))
	want(t, got, OutcomeAwaiting, "", CodeAwaitingApproval)
	if !strings.Contains(got.Message, "Publish") || !strings.Contains(got.Message, api.RoleApprover) {
		t.Fatal(got.Message)
	}
}

func TestNewAgentIsRefusedForRetiredBlockedAndDeprecatedOrLapsedVersions(t *testing.T) {
	cases := []struct {
		name string
		item *ItemResult
		ref  func(*ResolveInput)
		out  Outcome
		code string
	}{
		{"every version retired", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "retired"}), nil, OutcomeRefused, CodeToolRetired},
		{"every version blocked", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example"}}, false, pv{"1", 10, "approved"}), nil, OutcomeRefused, CodeToolBlocked},
		{"the served version is deprecated", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "deprecated"}), nil, OutcomeRefused, CodeDeprecated},
		{"the only version has lapsed", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "lapsed"}), nil, OutcomeAwaiting, CodeAwaitingApproval},
		{"a pinned lapsed version", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "lapsed"}), func(in *ResolveInput) { in.Ref.Version = "1" }, OutcomeAwaiting, CodeLapsed},
		{"a pinned retired version", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "retired"}, pv{"2", 20, "approved"}), func(in *ResolveInput) { in.Ref.Version = "1" }, OutcomeRefused, CodeToolRetired},
		{"a pinned version that does not exist", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}), func(in *ResolveInput) { in.Ref.Version = "7" }, OutcomeRefused, CodeReferenceNotFound},
		{"a pinned draft", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "draft"}), func(in *ResolveInput) { in.Ref.Version = "2" }, OutcomeAwaiting, CodeAwaitingApproval},
		{"a pinned deprecated version", profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "deprecated"}, pv{"2", 20, "approved"}), func(in *ResolveInput) { in.Ref.Version = "1" }, OutcomeRefused, CodeDeprecated},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := input(c.item)
			if c.ref != nil {
				c.ref(&in)
			}
			want(t, resolve(in), c.out, "", c.code)
		})
	}
	// the accepting twins: a pinned approved version, and a pinned draft's neighbour
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "retired"}, pv{"2", 20, "approved"})
	in := input(item)
	in.Ref.Version = "2"
	want(t, resolve(in), OutcomeUse, "2", CodeAccepted)
	in.Ref.Version = ""
	want(t, resolve(in), OutcomeUse, "2", CodeAccepted)
}

func TestReferenceStepsAreCheckedInTheOrderOfTheADR(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"})
	cases := []struct {
		name   string
		change func(*ResolveInput)
		out    Outcome
		code   string
	}{
		{"all steps pass", func(in *ResolveInput) {}, OutcomeUse, CodeAccepted},
		{"the profile is not in the cache", func(in *ResolveInput) { in.Profile = nil }, OutcomeUnknown, CodeUnknown},
		{"the profile does not exist", func(in *ResolveInput) { c := *item; c.Exists = false; in.Profile = &c }, OutcomeRefused, CodeReferenceNotFound},
		{"the namespace is not served", func(in *ResolveInput) { in.ServedNamespaces = []string{platformNS} }, OutcomeRefused, CodePolicyViolation},
		{"the allow-list is empty", func(in *ResolveInput) { in.Allow = nil }, OutcomeRefused, CodePolicyViolation},
		{"the allow-list names another namespace", func(in *ResolveInput) { in.Allow = []string{"team-b/*"} }, OutcomeRefused, CodePolicyViolation},
		{"the allow-list names another profile", func(in *ResolveInput) { in.Allow = []string{teamNS + "/other"} }, OutcomeRefused, CodePolicyViolation},
		{"the allow-list names this profile", func(in *ResolveInput) { in.Allow = []string{teamNS + "/lookup"} }, OutcomeUse, CodeAccepted},
		{"the allow-list is a star", func(in *ResolveInput) { in.Allow = []string{"*"} }, OutcomeUse, CodeAccepted},
		{"a bare name means the platform namespace (not this one)", func(in *ResolveInput) { in.Allow = []string{"lookup"} }, OutcomeRefused, CodePolicyViolation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := input(item)
			c.change(&in)
			got := resolve(in)
			if got.Outcome != c.out || got.Code != c.code {
				t.Fatalf("%s %s: %s", got.Outcome, got.Code, got.Message)
			}
		})
	}
}

// ---- the string toolProfile --------------------------------------------------------------------------------------

func TestTheStringReferenceNeverReachesATeamItem(t *testing.T) {
	// a profile "lookup" in the platform namespace with one chart-managed version and a newer version someone wrote
	srv := serverVersion("vulndb", "1", "system:serviceaccount:platform:helm", 1)
	chart := profileVersion("lookup", "chart-1a2b3c4d", "system:serviceaccount:platform:helm", 10, pin(platformNS, srv))
	team := profileVersion("lookup", "2", author, 20, pin(platformNS, srv))
	pn := Namespace{Name: platformNS, Mode: api.ModeSelf}
	res := EvaluateNamespace(NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Now: at(100),
		ToolServers: []Item{{Name: "vulndb"}}, ToolProfiles: []Item{{Name: "lookup"}}, Versions: []Version{srv, chart, team},
		Seeds:     map[string]bool{hashOf(srv): true, hashOf(chart): true},
		Approvals: []Approval{platformApproval("s", 2, srv, ""), platformApproval("c", 11, chart, ""), approval("t", 21, team, api.StateApproved, other)}})
	item := &res.ToolProfiles[0]
	if item.Served != "2" {
		t.Fatalf("the item itself serves the newest approved version: %s", item.Served)
	}
	in := ResolveInput{Ref: Reference{Name: "lookup", FromString: true}, PlatformNamespace: platformNS, ServedNamespaces: []string{platformNS}, Allow: []string{"lookup"}, Profile: item, New: true}
	got := resolve(in)
	want(t, got, OutcomeUse, "chart-1a2b3c4d", CodeAccepted)
	if got.Namespace != platformNS {
		t.Fatalf("the string names the platform namespace: %s", got.Namespace)
	}
	// the same reference as toolProfileRef reaches the newer team-written version
	in.Ref = Reference{Namespace: platformNS, Name: "lookup"}
	want(t, resolve(in), OutcomeUse, "2", CodeAccepted)
	// a string that names a pinned team version is not found
	in.Ref = Reference{Name: "lookup", Version: "2", FromString: true}
	want(t, resolve(in), OutcomeRefused, "", CodeReferenceNotFound)
	// a profile with no chart-managed version at all
	res2 := EvaluateNamespace(NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Now: at(100),
		ToolServers: []Item{{Name: "vulndb"}}, ToolProfiles: []Item{{Name: "lookup"}}, Versions: []Version{srv, team},
		Approvals: []Approval{platformApproval("s", 2, srv, ""), approval("t", 21, team, api.StateApproved, other)}})
	in.Ref = Reference{Name: "lookup", FromString: true}
	in.Profile = &res2.ToolProfiles[0]
	want(t, resolve(in), OutcomeRefused, "", CodeReferenceNotFound)
	// the string goes through the allow-list like the ref does
	in.Profile = item
	in.Allow = nil
	want(t, resolve(in), OutcomeRefused, "", CodePolicyViolation)
}

// ---- never stuck ---------------------------------------------------------------------------------------------

func TestAChangedDefinitionThatNamesADraftKeepsThePreviousOneRunning(t *testing.T) {
	item := profileItem(t, api.ModeTwoPerson, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "draft"})
	in := input(item)
	in.New = false
	oldRef := Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
	in.Running = running(oldRef, "1")
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "2"} // the new generation pins the draft
	got := resolve(in)
	want(t, got, OutcomeKeep, "1", CodePreviousGenerationRunning)
	for _, s := range []string{CodeAwaitingApproval, "two-person", api.RoleApprover, "payments platform team"} {
		if !strings.Contains(got.Message, s) {
			t.Errorf("%q does not name %q", got.Message, s)
		}
	}
	if !got.Current {
		t.Fatal("what keeps running is approved: RegistryCurrent stays true")
	}
	// the twin: once the draft is approved, the change goes through
	item = profileItem(t, api.ModeTwoPerson, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "approved"})
	in.Profile, in.RunningProfile = item, item
	want(t, resolve(in), OutcomeUse, "2", CodeAccepted)
}

func TestAChangedDefinitionThatNamesARetiredOrMissingVersionKeepsThePreviousOne(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "retired"})
	in := input(item)
	in.New = false
	in.Running = running(Reference{Namespace: teamNS, Name: "lookup", Version: "1"}, "1")
	for _, ver := range []string{"2", "9"} {
		in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: ver}
		want(t, resolve(in), OutcomeKeep, "1", CodePreviousGenerationRunning)
	}
	// but when the previous version is itself retired, nothing keeps running
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "retired"}, pv{"2", 20, "draft"})
	in.Profile, in.RunningProfile = item, item
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "2"}
	got := resolve(in)
	want(t, got, OutcomeRefused, "", CodeToolRetired)
	// and when the cache does not hold the item the agent runs from, the answer is Unknown, not a refusal
	in.RunningProfile = nil
	want(t, resolve(in), OutcomeUnknown, "", CodeUnknown)
}

func TestANewDraftNeverInterruptsARunningUnpinnedAgent(t *testing.T) {
	ref := Reference{Namespace: teamNS, Name: "lookup"}
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "draft"})
	in := input(item)
	in.New, in.Running = false, running(ref, "1")
	got := resolve(in)
	want(t, got, OutcomeUse, "1", CodeAccepted)
	// and once the newer version is approved and served, the unpinned agent follows it
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "approved"})
	in.Profile, in.RunningProfile = item, item
	want(t, resolve(in), OutcomeUse, "2", CodeAccepted)
	// a pinned agent never moves
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
	in.Running = running(in.Ref, "1")
	want(t, resolve(in), OutcomeUse, "1", CodeAccepted)
}

func TestDeprecatedAndLapsedKeepRunningWithRegistryCurrentFalse(t *testing.T) {
	for _, state := range []string{"deprecated", "lapsed"} {
		item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, state})
		in := input(item)
		ref := Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
		in.Ref, in.New, in.Running = ref, false, running(ref, "1")
		got := resolve(in)
		code := map[string]string{"deprecated": CodeDeprecated, "lapsed": CodeLapsed}[state]
		want(t, got, OutcomeKeep, "1", code)
		if got.Current || got.CurrentCode != code || got.CurrentMessage == "" {
			t.Fatalf("%s: %+v", state, got)
		}
	}
}

func TestEditingTheInstructionsOnADeprecatedProfileIsAllowed(t *testing.T) {
	// an unchanged reference: the definition changed in another field. The reference is not looked at as a new use.
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "deprecated"})
	in := input(item)
	in.New, in.Running = false, running(in.Ref, "1")
	got := resolve(in)
	want(t, got, OutcomeKeep, "1", CodeDeprecated)
	// the refusing twin: changing the reference to name the deprecated version is a new reference and is refused
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
	in.Running = running(Reference{Namespace: teamNS, Name: "lookup", Version: "2"}, "2")
	other := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "deprecated"}, pv{"2", 20, "approved"})
	in.Profile, in.RunningProfile = other, other
	want(t, resolve(in), OutcomeKeep, "2", CodePreviousGenerationRunning)
}

func TestRetiredStopsAndAnUnpinnedAgentFallsBack(t *testing.T) {
	ref := Reference{Namespace: teamNS, Name: "lookup"}
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "retired"})
	in := input(item)
	in.New, in.Running = false, running(ref, "2")
	got := resolve(in)
	want(t, got, OutcomeUse, "1", CodeAccepted) // falls back to the newest version that is still approved
	// nothing to fall back to
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "retired"}, pv{"2", 20, "retired"})
	in.Profile, in.RunningProfile = item, item
	want(t, resolve(in), OutcomeRefused, "", CodeToolRetired)
	// a pinned agent has no fallback
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "2"}
	in.Running = running(in.Ref, "2")
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "retired"})
	in.Profile, in.RunningProfile = item, item
	want(t, resolve(in), OutcomeRefused, "", CodeToolRetired)
	// the deny list is the same, with its own code
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example"}}, false, pv{"1", 10, "approved"})
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
	in.Running = running(in.Ref, "1")
	in.Profile, in.RunningProfile = item, item
	want(t, resolve(in), OutcomeRefused, "", CodeToolBlocked)
}

func TestARetiredServerVersionStopsTheProfileVersionsThatPinIt(t *testing.T) {
	srv := serverVersion("vulndb", "1", author, 1)
	prof := profileVersion("lookup", "1", author, 3, pin(teamNS, srv))
	in := NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Now: at(100),
		ToolServers: []Item{{Name: "vulndb"}}, ToolProfiles: []Item{{Name: "lookup"}}, Versions: []Version{srv, prof},
		Approvals: []Approval{approval("s", 2, srv, api.StateApproved, other), approval("p", 4, prof, api.StateApproved, other)}}
	ref := Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
	run := func() Resolution {
		item := EvaluateNamespace(in).ToolProfiles[0]
		r := input(&item)
		r.Ref, r.New, r.Running = ref, false, running(ref, "1")
		return resolve(r)
	}
	want(t, run(), OutcomeUse, "1", CodeAccepted)
	in.Approvals = append(in.Approvals, approval("r", 9, srv, api.StateRetired, other))
	got := run()
	want(t, got, OutcomeRefused, "", CodeToolRetired)
	if !strings.Contains(got.Message, "vulndb.1") {
		t.Fatal(got.Message)
	}
}

func TestNarrowingTheAllowListNeverHardStops(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"})
	in := input(item)
	in.New, in.Running = false, running(in.Ref, "1")
	want(t, resolve(in), OutcomeUse, "1", CodeAccepted)
	for name, change := range map[string]func(*ResolveInput){
		"the allow-list drops the entry":    func(in *ResolveInput) { in.Allow = nil },
		"the namespace is no longer served": func(in *ResolveInput) { in.ServedNamespaces = []string{platformNS} },
	} {
		t.Run(name, func(t *testing.T) {
			in := input(item)
			in.New, in.Running = false, running(in.Ref, "1")
			change(&in)
			got := resolve(in)
			want(t, got, OutcomeKeep, "1", CodeLapsed) // never PolicyRemoved
			if got.Current || got.CurrentCode != CodeLapsed {
				t.Fatalf("%+v", got)
			}
			// a new agent with the same reference is refused
			in.New, in.Running = true, nil
			want(t, resolve(in), OutcomeRefused, "", CodePolicyViolation)
		})
	}
	// but a retired version stops even when the allow-list no longer admits it
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "retired"})
	in = input(item)
	in.New, in.Running, in.Allow = false, running(in.Ref, "1"), nil
	want(t, resolve(in), OutcomeRefused, "", CodeToolRetired)
}

func TestARunningVersionWhoseApprovalIsGoneKeepsRunningAndTerminatingIsNotLapsed(t *testing.T) {
	ref := Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
	// the version is a draft now (no memory, the approval was deleted): it ran, so it keeps running, shown as lapsed
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "draft"})
	in := input(item)
	in.Ref, in.New, in.Running = ref, false, running(ref, "1")
	got := resolve(in)
	want(t, got, OutcomeKeep, "1", CodeLapsed)
	if got.Current {
		t.Fatal("RegistryCurrent must be false")
	}
	// the namespace is being deleted: what runs stops (ADR 0033 Amendment 6, point 8), it is not kept as lapsed
	item = profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, true, pv{"1", 10, "lapsed"})
	in.Profile, in.RunningProfile = item, item
	got = resolve(in)
	if got.Outcome != OutcomeRefused || got.Code != CodeNamespaceTerminating {
		t.Fatalf("%+v", got)
	}
}

func TestNewTrueIgnoresRunning(t *testing.T) {
	item := profileItem(t, api.ModeSelf, Policy{AllowOrigins: testAllow}, false, pv{"1", 10, "approved"}, pv{"2", 20, "draft"})
	in := input(item)
	in.Ref = Reference{Namespace: teamNS, Name: "lookup", Version: "2"}
	in.Running = running(Reference{Namespace: teamNS, Name: "lookup", Version: "1"}, "1")
	want(t, resolve(in), OutcomeAwaiting, "", CodeAwaitingApproval)
}
