package registry

import (
	"math/rand"
	"reflect"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// ---- Approved binds the content hash; Deprecated and Retired bind the version -------------------------------------

func TestApprovedBindsTheContentHash(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	good := approval("ok", 2, v, api.StateApproved, other)
	bad := approval("wrong-hash", 3, v, api.StateApproved, other)
	bad.Spec.Subject.Hash = "sha256:" + strings.Repeat("0", 64)
	none := approval("no-hash", 4, v, api.StateApproved, other)
	none.Spec.Subject.Hash = ""

	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{good}))
	wantState(t, got, api.StateApproved, "")
	wantApproval(t, got, "ok", true, CodeAccepted)

	for name, a := range map[string]Approval{"wrong-hash": bad, "no-hash": none} {
		got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{a}))
		wantState(t, got, api.StateDraft, CodeHashMismatch)
		wantApproval(t, got, name, false, CodeHashMismatch)
		if got.NewUse.Allowed {
			t.Fatal("a version without a counting approval is usable")
		}
	}
}

func TestApprovalOfOtherContentDoesNotCarryOver(t *testing.T) {
	// the same approval hash, applied to a version whose content differs by one field, is ignored
	v1 := serverVersion("vulndb", "1.0.0", author, 1)
	spec := serverSpec("vulndb", "1.0.0", author)
	spec.Tools[0].Effect = api.EffectWrite
	v2 := serverVersionSpec(spec, 1)
	a := approval("a", 2, v1, api.StateApproved, other)
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v2}, []Approval{a}))
	wantApproval(t, got, "a", false, CodeHashMismatch)
}

func TestDeprecatedAndRetiredBindTheVersionNotTheHash(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	appr := approval("appr", 2, v, api.StateApproved, other)
	for _, state := range []string{api.StateDeprecated, api.StateRetired} {
		for _, hash := range []string{"", "sha256:" + strings.Repeat("f", 64)} {
			d := approval("d", 3, v, state, other)
			d.Spec.Subject.Hash = hash // the guard refuses a hash here; the logic must not depend on it either way
			got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{appr, d}))
			wantState(t, got, state, "")
			wantApproval(t, got, "d", true, CodeAccepted)
		}
	}
}

// ---- modes ------------------------------------------------------------------------------------------------------

func TestModeSelfCountsTheAuthorsApproval(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("own", 2, v, api.StateApproved, author)}))
	wantState(t, got, api.StateApproved, "")
	if got.DecidedBy != "own" || !got.NewUse.Allowed || !approvalByName(got, "own").Decisive {
		t.Fatalf("%+v", got)
	}
}

func TestModeTwoPersonIgnoresTheAuthorsApproval(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	got := only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("own", 2, v, api.StateApproved, author)}))
	wantState(t, got, api.StateDraft, CodeSelfApproval)
	wantApproval(t, got, "own", false, CodeSelfApproval)
	for _, want := range []string{"two-person", api.RoleApprover, teamNS, "payments platform team"} {
		if !strings.Contains(got.StateMessage, want) {
			t.Errorf("the sentence %q does not name %q", got.StateMessage, want)
		}
	}
	// the twin: a second person
	got = only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("own", 2, v, api.StateApproved, author), approval("second", 3, v, api.StateApproved, other)}))
	wantState(t, got, api.StateApproved, "")
	wantApproval(t, got, "second", true, CodeAccepted)
	wantApproval(t, got, "own", false, CodeSelfApproval)
	if got.DecidedBy != "second" {
		t.Fatal(got.DecidedBy)
	}
}

func TestAnUnknownModeIsReadAsTwoPerson(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	for _, mode := range []string{"", "policy", "nonsense"} {
		got := only(t, evalServer(ns(mode), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("own", 2, v, api.StateApproved, author)}))
		wantApproval(t, got, "own", false, CodeSelfApproval)
	}
}

const (
	saPublisher = "system:serviceaccount:team-a:applier"
	saApprover  = "system:serviceaccount:team-a:approver"
)

