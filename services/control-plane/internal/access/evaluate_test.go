package access

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
)

func pol() *catalog.PolicyAccess {
	return &catalog.PolicyAccess{
		CallerNamespaces: []string{"ci", "teams"},
		AllowedMethods:   []string{"SendMessage", "SendStreamingMessage", "GetTask"},
		MaxGrants:        30,
		GateNamespace:    "openagentix-governance",
		Grantees: []catalog.AccessGrantee{{Name: "console", ServiceAccount: api.ServiceAccountRef{Namespace: "oa", Name: "openagentix-console"},
			UserID: api.AccessUserID{Prefix: "console:"}, Methods: []string{"SendMessage"}}},
		Reserved: catalog.AccessReserved{
			ServiceAccounts: []string{"gw/bridge", "oa/openagentix-console"},
			UserIDs: []catalog.AccessReservedUserID{
				{Owner: "gw/bridge", Prefix: "telegram:"},
				{Owner: "oa/openagentix-console", Prefix: "console:"},
				{Owner: "key:kourier-x", Fixed: "kourier:x"},
				{Owner: "sch/schedule-n", Exact: "schedule:n"},
			}},
	}
}

// bind puts the caller's own prefix in front of a user id, as the policy demands, unless the id has it or the caller is a
// chart caller that takes rules (it keeps its own user id rule).
func bind(sa string, u api.AccessUserID) api.AccessUserID {
	ns, n, _ := strings.Cut(sa, "/")
	if pol().Grantee(ns, n) != nil {
		return u
	}
	p := catalog.AccessUserIDPrefix(ns, n)
	add := func(v string) string {
		if v == "" || strings.HasPrefix(v, "access:") {
			return v
		}
		return p + v
	}
	return api.AccessUserID{Exact: add(u.Exact), Prefix: add(u.Prefix), Fixed: add(u.Fixed)}
}

func rule(name, created, sa string, agents []string, user api.AccessUserID, methods ...string) Rule {
	ns, n, _ := strings.Cut(sa, "/")
	user = bind(sa, user)
	var as []api.AccessAgent
	for _, a := range agents {
		as = append(as, api.AccessAgent{Name: a})
	}
	return Rule{Name: name, Generation: 1, Created: created, Spec: api.AccessSpec{
		Caller: api.AccessCaller{ServiceAccount: &api.ServiceAccountRef{Namespace: ns, Name: n}}, Agents: as, UserID: user, Methods: methods}}
}

func ex(v string) api.AccessUserID { return api.AccessUserID{Exact: v} }
func pf(v string) api.AccessUserID { return api.AccessUserID{Prefix: v} }

func eval(p *catalog.PolicyAccess, rs ...Rule) Result { return Evaluate(rs, p, "kagent") }

func want(t *testing.T, r Result, name string, accepted bool, reason string) *Verdict {
	t.Helper()
	v := r.Verdicts[name]
	if v == nil {
		t.Fatalf("no verdict for %s", name)
	}
	if v.Accepted != accepted || v.Reason != reason {
		t.Fatalf("%s: accepted=%v reason=%s (%s %v), want %v %s", name, v.Accepted, v.Reason, v.Message, v.Violations, accepted, reason)
	}
	if !api.ValidAccessReason(api.CondAccepted, v.Reason) {
		t.Fatalf("%s: reason %q is not in the documented table", name, v.Reason)
	}
	return v
}

func TestAcceptedRulePublishesOneEntryPerAgentInAFixedShape(t *testing.T) {
	r := eval(pol(), rule("smoke", "2026-01-01T00:00:00Z", "ci/smoke", []string{"b", "a"}, ex("ci:smoke"), "SendStreamingMessage", "SendMessage"))
	v := want(t, r, "smoke", true, "Accepted")
	if v.Caller != "serviceaccount:ci/smoke" || !slices.Equal(v.Agents, []string{"kagent/a", "kagent/b"}) || !slices.Equal(v.Methods, []string{"SendMessage", "SendStreamingMessage"}) {
		t.Fatalf("%+v", v)
	}
	if r.Entries["smoke.a"] != "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage,SendStreamingMessage" || len(r.Entries) != 2 {
		t.Fatalf("%v", r.Entries)
	}
}

