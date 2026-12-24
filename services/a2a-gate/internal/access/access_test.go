package access

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/a2a-gate/internal/rules"
)

const chartRules = `{"callers":[
 {"name":"bridge","serviceAccount":{"namespace":"gw","name":"bridge"},"agents":["kagent/assistant"],"userId":{"prefix":"telegram:"},"methods":["SendMessage"]},
 {"name":"schedule-nightly","serviceAccount":{"namespace":"sch","name":"schedule-nightly"},"agents":["kagent/assistant"],"userId":{"exact":"schedule:nightly"},"methods":["SendMessage"]},
 {"name":"kourier-b","key":true,"agents":["kagent/assistant"],"userId":{"fixed":"kourier:b"}},
 {"name":"console","serviceAccount":{"namespace":"oa","name":"openagentix-console"},"agents":["kagent/assistant"],"userId":{"prefix":"console:"},"methods":["SendMessage","SendStreamingMessage"]}
]}`

func cfg(t *testing.T) Config {
	t.Helper()
	rl, err := rules.Parse([]byte(chartRules))
	if err != nil {
		t.Fatal(err)
	}
	return Config{AgentsNamespace: "kagent", CallerNamespaces: []string{"ci", "teams"}, Grantees: []string{"console"}, AllowedMethods: KnownMethods, Chart: rl}
}

func parse(t *testing.T, e map[string]string) (*Snapshot, error) {
	t.Helper()
	return Parse(e, cfg(t))
}

func TestParseAcceptsAGoodList(t *testing.T) {
	s, err := parse(t, map[string]string{
		"smoke.assistant":    "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage",
		"smoke.researcher":   "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage,GetTask",
		"team-a.assistant":   "caller=teams/a user=prefix:access:teams:a:team-a: methods=SendMessage,SendStreamingMessage",
		"fixedone.assistant": "caller=teams/b user=fixed:access:teams:b:team-b:bot methods=SendMessage",
	})
	if err != nil {
		t.Fatal(err)
	}
	c := s.Identity("ci", "smoke")
	if c == nil || c.Name != "serviceaccount:ci/smoke" {
		t.Fatalf("identity %+v", c)
	}
	if len(c.Agents) != 0 || c.Memory || c.Event != nil {
		t.Fatalf("an identity holds no agents of its own, no memory, no event: %+v", c)
	}
	g := c.Grants["kagent/researcher"]
	if g == nil || g.Access != "kagent/smoke" || !g.AllowsAgent("kagent", "researcher") || g.AllowsAgent("kagent", "assistant") {
		t.Fatalf("grant %+v", g)
	}
	if !g.AllowsMethod("GetTask") || g.AllowsMethod("CancelTask") {
		t.Fatalf("methods %+v", g.Methods)
	}
	if v, ok := g.ResolveUser(nil); !ok || v != "access:ci:smoke:ci:smoke" {
		t.Fatalf("exact user: %q %v", v, ok)
	}
	if s.Identity("ci", "other") != nil || s.Identity("kagent", "smoke") != nil {
		t.Fatal("an identity with no grant must be unknown")
	}
	if s.Len() != 4 {
		t.Fatalf("len %d", s.Len())
	}
}