func TestModeTwoPersonSharedIdentity(t *testing.T) {
	gitops := func(ids ...string) Policy { return Policy{AllowOrigins: testAllow, GitOps: ids} }
	cases := []struct {
		name      string
		publisher string
		approver  string
		policy    Policy
		accepted  bool
		code      string
		via       string
	}{
		{"service account publisher, person approver", saPublisher, other, Policy{AllowOrigins: testAllow}, false, CodeSharedIdentity, ""},
		{"person publisher, service account approver", author, saApprover, Policy{AllowOrigins: testAllow}, false, CodeSharedIdentity, ""},
		{"both service accounts, none listed", saPublisher, saApprover, Policy{AllowOrigins: testAllow}, false, CodeSharedIdentity, ""},
		{"both service accounts, only the publisher listed", saPublisher, saApprover, gitops(saPublisher), false, CodeSharedIdentity, ""},
		{"both service accounts, only the approver listed", saPublisher, saApprover, gitops(saApprover), false, CodeSharedIdentity, ""},
		{"both service accounts, both listed", saPublisher, saApprover, gitops(saPublisher, saApprover), true, CodeAccepted, "GitOps"},
		{"service account publisher listed, person approver listed", saPublisher, other, gitops(saPublisher, other), true, CodeAccepted, "GitOps"},
		{"the same service account on both sides, listed (ADR 0033 Amendment 5)", saPublisher, saPublisher, gitops(saPublisher), true, CodeAccepted, "GitOps"},
		{"the same service account on both sides, listed with another", saPublisher, saPublisher, gitops(saPublisher, saApprover), true, CodeAccepted, "GitOps"},
		{"the same service account on both sides, not listed", saPublisher, saPublisher, Policy{AllowOrigins: testAllow}, false, CodeSelfApproval, ""},
		{"the same service account on both sides, only another is listed", saPublisher, saPublisher, gitops(saApprover), false, CodeSelfApproval, ""},
		{"the same person on both sides, listed", author, author, gitops(author), false, CodeSelfApproval, ""},
		{"the same person on both sides, not listed", author, author, Policy{AllowOrigins: testAllow}, false, CodeSelfApproval, ""},
		{"two persons, nobody listed", author, other, Policy{AllowOrigins: testAllow}, true, CodeAccepted, ""},
		{"two persons, both listed (listing changes nothing)", author, other, gitops(author, other), true, CodeAccepted, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := serverVersion("vulndb", "1.0.0", c.publisher, 1)
			got := only(t, evalServer(ns(api.ModeTwoPerson), c.policy, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, c.approver)}))
			wantApproval(t, got, "a", c.accepted, c.code)
			if via := approvalByName(got, "a").ApprovedVia; via != c.via {
				t.Fatalf("approvedVia %q want %q", via, c.via)
			}
		})
	}
}

func TestOneListedApplierMayPublishAndApproveAndTheMessageSaysSo(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", saPublisher, 1)
	ap := approval("a", 2, v, api.StateApproved, saPublisher)
	got := only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow, GitOps: []string{saPublisher}}, []Version{v}, []Approval{ap}))
	wantState(t, got, api.StateApproved, "")
	wantApproval(t, got, "a", true, CodeAccepted)
	if got.DecidedBy != "a" || !got.NewUse.Allowed || !approvalByName(got, "a").Decisive {
		t.Fatalf("%+v", got)
	}
	msg := approvalByName(got, "a").Message
	if !strings.Contains(msg, "one applier identity, not two people") {
		t.Errorf("the message does not say that the cluster saw one applier: %q", msg)
	}
	// two listed appliers keep their own sentence
	w := approval("b", 3, v, api.StateApproved, saApprover)
	got = only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow, GitOps: []string{saPublisher, saApprover}}, []Version{v}, []Approval{w}))
	if m := approvalByName(got, "b").Message; !strings.Contains(m, "two applier identities, not two people") {
		t.Errorf("%q", m)
	}
	// not listed: the version stays a draft
	got = only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{ap}))
	wantState(t, got, api.StateDraft, CodeSelfApproval)
	// a person listed on both sides is still a self approval
	pv := serverVersion("vulndb", "1.0.0", author, 1)
	got = only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow, GitOps: []string{author}}, []Version{pv}, []Approval{approval("a", 2, pv, api.StateApproved, author)}))
	wantState(t, got, api.StateDraft, CodeSelfApproval)
}

func TestARetiredDecisionByTheSameListedApplierStillStopsTheVersion(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", saPublisher, 1)
	pol := Policy{AllowOrigins: testAllow, GitOps: []string{saPublisher}}
	got := only(t, evalServer(ns(api.ModeTwoPerson), pol, []Version{v}, []Approval{approval("ok", 2, v, api.StateApproved, saPublisher), approval("stop", 3, v, api.StateRetired, saPublisher)}))
	wantState(t, got, api.StateRetired, "")
	wantApproval(t, got, "stop", true, CodeAccepted)
	if approvalByName(got, "stop").ApprovedVia != "" {
		t.Error("a Retired decision carries no approvedVia")
	}
}