func TestEncodingIsStableOverInputOrder(t *testing.T) {
	a := rule("a", "2026-01-01T00:00:00Z", "ci/a", []string{"x"}, ex("ci:a"), "SendMessage")
	b := rule("b", "2026-01-02T00:00:00Z", "teams/b", []string{"x", "y"}, pf("team-b:"), "SendMessage", "GetTask")
	r1, r2 := eval(pol(), a, b), eval(pol(), b, a)
	if fmt.Sprint(r1.Entries) != fmt.Sprint(r2.Entries) || Hash(r1.Entries) != Hash(r2.Entries) {
		t.Fatal("the list is a pure function of the objects")
	}
}

func TestPolicyViolations(t *testing.T) {
	ok := func() Rule {
		return rule("r", "2026-01-01T00:00:00Z", "ci/smoke", []string{"a"}, ex("ci:smoke"), "SendMessage")
	}
	cases := map[string]struct {
		mut  func(*Rule)
		pol  func(*catalog.PolicyAccess)
		part string
	}{
		"caller namespace not allowed": {func(r *Rule) { r.Spec.Caller.ServiceAccount.Namespace = "prod" }, nil, "callerNamespaces"},
		"no caller":                    {func(r *Rule) { r.Spec.Caller.ServiceAccount = nil }, nil, "caller"},
		"caller name upper case":       {func(r *Rule) { r.Spec.Caller.ServiceAccount.Name = "Smoke" }, nil, "ServiceAccount name"},
		"empty callerNamespaces":       {nil, func(p *catalog.PolicyAccess) { p.CallerNamespaces = nil }, "callerNamespaces"},
		"no agents":                    {func(r *Rule) { r.Spec.Agents = nil }, nil, "agents"},
		"17 agents": {func(r *Rule) {
			r.Spec.Agents = nil
			for i := 0; i < 17; i++ {
				r.Spec.Agents = append(r.Spec.Agents, api.AccessAgent{Name: fmt.Sprintf("a%d", i)})
			}
		}, nil, "1 to 16"},
		"agent name with a dot":        {func(r *Rule) { r.Spec.Agents[0].Name = "a.b" }, nil, "DNS label"},
		"agent name upper case":        {func(r *Rule) { r.Spec.Agents[0].Name = "Agent" }, nil, "DNS label"},
		"agent twice":                  {func(r *Rule) { r.Spec.Agents = append(r.Spec.Agents, api.AccessAgent{Name: "a"}) }, nil, "twice"},
		"no user id rule":              {func(r *Rule) { r.Spec.UserID = api.AccessUserID{} }, nil, "exactly one"},
		"two user id rules":            {func(r *Rule) { r.Spec.UserID.Prefix = "ci:" }, nil, "exactly one"},
		"user id upper case":           {func(r *Rule) { r.Spec.UserID = ex("CI:smoke") }, nil, "a-z"},
		"user id 129 chars":            {func(r *Rule) { r.Spec.UserID = ex(strings.Repeat("a", 129)) }, nil, "a-z"},
		"user id with a space":         {func(r *Rule) { r.Spec.UserID = ex("a b") }, nil, "a-z"},
		"prefix without a colon":       {func(r *Rule) { r.Spec.UserID = pf("ci-") }, nil, "end with ':'"},
		"no methods":                   {func(r *Rule) { r.Spec.Methods = nil }, nil, "methods"},
		"nine methods":                 {func(r *Rule) { r.Spec.Methods = slices.Repeat([]string{"SendMessage"}, 9) }, nil, "methods"},
		"method twice":                 {func(r *Rule) { r.Spec.Methods = []string{"SendMessage", "SendMessage"} }, nil, "twice"},
		"method not allowed by policy": {func(r *Rule) { r.Spec.Methods = []string{"CancelTask"} }, nil, "allowedMethods"},
		"ListTasks never":              {func(r *Rule) { r.Spec.Methods = []string{"ListTasks"} }, func(p *catalog.PolicyAccess) { p.AllowedMethods = append(p.AllowedMethods, "ListTasks") }, "allowedMethods"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := ok()
			if c.mut != nil {
				c.mut(&r)
			}
			p := pol()
			if c.pol != nil {
				c.pol(p)
			}
			res := eval(p, r)
			v := want(t, res, "r", false, "PolicyViolation")
			if !strings.Contains(strings.Join(v.Violations, " | "), c.part) {
				t.Fatalf("violations %v do not mention %q", v.Violations, c.part)
			}
			if len(res.Entries) != 0 || len(v.Entries) != 0 {
				t.Fatal("a refused rule publishes nothing")
			}
		})
	}
}