func TestParseRefusesWholeListOnAnyBadEntry(t *testing.T) {
	good := "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage"
	bad := map[string]map[string]string{
		"key is not two labels":             {"smoke": good},
		"key has three labels":              {"a.b.c": good},
		"key upper case":                    {"Smoke.assistant": good},
		"unknown field":                     {"a.b": good + " memory=true"},
		"repeated field":                    {"a.b": "caller=ci/smoke caller=ci/smoke methods=SendMessage"},
		"reordered fields":                  {"a.b": "user=exact:ci:smoke caller=ci/smoke methods=SendMessage"},
		"two spaces":                        {"a.b": "caller=ci/smoke  user=exact:ci:smoke methods=SendMessage"},
		"tab":                               {"a.b": "caller=ci/smoke\tuser=exact:ci:smoke methods=SendMessage"},
		"trailing newline":                  {"a.b": good + "\n"},
		"a url":                             {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:https://x methods=SendMessage"},
		"method unknown":                    {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=ListTasks"},
		"method push config":                {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=CreateTaskPushNotificationConfig"},
		"method memory":                     {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage,memory"},
		"methods twice":                     {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage,SendMessage"},
		"methods empty":                     {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods="},
		"nine methods":                      {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=" + strings.Repeat("SendMessage,", 8) + "x"},
		"user kind unknown":                 {"a.b": "caller=ci/smoke user=regex:ci:.* methods=SendMessage"},
		"user upper case":                   {"a.b": "caller=ci/smoke user=exact:access:ci:smoke:CI:smoke methods=SendMessage"},
		"user empty value":                  {"a.b": "caller=ci/smoke user=exact: methods=SendMessage"},
		"user too long":                     {"a.b": "caller=ci/smoke user=exact:" + strings.Repeat("a", 129) + " methods=SendMessage"},
		"user prefix not ending in colon":   {"a.b": "caller=ci/smoke user=prefix:access:ci:smoke:ci- methods=SendMessage"},
		"caller namespace not allowed":      {"a.b": "caller=prod/smoke user=exact:access:prod:smoke:x methods=SendMessage"},
		"caller is a chart namespace":       {"a.b": "caller=oa/smoke user=exact:x methods=SendMessage"},
		"caller without slash":              {"a.b": "caller=smoke user=exact:x methods=SendMessage"},
		"caller upper case":                 {"a.b": "caller=ci/Smoke user=exact:x methods=SendMessage"},
		"value over 512 bytes":              {"a.b": good + strings.Repeat(",SendMessage", 60)},
		"same identity and agent twice":     {"a.x": good, "b.x": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=GetTask"},
		"user id not bound to the caller":   {"a.x": "caller=ci/a user=exact:x:y methods=SendMessage"},
		"user id of another caller":         {"a.x": "caller=ci/a user=exact:access:teams:b:x methods=SendMessage"},
		"user id of a longer name":          {"a.x": "caller=ci/a user=exact:access:ci:a.b:x methods=SendMessage"},
		"user id of a default runtime user": {"a.x": "caller=ci/a user=exact:admin@kagent.dev methods=SendMessage"},
		"bound exact with nothing after":    {"a.x": "caller=ci/a user=exact:access:ci:a: methods=SendMessage"},
		"bound fixed with nothing after":    {"a.x": "caller=ci/a user=fixed:access:ci:a: methods=SendMessage"},
		"grantee with another prefix":       {"a.x": "caller=oa/openagentix-console user=prefix:other: methods=SendMessage"},
		"grantee with an exact user":        {"a.x": "caller=oa/openagentix-console user=exact:console:x methods=SendMessage"},
		"grantee with a wider method":       {"a.x": "caller=oa/openagentix-console user=prefix:console: methods=SendMessage,GetTask"},
		"a chart namespace but not grantee": {"a.x": "caller=gw/bridge user=prefix:access:gw:bridge:telegram: methods=SendMessage"},
	}
	for name, e := range bad {
		t.Run(name, func(t *testing.T) {
			s, err := parse(t, e)
			if err == nil || s != nil {
				t.Fatalf("want a refusal, got %+v %v", s, err)
			}
			for _, v := range e {
				if len(v) > 10 && strings.Contains(err.Error(), v[:len(v)/2]) {
					t.Fatalf("the error quotes the content: %v", err)
				}
			}
		})
	}
}

func TestSameIdentityDifferentAgentsMayOverlap(t *testing.T) {
	_, err := parse(t, map[string]string{
		"a.x": "caller=ci/a user=prefix:access:ci:a:ci: methods=SendMessage",
		"a.y": "caller=ci/a user=exact:access:ci:a:ci:one methods=SendMessage",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestShadowedByChartRuleIsIgnoredByTheGate(t *testing.T) {
	// the schedule's ServiceAccount is named by a chart rule: a resource grant for it is accepted by the list and never used
	s, err := parse(t, map[string]string{"nightly.other": "caller=sch/schedule-nightly user=exact:access:sch:schedule-nightly:schedule:nightly methods=SendMessage"})
	// sch is not in the caller namespaces, so the list is refused (the controller never writes it)
	if err == nil {
		t.Fatalf("want refusal, got %+v", s)
	}
	c := cfg(t)
	c.CallerNamespaces = append(c.CallerNamespaces, "sch")
	s, err = Parse(map[string]string{"nightly.other": "caller=sch/schedule-nightly user=exact:access:sch:schedule-nightly:schedule:nightly methods=SendMessage"}, c)
	if err != nil {
		t.Fatal(err)
	}
	if s.Identity("sch", "schedule-nightly") != nil {
		t.Fatal("a grant for a ServiceAccount that a chart rule names must be ignored")
	}
}

func TestGranteeKeepsItsChartRuleAndGainsGrants(t *testing.T) {
	s, err := parse(t, map[string]string{
		"playground.mine":  "caller=oa/openagentix-console user=prefix:console: methods=SendMessage",
		"playground.yours": "caller=oa/openagentix-console user=prefix:console: methods=SendMessage,SendStreamingMessage",
	})
	if err != nil {
		t.Fatal(err)
	}
	c := s.Identity("oa", "openagentix-console")
	if c == nil || len(c.Grants) != 2 || c.Grants["kagent/mine"] == nil {
		t.Fatalf("%+v", c)
	}
	if c.Grants["kagent/mine"].Access != "kagent/playground" {
		t.Fatalf("access %q", c.Grants["kagent/mine"].Access)
	}
	if v, ok := c.Grants["kagent/mine"].ResolveUser([]string{"console:abc"}); !ok || v != "console:abc" {
		t.Fatalf("%q %v", v, ok)
	}
	if _, ok := c.Grants["kagent/mine"].ResolveUser([]string{"console:"}); ok {
		t.Fatal("a prefix needs something after it")
	}
}

func TestLimits(t *testing.T) {
	big := map[string]string{}
	for i := 0; i < MaxEntries; i++ {
		big[fmt.Sprintf("r%d.a%d", i, i)] = fmt.Sprintf("caller=ci/c%d user=exact:access:ci:c%d:u methods=SendMessage", i, i)
	}
	if _, err := parse(t, big); err != nil {
		t.Fatalf("500 entries must fit: %v", err)
	}
	big["one.more"] = "caller=ci/more user=exact:access:ci:more:more methods=SendMessage"
	if _, err := parse(t, big); err == nil {
		t.Fatal("501 entries must be refused")
	}
	// bytes: 500 entries of 512 bytes would be 250 KiB, under 512 KiB; the byte ceiling is for a different shape of list
	if s, err := parse(t, map[string]string{}); err != nil || s.Len() != 0 {
		t.Fatalf("an empty list is valid: %v", err)
	}
}

func TestOnlyKnownMethodsOfTheGate(t *testing.T) {
	for _, m := range []string{"SendMessage", "SendStreamingMessage", "GetTask", "CancelTask", "SubscribeToTask"} {
		if _, err := parse(t, map[string]string{"a.b": "caller=ci/a user=exact:access:ci:a:x methods=" + m}); err != nil {
			t.Errorf("%s: %v", m, err)
		}
	}
}

// A grant is a rule of the same type as a chart rule and goes through the same checks (rules.Caller.Validate), so it has the same
// fields, defaults and refusals (maxInFlight, method names, taskIds, memory, event).
func TestEveryGrantPassesTheChartRuleValidation(t *testing.T) {
	s, err := parse(t, map[string]string{
		"smoke.assistant": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage,SendStreamingMessage,GetTask,CancelTask,SubscribeToTask",
		"team.assistant":  "caller=teams/a user=prefix:access:teams:a:team-a: methods=SendMessage",
		"fix.assistant":   "caller=teams/b user=fixed:access:teams:b:team-b:bot methods=SendMessage",
		"console.helper":  "caller=oa/openagentix-console user=prefix:console: methods=SendMessage",
	})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, id := range [][2]string{{"ci", "smoke"}, {"teams", "a"}, {"teams", "b"}, {"oa", "openagentix-console"}} {
		c := s.Identity(id[0], id[1])
		if c == nil {
			t.Fatalf("no identity %v", id)
		}
		for agent, g := range c.Grants {
			n++
			if err := g.Validate(); err != nil {
				t.Errorf("grant %s of %s: %v", agent, c.Name, err)
			}
			if g.TaskIDs || g.Memory || g.Event != nil || g.Key || g.MaxInFlight != 0 {
				t.Errorf("a grant has the safe defaults of a chart rule (no taskIds, memory, event, key, own cap): %+v", g)
			}
			if g.Name != c.Name {
				t.Errorf("a grant takes the name of its identity: %q vs %q", g.Name, c.Name)
			}
		}
	}
	if n != 4 {
		t.Fatalf("checked %d grants, want 4", n)
	}
}

func TestGrantMethodsAreAlwaysSupportedByTheRuleModel(t *testing.T) {
	for _, m := range KnownMethods {
		if !slices.Contains(rules.SupportedMethods, m) {
			t.Errorf("a grant may list %q but the rule model does not support it", m)
		}
	}
}

// The caller name is the identity, never a name a chart rule can have: two grants of two identities cannot share a conversation
// key, and no grant can take the name of a chart caller (the key of a conversation id holds the caller name and the user id).
func TestGrantCallerNamesAreDistinctAndNeverAChartName(t *testing.T) {
	s, err := parse(t, map[string]string{
		"a.assistant": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage",
		"b.assistant": "caller=teams/smoke user=exact:access:teams:smoke:teams:smoke methods=SendMessage",
		"c.assistant": "caller=ci/other user=exact:access:ci:other:ci:other methods=SendMessage",
		"d.helper":    "caller=oa/openagentix-console user=prefix:console: methods=SendMessage",
	})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, id := range [][2]string{{"ci", "smoke"}, {"teams", "smoke"}, {"ci", "other"}, {"oa", "openagentix-console"}} {
		c := s.Identity(id[0], id[1])
		if c == nil {
			t.Fatalf("no identity %v", id)
		}
		if prev, dup := names[c.Name]; dup {
			t.Errorf("identities %s and %s share the caller name %q", prev, id, c.Name)
		}
		names[c.Name] = id[0] + "/" + id[1]
		if rules.ValidName(c.Name) {
			t.Errorf("%q could be the name of a chart caller", c.Name)
		}
		if cfg(t).Chart.ByName(c.Name) != nil {
			t.Errorf("%q is the name of a chart caller", c.Name)
		}
	}
}

// The longest entry the gate accepts is still a valid caller rule after the new rule fields (a user id starts with its caller, so the caller and the id share the 128 bytes of the id).
func TestTheLongestEntryIsStillAValidRule(t *testing.T) {
	ns := strings.Repeat("a", 63)
	sa := strings.Repeat("b", 50)
	val := "caller=" + ns + "/" + sa + " user=prefix:" + UserIDPrefix(ns, sa) + " methods=CancelTask,GetTask,SendMessage,SendStreamingMessage,SubscribeToTask"
	if len(val) > MaxValueBytes {
		t.Fatalf("test value is %d bytes, over the limit %d", len(val), MaxValueBytes)
	}
	c := cfg(t)
	c.CallerNamespaces = append(c.CallerNamespaces, ns)
	s, err := Parse(map[string]string{strings.Repeat("r", 63) + "." + strings.Repeat("g", 63): val}, c)
	if err != nil {
		t.Fatalf("longest entry: %v (%d bytes)", err, len(val))
	}
	if s.Identity(ns, sa) == nil {
		t.Fatal("longest entry gives no identity")
	}
	t.Logf("longest entry is %d bytes", len(val))
}

// Before the first load there is nothing to grant: a source that was never reloaded denies every identity.
func TestSourceBeforeTheFirstLoadGrantsNothing(t *testing.T) {
	src := NewSource(t.TempDir(), cfg(t), nil)
	if src.Identity("ci", "smoke") != nil || src.Len() != 0 {
		t.Fatal("a source that was never loaded must grant nothing")
	}
}

// Chart callers that overlap each other are the operator's own business: they must not switch off the grants that do not touch them.
const overlappingChartRules = `{"callers":[
 {"name":"bridge","serviceAccount":{"namespace":"gw","name":"bridge"},"agents":["kagent/assistant"],"userId":{"prefix":"telegram:"},"methods":["SendMessage"]},
 {"name":"ops","serviceAccount":{"namespace":"gw","name":"ops"},"agents":["kagent/assistant"],"userId":{"exact":"telegram:ops"},"methods":["SendMessage"]}
]}`

func TestParseIgnoresOverlapBetweenTwoChartCallers(t *testing.T) {
	rl, err := rules.Parse([]byte(overlappingChartRules))
	if err != nil {
		t.Fatal(err)
	}
	c := Config{AgentsNamespace: "kagent", CallerNamespaces: []string{"ci"}, AllowedMethods: KnownMethods, Chart: rl}
	s, err := Parse(map[string]string{"smoke.assistant": "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage"}, c)
	if err != nil {
		t.Fatalf("an unrelated grant must be accepted: %v", err)
	}
	if s.Identity("ci", "smoke") == nil {
		t.Fatal("grant not in the list")
	}

}

// The bound user id makes a meeting of two callers impossible. The overlap check stays as a second line: it still refuses a
// grant whose id is also held by a chart caller (a chart that itself uses the access: namespace).
func TestParseRefusesAGrantThatOverlapsAChartCallerInTheAccessNamespace(t *testing.T) {
	rl, err := rules.Parse([]byte(`{"callers":[
 {"name":"odd","serviceAccount":{"namespace":"gw","name":"odd"},"agents":["kagent/assistant"],"userId":{"prefix":"access:ci:a:"},"methods":["SendMessage"]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	c := Config{AgentsNamespace: "kagent", CallerNamespaces: []string{"ci"}, AllowedMethods: KnownMethods, Chart: rl}
	if _, err := Parse(map[string]string{"a.assistant": "caller=ci/a user=exact:access:ci:a:x methods=SendMessage"}, c); err == nil {
		t.Fatal("a grant that overlaps a chart caller must be refused")
	}
}

func TestUserIDPrefixNamesTheCaller(t *testing.T) {
	if got := UserIDPrefix("ci", "smoke"); got != "access:ci:smoke:" {
		t.Fatal(got)
	}
	if !overlap(space{"prefix", "a:"}, space{"exact", "a:b"}) || overlap(space{"exact", "a"}, space{"exact", "b"}) {
		t.Fatal("overlap")
	}
}

// The operator's allowedMethods are enforced at the gate as well: a list that carries a method the operator did not allow is refused,
// whoever wrote it.
func TestParseEnforcesTheOperatorsAllowedMethods(t *testing.T) {
	c := cfg(t)
	c.AllowedMethods = []string{"SendMessage", "GetTask"}
	ok := map[string]string{"a.x": "caller=ci/a user=exact:access:ci:a:x methods=GetTask,SendMessage"}
	if _, err := Parse(ok, c); err != nil {
		t.Fatalf("allowed methods: %v", err)
	}
	for _, m := range []string{"SendStreamingMessage", "CancelTask", "SendMessage,SubscribeToTask"} {
		if _, err := Parse(map[string]string{"a.x": "caller=ci/a user=exact:access:ci:a:x methods=" + m}, c); err == nil {
			t.Errorf("%s: a method outside allowedMethods must be refused", m)
		}
	}
	// the console's methods are the chart rule's, not allowedMethods
	c.AllowedMethods = []string{"GetTask"}
	if _, err := Parse(map[string]string{"c.x": "caller=oa/openagentix-console user=prefix:console: methods=SendMessage,SendStreamingMessage"}, c); err != nil {
		t.Fatalf("a grantee keeps the methods of its chart rule: %v", err)
	}
	// nothing allowed: no grant of a plain caller
	c.AllowedMethods = nil
	if _, err := Parse(ok, c); err == nil {
		t.Fatal("with no allowed method every plain grant is refused")
	}
}

func TestConfigRefusesAnUnknownAllowedMethod(t *testing.T) {
	c := cfg(t)
	c.AllowedMethods = []string{"SendMessage", "ListTasks"}
	if err := c.Check(); err == nil {
		t.Fatal("ListTasks is not a method a grant may list")
	}
}