func TestModeSelfIgnoresTheSharedIdentityRule(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", saPublisher, 1)
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, saApprover)}))
	wantApproval(t, got, "a", true, CodeAccepted)
}

func TestModeSelfCountsTheSameListedApplierWithoutApprovedVia(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", saPublisher, 1)
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow, GitOps: []string{saPublisher}}, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, saPublisher)}))
	wantApproval(t, got, "a", true, CodeAccepted)
	if via := approvalByName(got, "a").ApprovedVia; via != "" {
		t.Fatalf("approvedVia %q in mode self", via)
	}
}

func TestModeTwoPersonLetsAnyoneDeprecateOrRetire(t *testing.T) {
	for _, publisher := range []string{author, saPublisher} {
		for _, state := range []string{api.StateDeprecated, api.StateRetired} {
			if state == api.StateDeprecated && publisher == saPublisher {
				continue // a Deprecated decision needs a counting Approved one, and a ServiceAccount publisher cannot get one from a person alone
			}
			for _, approver := range []string{publisher, other, saApprover} {
				v := serverVersion("vulndb", "1.0.0", publisher, 1)
				approved := approval("appr", 2, v, api.StateApproved, "user:third")
				d := approval("stop", 3, v, state, approver)
				// the version was approved earlier (the caller remembers it), so a Deprecated decision has a basis
				got := only(t, evalWithKnown(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approved, d}, v))
				wantApproval(t, got, "stop", true, CodeAccepted)
				wantState(t, got, state, "")
			}
		}
	}
}

func TestApproverMustBeExactlyOne(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	none := approval("none", 2, v, api.StateApproved, "")
	both := approval("both", 3, v, api.StateApproved, other)
	both.Spec.Approver.Platform = &api.PlatformApprover{}
	bad := approval("bad-state", 4, v, "Maybe", other)
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{none, both, bad}))
	for _, n := range []string{"none", "both", "bad-state"} {
		wantApproval(t, got, n, false, CodePolicyViolation)
	}
}

// ---- retired, deprecated, approved ----------------------------------------------------------------------------

func TestRetiredWinsOverEverythingAndIsFinal(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	for name, aps := range map[string][]Approval{
		"approved then retired":                    {approval("a", 2, v, api.StateApproved, other), approval("r", 3, v, api.StateRetired, other)},
		"retired then approved":                    {approval("r", 2, v, api.StateRetired, other), approval("a", 3, v, api.StateApproved, other)},
		"retired, deprecated, approved, all later": {approval("r", 2, v, api.StateRetired, author), approval("d", 3, v, api.StateDeprecated, other), approval("a", 4, v, api.StateApproved, other)},
	} {
		t.Run(name, func(t *testing.T) {
			got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, aps))
			wantState(t, got, api.StateRetired, CodeRetired)
			if got.DecidedBy != "r" || got.NewUse.Allowed || got.KeepRunning.Allowed {
				t.Fatalf("%+v", got)
			}
			if got.Served {
				t.Fatal("a retired version is served")
			}
		})
	}
	// the refusing twin: without the Retired approval it is approved
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, other)}))
	wantState(t, got, api.StateApproved, "")
}

func TestRetiredAlsoAppliesWhenTheApprovedApprovalIsIgnored(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	got := only(t, evalServer(ns(api.ModeTwoPerson), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("own", 2, v, api.StateApproved, author), approval("r", 3, v, api.StateRetired, author)}))
	wantState(t, got, api.StateRetired, "")
}

func TestDeprecatedBeatsApprovedWhateverTheOrder(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	for name, aps := range map[string][]Approval{
		"approved then deprecated": {approval("a", 2, v, api.StateApproved, other), approval("d", 3, v, api.StateDeprecated, other)},
		"deprecated then approved": {approval("d", 2, v, api.StateDeprecated, other), approval("a", 3, v, api.StateApproved, other)},
	} {
		t.Run(name, func(t *testing.T) {
			got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, aps))
			wantState(t, got, api.StateDeprecated, CodeDeprecated)
			if got.DecidedBy != "d" {
				t.Fatal(got.DecidedBy)
			}
			if got.NewUse.Allowed || got.NewUse.Code != CodeDeprecated {
				t.Fatalf("a new reference to a deprecated version: %+v", got.NewUse)
			}
			if !got.KeepRunning.Allowed {
				t.Fatal("what runs on a deprecated version must keep running")
			}
		})
	}
}