func TestRuleNameMustBeADNSLabel(t *testing.T) {
	r := rule("a.b", "2026-01-01T00:00:00Z", "ci/x", []string{"a"}, ex("ci:x"), "SendMessage")
	v := want(t, eval(pol(), r), "a.b", false, "PolicyViolation")
	if !strings.Contains(strings.Join(v.Violations, " "), "metadata.name") {
		t.Fatalf("%v", v.Violations)
	}
}

func TestNamespaceOtherThanTheAgentsNamespaceIsRefused(t *testing.T) {
	r := rule("x", "2026-01-01T00:00:00Z", "ci/x", []string{"a"}, ex("ci:x"), "SendMessage")
	r.Namespace = "other"
	want(t, eval(pol(), r), "x", false, "PolicyViolation")
}

func TestConflictSameIdentityAndAgentOlderWins(t *testing.T) {
	old := rule("old", "2026-01-01T00:00:00Z", "ci/smoke", []string{"a"}, ex("ci:smoke"), "SendMessage")
	nw := rule("new", "2026-02-01T00:00:00Z", "ci/smoke", []string{"a", "b"}, ex("ci:smoke"), "GetTask")
	r := eval(pol(), nw, old)
	want(t, r, "old", true, "Accepted")
	v := want(t, r, "new", false, "Conflict")
	if !strings.Contains(v.Message, "old") {
		t.Fatalf("the message names the other rule: %q", v.Message)
	}
	if _, has := r.Entries["new.b"]; has {
		t.Fatal("a conflicted rule publishes nothing, not even its other agents")
	}
	// the newer takes over after the older is deleted
	r = eval(pol(), nw)
	want(t, r, "new", true, "Accepted")
}

func TestSameCreationTimeBreaksTheTieByName(t *testing.T) {
	a := rule("a", "2026-01-01T00:00:00Z", "ci/s", []string{"x"}, ex("ci:s"), "SendMessage")
	b := rule("b", "2026-01-01T00:00:00Z", "ci/s", []string{"x"}, ex("ci:s"), "SendMessage")
	r := eval(pol(), b, a)
	want(t, r, "a", true, "Accepted")
	want(t, r, "b", false, "Conflict")
}

// The bound user id makes a meeting of two callers impossible. The overlap check stays as a second line: it refuses a rule whose id
// is also held by a chart caller that uses the access: namespace.
func TestUserIDSpacesOfDifferentCallersMayNotOverlap(t *testing.T) {
	p := pol()
	p.Reserved.UserIDs = append(p.Reserved.UserIDs, catalog.AccessReservedUserID{Owner: "gw/odd", Prefix: "access:teams:b:"})
	cases := map[string]Rule{
		"chart prefix covers it": rule("o", "2026-02-01T00:00:00Z", "teams/b", []string{"x"}, ex("access:teams:b:1"), "SendMessage"),
		"same chart prefix":      rule("o", "2026-02-01T00:00:00Z", "teams/b", []string{"x"}, pf("access:teams:b:"), "SendMessage"),
	}
	for name, o := range cases {
		t.Run(name, func(t *testing.T) { want(t, eval(p, o), "o", false, "Conflict") })
	}
	// a rule of another caller is disjoint by construction, and the same identity may hold overlapping spaces for different agents
	a := rule("a", "2026-01-01T00:00:00Z", "ci/a", []string{"x"}, pf("team:"), "SendMessage")
	same := rule("same", "2026-02-01T00:00:00Z", "ci/a", []string{"y"}, ex("team:1"), "SendMessage")
	other := rule("dis", "2026-02-02T00:00:00Z", "teams/b", []string{"x"}, pf("team:"), "SendMessage")
	r := eval(pol(), a, same, other)
	want(t, r, "same", true, "Accepted")
	want(t, r, "dis", true, "Accepted")
}