func TestDeprecatedWithoutAnApprovalStaysADraft(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("d", 2, v, api.StateDeprecated, other)}))
	wantState(t, got, api.StateDraft, CodeAwaitingApproval)
	if got.Served {
		t.Fatal("a never-approved version that someone deprecated must not be served")
	}
	// the twin: the same decision on a version that is approved
	got = only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("a", 1, v, api.StateApproved, other), approval("d", 2, v, api.StateDeprecated, other)}))
	wantState(t, got, api.StateDeprecated, "")
}

func TestTheOldestCountingApprovalIsTheDecisiveOne(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("b", 5, v, api.StateApproved, other), approval("a", 5, v, api.StateApproved, other), approval("z", 2, v, api.StateApproved, other)}))
	if got.DecidedBy != "z" || !reflect.DeepEqual(got.ApprovalNames, []string{"a", "b", "z"}) {
		t.Fatalf("%s %v", got.DecidedBy, got.ApprovalNames)
	}
	got = only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("b", 5, v, api.StateApproved, other), approval("a", 5, v, api.StateApproved, other)}))
	if got.DecidedBy != "a" {
		t.Fatalf("a tie on the creation time is broken by the name: %s", got.DecidedBy)
	}
}

// ---- lapsed, found status, terminating namespaces ---------------------------------------------------------------

func TestLapsedNeedsTheCallersMemoryAndNeverComesFromFoundStatus(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	// the approval is gone. With no memory the version is a draft
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, nil))
	wantState(t, got, api.StateDraft, CodeAwaitingApproval)
	// the caller remembers that it counted the version as approved: it has lapsed
	got = only(t, evalWithKnown(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, nil, v))
	wantState(t, got, api.StateLapsed, CodeLapsed)
	if got.NewUse.Allowed || !got.KeepRunning.Allowed {
		t.Fatalf("lapsed: new use %v, keep %v", got.NewUse.Allowed, got.KeepRunning.Allowed)
	}
	// the twin: the approval is there again, and it is approved, never lapsed
	got = only(t, evalWithKnown(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, other)}, v))
	wantState(t, got, api.StateApproved, "")
}

func TestAStatusValueFoundOnAnObjectIsNotAnInput(t *testing.T) {
	banned := []string{"Status", "State", "Labels", "Annotations", "EvaluatedMode", "ApprovedVia", "Hash"}
	for _, typ := range []reflect.Type{reflect.TypeOf(Version{}), reflect.TypeOf(Approval{}), reflect.TypeOf(Item{})} {
		for _, f := range banned {
			if _, ok := typ.FieldByName(f); ok {
				t.Errorf("%s has a field %s: found status, labels and annotations carry no trust and are not inputs", typ.Name(), f)
			}
		}
	}
	// the approval spec is the only part of an approval the logic reads, and it has no status in it
	if _, ok := reflect.TypeOf(api.RegistryApprovalSpec{}).FieldByName("Status"); ok {
		t.Fatal("the approval spec has a status field")
	}
}

func TestAModeChangeIsRecomputedFromSpecsNotRemembered(t *testing.T) {
	// ADR 0033 says a later mode change never revokes an accepted approval. That needs a stored value (evaluatedMode), which
	// Amendment 2 forbids trusting. The logic recomputes: under two-person the author's earlier self approval no longer counts.
	v := serverVersion("vulndb", "1.0.0", author, 1)
	a := approval("own", 2, v, api.StateApproved, author)
	under := func(mode string, known ...Version) *VersionResult {
		return only(t, evalWithKnown(ns(mode), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{a}, known...))
	}
	wantState(t, under(api.ModeSelf), api.StateApproved, "")
	wantState(t, under(api.ModeTwoPerson), api.StateDraft, CodeSelfApproval)
	// with the caller's memory that it had counted the version, the stricter mode shows it as lapsed: what runs keeps running
	wantState(t, under(api.ModeTwoPerson, v), api.StateLapsed, CodeLapsed)
	if got := under(api.ModeTwoPerson, v); !got.KeepRunning.Allowed || got.NewUse.Allowed {
		t.Fatal("after a stricter mode: keep what runs, refuse new use")
	}
	// the mode each verdict was made under is in the result
	if m := approvalByName(under(api.ModeTwoPerson), "own").Mode; m != api.ModeTwoPerson {
		t.Fatal(m)
	}
}

func TestANamespaceBeingDeletedIsNotReportedLapsed(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	n := ns(api.ModeSelf)
	n.Terminating = true
	item := evalWithKnown(n, Policy{AllowOrigins: testAllow}, []Version{v}, nil, v)
	got := only(t, item)
	wantState(t, got, api.StateDraft, CodeNamespaceTerminating)
	// the item says why nothing is served: not "awaiting approval", which would ask a person to approve in a namespace that is being deleted
	if item.Code != CodeNamespaceTerminating {
		t.Errorf("the item's reason is %q, want %q", item.Code, CodeNamespaceTerminating)
	}
	// the twin: the same without the deletion is lapsed
	got = only(t, evalWithKnown(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, nil, v))
	wantState(t, got, api.StateLapsed, "")
	// a retirement still applies while the namespace is deleted
	got = only(t, evalWithKnown(n, Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{approval("r", 2, v, api.StateRetired, other)}, v))
	wantState(t, got, api.StateRetired, "")
}

// ---- subjects and items -----------------------------------------------------------------------------------------

func TestAVersionWithoutItsItemIsReferenceNotFound(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	in := NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Now: at(100),
		Versions: []Version{v}, Approvals: []Approval{approval("a", 2, v, api.StateApproved, other)}}
	res := EvaluateNamespace(in)
	if len(res.ToolServers) != 1 || res.ToolServers[0].Exists {
		t.Fatalf("%+v", res.ToolServers)
	}
	got := res.ToolServers[0].Versions[0]
	if got.Accepted || got.AcceptedCode != CodeReferenceNotFound || got.NewUse.Allowed || got.Served || !got.KeepRunning.Allowed {
		t.Fatalf("%+v", got)
	}
	if res.ToolServers[0].Code != CodeReferenceNotFound {
		t.Fatal(res.ToolServers[0].Code)
	}
	// a retirement applies to it all the same
	in.Approvals = append(in.Approvals, approval("r", 3, v, api.StateRetired, other))
	if got := EvaluateNamespace(in).ToolServers[0].Versions[0]; got.State != api.StateRetired {
		t.Fatal(got.State)
	}
	// the twin: with its item it is accepted
	in.ToolServers = []Item{{Name: "vulndb", Created: at(0)}}
	in.Approvals = in.Approvals[:1]
	if got := EvaluateNamespace(in).ToolServers[0].Versions[0]; !got.Accepted || got.State != api.StateApproved {
		t.Fatalf("%+v", got)
	}
}

func TestApprovalsThatNameNoVersionAreSubjectNotFound(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	ghost := serverVersion("vulndb", "9.9.9", author, 1)
	wrongKind := approval("kind", 2, v, api.StateApproved, other)
	wrongKind.Spec.Subject.Kind = api.ToolProfileVersionKind
	in := NamespaceInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Now: at(100),
		ToolServers: []Item{{Name: "vulndb"}}, Versions: []Version{v},
		Approvals: []Approval{approval("ghost", 2, ghost, api.StateApproved, other), wrongKind, approval("fine", 3, v, api.StateApproved, other)}}
	res := EvaluateNamespace(in)
	if len(res.OrphanApprovals) != 2 || res.OrphanApprovals[0].Name != "ghost" || res.OrphanApprovals[1].Name != "kind" {
		t.Fatalf("%+v", res.OrphanApprovals)
	}
	for _, o := range res.OrphanApprovals {
		if o.Accepted || o.Code != CodeSubjectNotFound {
			t.Fatalf("%+v", o)
		}
	}
	if got := res.ToolServers[0].Versions[0]; got.State != api.StateApproved || len(got.Approvals) != 1 {
		t.Fatalf("an approval that names no version leaked into another version: %+v", got)
	}
}

func TestAnObjectNameThatIsNotItemDotVersionIsNotAccepted(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	v.Name = "vulndb.2.0.0"
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, nil))
	if got.Accepted || got.AcceptedCode != CodePolicyViolation {
		t.Fatalf("%+v", got)
	}
}