func TestShadowedByChartIsPublishedAndTheChartIdentitysOwnIDsAreNotAConflict(t *testing.T) {
	r := rule("bridge-copy", "2026-01-01T00:00:00Z", "gw/bridge", []string{"x"}, pf("telegram:"), "SendMessage")
	p := pol()
	p.CallerNamespaces = append(p.CallerNamespaces, "gw")
	res := eval(p, r)
	want(t, res, "bridge-copy", true, "ShadowedByChart")
	if res.Entries["bridge-copy.x"] == "" {
		t.Fatal("the shadowed rule is published: it takes over with no gap when the chart entry goes")
	}
}

func TestShadowedRuleStillNeedsAnAllowedNamespace(t *testing.T) {
	// the chart namespaces are not in callerNamespaces: a rule for the bridge is a policy violation (ADR 0016)
	r := rule("b", "2026-01-01T00:00:00Z", "gw/bridge", []string{"x"}, pf("telegram:"), "SendMessage")
	want(t, eval(pol(), r), "b", false, "PolicyViolation")
}

func TestGranteeConsole(t *testing.T) {
	good := rule("play", "2026-01-01T00:00:00Z", "oa/openagentix-console", []string{"mine"}, pf("console:"), "SendMessage")
	res := eval(pol(), good)
	want(t, res, "play", true, "Accepted")
	if res.Entries["play.mine"] != "caller=oa/openagentix-console user=prefix:console: methods=SendMessage" {
		t.Fatalf("%v", res.Entries)
	}
	bad := map[string]Rule{
		"another prefix":  rule("p", "2026-01-01T00:00:00Z", "oa/openagentix-console", []string{"mine"}, pf("other:"), "SendMessage"),
		"exact":           rule("p", "2026-01-01T00:00:00Z", "oa/openagentix-console", []string{"mine"}, ex("console:x"), "SendMessage"),
		"longer prefix":   rule("p", "2026-01-01T00:00:00Z", "oa/openagentix-console", []string{"mine"}, pf("console:a:"), "SendMessage"),
		"wider methods":   rule("p", "2026-01-01T00:00:00Z", "oa/openagentix-console", []string{"mine"}, pf("console:"), "SendMessage", "GetTask"),
		"streaming extra": rule("p", "2026-01-01T00:00:00Z", "oa/openagentix-console", []string{"mine"}, pf("console:"), "SendStreamingMessage"),
	}
	for name, r := range bad {
		t.Run(name, func(t *testing.T) { want(t, eval(pol(), r), "p", false, "PolicyViolation") })
	}
	// the grantee's own user id space is not a conflict with itself, and a second rule for the same agent is
	two := rule("play2", "2026-02-01T00:00:00Z", "oa/openagentix-console", []string{"mine"}, pf("console:"), "SendMessage")
	want(t, eval(pol(), good, two), "play2", false, "Conflict")
}

func TestLimits(t *testing.T) {
	p := pol()
	p.MaxGrants = 2
	var rs []Rule
	for i := 0; i < 3; i++ {
		rs = append(rs, rule(fmt.Sprintf("r%d", i), fmt.Sprintf("2026-01-0%dT00:00:00Z", i+1), fmt.Sprintf("ci/c%d", i), []string{"a"}, ex(fmt.Sprintf("u%d", i)), "SendMessage"))
	}
	r := eval(p, rs...)
	want(t, r, "r0", true, "Accepted")
	want(t, r, "r1", true, "Accepted")
	want(t, r, "r2", false, "LimitReached")

	// entries: 31 rules of 16 agents is 496; the 32nd would pass 500 when maxGrants allowed it
	p = pol()
	p.MaxGrants = 31
	var agents []string
	for i := 0; i < 16; i++ {
		agents = append(agents, fmt.Sprintf("a%d", i))
	}
	rs = nil
	for i := 0; i < 32; i++ {
		rs = append(rs, rule(fmt.Sprintf("r%02d", i), fmt.Sprintf("2026-01-%02dT00:00:00Z", i+1), fmt.Sprintf("ci/c%d", i), agents, ex(fmt.Sprintf("u%d", i)), "SendMessage"))
	}
	r = eval(p, rs...)
	if len(r.Entries) != 31*16 {
		t.Fatalf("%d entries", len(r.Entries))
	}
	want(t, r, "r31", false, "LimitReached")
	// the list always fits the gate and the guard
	if len(r.Entries) > api.MaxAccessEntries {
		t.Fatal("more entries than the ceiling")
	}
	total := 0
	for k, v := range r.Entries {
		total += len(k) + len(v)
	}
	if total > api.MaxAccessBytes {
		t.Fatalf("%d bytes", total)
	}
}