func TestAVersionThatCannotBeHashedIsNotAcceptedAndNotApprovable(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	v.Spec = []byte(`{"toolServer":"vulndb","version":"1.0.0","publishedBy":"user:author","extra":1.5}`)
	a := Approval{Name: "a", Created: at(2)}
	a.Spec.Subject = api.ApprovalSubject{Kind: v.Kind, Name: v.Name, Hash: "sha256:" + strings.Repeat("a", 64)}
	a.Spec.State, a.Spec.Approver, a.Spec.Reason = api.StateApproved, api.Approver{User: other}, "x"
	got := only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, []Approval{a}))
	if got.Accepted || got.Hash != "" || got.State == api.StateApproved {
		t.Fatalf("%+v", got)
	}
}

// ---- platform approvals -----------------------------------------------------------------------------------------

func TestPlatformApprovalNeedsAPlatformNamespaceOrABreakGlassCreator(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", author, 1)
	pol := Policy{AllowOrigins: testAllow, PlatformApprovers: []string{"system:serviceaccount:platform:helm"}, BreakGlass: []string{"user:root"}}
	cases := []struct {
		name     string
		inNS     string
		creator  string
		accepted bool
	}{
		{"platform namespace, creator unknown (the guard checked it)", platformNS, "", true},
		{"platform namespace, listed applier", platformNS, "system:serviceaccount:platform:helm", true},
		{"platform namespace, unlisted identity", platformNS, "user:mallory", false},
		{"platform namespace, break-glass", platformNS, "user:root", true},
		{"team namespace, creator unknown", teamNS, "", false},
		{"team namespace, listed applier (only a platform namespace)", teamNS, "system:serviceaccount:platform:helm", false},
		{"team namespace, break-glass (it needs a trusted record of who created it; later)", teamNS, "user:root", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			n := Namespace{Name: c.inNS, Mode: api.ModeTwoPerson}
			a := platformApproval("p", 2, v, c.creator)
			r := EvaluateItem(ItemInput{Namespace: n, PlatformNamespace: platformNS, Policy: pol, Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: []Version{v}, Approvals: []Approval{a}})
			got := only(t, r)
			code := CodeAccepted
			if !c.accepted {
				code = CodePlatformApprovalNotAllowed
			}
			wantApproval(t, got, "p", c.accepted, code)
		})
	}
}

func TestAPlatformApprovalIsNotASelfApprovalOrASharedIdentity(t *testing.T) {
	v := serverVersion("vulndb", "1.0.0", saPublisher, 1)
	got := only(t, EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: Namespace{Name: platformNS, Mode: api.ModeTwoPerson}, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{v}, Approvals: []Approval{platformApproval("p", 2, v, "")}}))
	wantApproval(t, got, "p", true, CodeAccepted)
}

// ---- the deny list ----------------------------------------------------------------------------------------------

const digestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

func imageVersion(item, ver, ref string, created int) Version {
	spec := api.ToolServerVersionSpec{ToolServer: item, Version: ver, PublishedBy: author,
		Source: api.ServerSource{Image: &api.ImageSource{Reference: ref, Port: 8080}}, Tools: []api.ToolEntry{{Name: "query", Effect: api.EffectRead}}}
	return serverVersionSpec(spec, created)
}

func TestTheDenyListWinsOverApprovals(t *testing.T) {
	cases := []struct {
		name    string
		version Version
		deny    Policy
		blocked bool
		by      string
	}{
		{"image digest", imageVersion("vulndb", "1.0.0", "ghcr.io/example/osv@"+digestA, 1), Policy{AllowOrigins: testAllow, DenyDigests: []string{digestA}}, true, "digest"},
		{"digest in another repository and another version string", imageVersion("vulndb", "9.9.9", "ghcr.io/other/renamed@"+digestA, 1), Policy{AllowOrigins: testAllow, DenyDigests: []string{digestA}}, true, "digest"},
		{"digest, upper case entry", imageVersion("vulndb", "1.0.0", "ghcr.io/example/osv@"+digestA, 1), Policy{AllowOrigins: testAllow, DenyDigests: []string{strings.ToUpper(digestA)}}, true, "digest"},
		{"digest entry written as a full reference", imageVersion("vulndb", "1.0.0", "ghcr.io/example/osv@"+digestA, 1), Policy{AllowOrigins: testAllow, DenyDigests: []string{"ghcr.io/x/y@" + digestA}}, true, "digest"},
		{"another digest", imageVersion("vulndb", "1.0.0", "ghcr.io/example/osv@"+digestA, 1), Policy{AllowOrigins: testAllow, DenyDigests: []string{"sha256:" + strings.Repeat("b", 64)}}, false, ""},
		{"a tag is not a digest", imageVersion("vulndb", "1.0.0", "ghcr.io/example/osv:"+digestA, 1), Policy{AllowOrigins: testAllow, DenyDigests: []string{digestA}}, false, ""},
		{"remote origin", serverVersion("vulndb", "1.0.0", author, 1), Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example"}}, true, "origin"},
		{"remote origin, any path", serverVersion("vulndb", "1.0.0", author, 1), Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example/mcp/other?x=1"}}, true, "origin"},
		{"remote origin, case and default port", serverVersion("vulndb", "1.0.0", author, 1), Policy{AllowOrigins: testAllow, DenyOrigins: []string{"HTTPS://MCP.VulnDB.example:443/"}}, true, "origin"},
		{"remote origin, another port", serverVersion("vulndb", "1.0.0", author, 1), Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example:8443"}}, false, ""},
		{"remote origin, another scheme", serverVersion("vulndb", "1.0.0", author, 1), Policy{AllowOrigins: testAllow, DenyOrigins: []string{"http://mcp.vulndb.example"}}, false, ""},
		{"remote origin, a host that only starts the same", serverVersion("vulndb", "1.0.0", author, 1), Policy{AllowOrigins: testAllow, DenyOrigins: []string{"https://mcp.vulndb.example.evil"}}, false, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := approval("a", 2, c.version, api.StateApproved, other)
			got := only(t, evalServer(ns(api.ModeSelf), c.deny, []Version{c.version}, []Approval{a}))
			if got.Blocked != c.blocked || got.BlockedBy != c.by {
				t.Fatalf("blocked=%v by=%q", got.Blocked, got.BlockedBy)
			}
			if c.blocked {
				if got.NewUse.Allowed || got.KeepRunning.Allowed || got.Served || got.NewUse.Code != CodeBlocked {
					t.Fatalf("%+v", got)
				}
				wantState(t, got, api.StateApproved, "") // the approval is still an approval; the deny list is stronger
			} else if !got.NewUse.Allowed || !got.Served {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// ---- seeded versions -------------------------------------------------------------------------------------------

// ADR 0033 section 6 says the version string is chart-<first 8 hex of its hash>, and the hash covers the spec, which holds the
// version string: a circle that only a search of 2^32 tries could close. The logic therefore does not check the suffix (reported
// in the pull request); it checks the reserved prefix and the seed list.
func TestChartVersionStringIsReservedToThePlatformNamespace(t *testing.T) {
	v := serverVersion("vulndb", "chart-12345678", author, 1)
	pn := Namespace{Name: platformNS, Mode: api.ModeSelf}
	got := only(t, EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: []Version{v}}))
	if !got.Accepted {
		t.Fatalf("%+v", got)
	}
	got = only(t, evalServer(ns(api.ModeSelf), Policy{AllowOrigins: testAllow}, []Version{v}, nil))
	if got.Accepted || got.AcceptedCode != CodePolicyViolation {
		t.Fatalf("a chart- version in a team namespace: %+v", got)
	}
}

func TestSeedListRetiresAChartVersionThatLeftIt(t *testing.T) {
	v := serverVersion("vulndb", "chart-12345678", "system:serviceaccount:platform:helm", 1)
	a := platformApproval("seed", 2, v, "")
	pn := Namespace{Name: platformNS, Mode: api.ModeTwoPerson}
	run := func(seeds map[string]bool) *VersionResult {
		return only(t, EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
			Versions: []Version{v}, Approvals: []Approval{a}, Seeds: seeds}))
	}
	wantState(t, run(nil), api.StateApproved, "") // no seed list: nothing is retired for leaving it
	wantState(t, run(map[string]bool{hashOf(v): true}), api.StateApproved, "")
	got := run(map[string]bool{"sha256:" + strings.Repeat("0", 64): true})
	wantState(t, got, api.StateRetired, CodeRetired)
	if got.NewUse.Allowed || got.KeepRunning.Allowed || got.Served {
		t.Fatalf("%+v", got)
	}
	// a version that is not a seed is not touched by the list
	plain := serverVersion("vulndb", "1.0.0", author, 1)
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{plain}, Approvals: []Approval{approval("a", 2, plain, api.StateApproved, other)}, Seeds: map[string]bool{}})
	wantState(t, only(t, r), api.StateApproved, "")
}

var _ = rand.Int