func TestAnEntryOverTheValueLimitIsRefusedNotTruncated(t *testing.T) {
	// a caller whose own prefix leaves no room in the 128 bytes of a user id cannot have a rule; the value stays far under 512 bytes
	ns := strings.Repeat("n", 60)
	p := pol()
	p.CallerNamespaces = []string{ns}
	p.AllowedMethods = api.AccessMethods
	long := rule("r", "2026-01-01T00:00:00Z", ns+"/"+strings.Repeat("s", 253), []string{"a"}, ex(strings.Repeat("u", 128)), api.AccessMethods...)
	v := want(t, eval(p, long), "r", false, "PolicyViolation")
	if !strings.Contains(strings.Join(v.Violations, " "), "128") {
		t.Fatalf("%v", v.Violations)
	}
}

func TestTheLargestListIsWithinTheCeilings(t *testing.T) {
	// 500 entries of the largest value the controller accepts stay far below the byte ceiling (and the gate's 512 KiB)
	if api.MaxAccessEntries*(127+MaxValueBytes) > api.MaxAccessBytes {
		t.Fatalf("the ceilings disagree: %d bytes at most vs %d", api.MaxAccessEntries*(127+MaxValueBytes), api.MaxAccessBytes)
	}
}

func TestMemoryFieldsAreNotPublishable(t *testing.T) {
	r := eval(pol(), rule("r", "2026-01-01T00:00:00Z", "ci/s", []string{"a"}, ex("ci:s"), "SendMessage"))
	for k, v := range r.Entries {
		if strings.Contains(k+v, "memory") || strings.Contains(v, "http") {
			t.Fatalf("%s %s", k, v)
		}
	}
}

func TestDeletingRulesAreAbsent(t *testing.T) {
	a := rule("a", "2026-01-01T00:00:00Z", "ci/s", []string{"x"}, ex("ci:s"), "SendMessage")
	a.Deleting = true
	b := rule("b", "2026-02-01T00:00:00Z", "ci/s", []string{"x"}, ex("ci:s"), "SendMessage")
	r := eval(pol(), a, b)
	want(t, r, "b", true, "Accepted")
	if r.Verdicts["a"] != nil {
		t.Fatal("a rule being deleted has no verdict and holds nothing")
	}
}

func TestUserIDMustStartWithItsOwnCaller(t *testing.T) {
	cases := map[string]struct {
		sa   string
		user api.AccessUserID
		ok   bool
	}{
		"exact bound":          {"ci/smoke", ex("access:ci:smoke:alice"), true},
		"prefix bound":         {"ci/smoke", pf("access:ci:smoke:"), true},
		"prefix deeper":        {"ci/smoke", pf("access:ci:smoke:team-a:"), true},
		"fixed bound":          {"ci/smoke", api.AccessUserID{Fixed: "access:ci:smoke:bot"}, true},
		"not bound":            {"ci/smoke", ex("alice"), false},
		"another caller":       {"ci/smoke", ex("access:teams:b:alice"), false},
		"a longer name":        {"ci/smoke", ex("access:ci:smoke.x:alice"), false},
		"exact with no rest":   {"ci/smoke", ex("access:ci:smoke:"), false},
		"a runtime default id": {"ci/smoke", ex("admin@kagent.dev"), false},
		"prefix of all":        {"ci/smoke", pf("access:"), false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			rl := rule("r", "2026-01-01T00:00:00Z", c.sa, []string{"a"}, api.AccessUserID{}, "SendMessage")
			rl.Spec.UserID = c.user // as written, not bound by the helper
			r := eval(pol(), rl)
			if c.ok {
				want(t, r, "r", true, "Accepted")
				return
			}
			v := want(t, r, "r", false, "PolicyViolation")
			if !strings.Contains(strings.Join(v.Violations, " "), "access:ci:smoke:") {
				t.Fatalf("the sentence must say what the id starts with: %v", v.Violations)
			}
		})
	}
}
