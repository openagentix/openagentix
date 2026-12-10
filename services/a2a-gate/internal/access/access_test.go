package access

import (
	"fmt"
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
	return Config{AgentsNamespace: "kagent", CallerNamespaces: []string{"ci", "teams"}, Grantees: []string{"console"}, Chart: rl}
}

func parse(t *testing.T, e map[string]string) (*Snapshot, error) {
	t.Helper()
	return Parse(e, cfg(t))
}

func TestParseAcceptsAGoodList(t *testing.T) {
	s, err := parse(t, map[string]string{
		"smoke.assistant":    "caller=ci/smoke user=exact:ci:smoke methods=SendMessage",
		"smoke.researcher":   "caller=ci/smoke user=exact:ci:smoke methods=SendMessage,GetTask",
		"team-a.assistant":   "caller=teams/a user=prefix:team-a: methods=SendMessage,SendStreamingMessage",
		"fixedone.assistant": "caller=teams/b user=fixed:team-b:bot methods=SendMessage",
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
	if v, ok := g.ResolveUser(nil); !ok || v != "ci:smoke" {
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
	good := "caller=ci/smoke user=exact:ci:smoke methods=SendMessage"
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
		"a url":                             {"a.b": "caller=ci/smoke user=exact:https://x methods=SendMessage"},
		"method unknown":                    {"a.b": "caller=ci/smoke user=exact:ci:smoke methods=ListTasks"},
		"method push config":                {"a.b": "caller=ci/smoke user=exact:ci:smoke methods=CreateTaskPushNotificationConfig"},
		"method memory":                     {"a.b": "caller=ci/smoke user=exact:ci:smoke methods=SendMessage,memory"},
		"methods twice":                     {"a.b": "caller=ci/smoke user=exact:ci:smoke methods=SendMessage,SendMessage"},
		"methods empty":                     {"a.b": "caller=ci/smoke user=exact:ci:smoke methods="},
		"nine methods":                      {"a.b": "caller=ci/smoke user=exact:ci:smoke methods=" + strings.Repeat("SendMessage,", 8) + "x"},
		"user kind unknown":                 {"a.b": "caller=ci/smoke user=regex:ci:.* methods=SendMessage"},
		"user upper case":                   {"a.b": "caller=ci/smoke user=exact:CI:smoke methods=SendMessage"},
		"user empty value":                  {"a.b": "caller=ci/smoke user=exact: methods=SendMessage"},
		"user too long":                     {"a.b": "caller=ci/smoke user=exact:" + strings.Repeat("a", 129) + " methods=SendMessage"},
		"user prefix not ending in colon":   {"a.b": "caller=ci/smoke user=prefix:ci- methods=SendMessage"},
		"caller namespace not allowed":      {"a.b": "caller=prod/smoke user=exact:x methods=SendMessage"},
		"caller is a chart namespace":       {"a.b": "caller=oa/smoke user=exact:x methods=SendMessage"},
		"caller without slash":              {"a.b": "caller=smoke user=exact:x methods=SendMessage"},
		"caller upper case":                 {"a.b": "caller=ci/Smoke user=exact:x methods=SendMessage"},
		"value over 512 bytes":              {"a.b": good + strings.Repeat(",SendMessage", 60)},
		"same identity and agent twice":     {"a.x": good, "b.x": "caller=ci/smoke user=exact:ci:smoke methods=GetTask"},
		"exact user shared by two callers":  {"a.x": good, "b.y": "caller=teams/b user=exact:ci:smoke methods=SendMessage"},
		"prefix covers another exact":       {"a.x": good, "b.y": "caller=teams/b user=prefix:ci: methods=SendMessage"},
		"prefix inside another prefix":      {"a.x": "caller=ci/a user=prefix:team: methods=SendMessage", "b.y": "caller=teams/b user=prefix:team:x: methods=SendMessage"},
		"overlaps a chart prefix":           {"a.x": "caller=ci/a user=exact:telegram:7 methods=SendMessage"},
		"overlaps a chart exact":            {"a.x": "caller=ci/a user=exact:schedule:nightly methods=SendMessage"},
		"overlaps a chart fixed (key)":      {"a.x": "caller=ci/a user=exact:kourier:b methods=SendMessage"},
		"overlaps the console prefix":       {"a.x": "caller=ci/a user=prefix:console: methods=SendMessage"},
		"grantee with another prefix":       {"a.x": "caller=oa/openagentix-console user=prefix:other: methods=SendMessage"},
		"grantee with an exact user":        {"a.x": "caller=oa/openagentix-console user=exact:console:x methods=SendMessage"},
		"grantee with a wider method":       {"a.x": "caller=oa/openagentix-console user=prefix:console: methods=SendMessage,GetTask"},
		"a chart namespace but not grantee": {"a.x": "caller=gw/bridge user=prefix:telegram: methods=SendMessage"},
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
		"a.x": "caller=ci/a user=prefix:ci: methods=SendMessage",
		"a.y": "caller=ci/a user=exact:ci:one methods=SendMessage",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestShadowedByChartRuleIsIgnoredByTheGate(t *testing.T) {
	// the schedule's ServiceAccount is named by a chart rule: a resource grant for it is accepted by the list and never used
	s, err := parse(t, map[string]string{"nightly.other": "caller=sch/schedule-nightly user=exact:schedule:nightly methods=SendMessage"})
	// sch is not in the caller namespaces, so the list is refused (the controller never writes it)
	if err == nil {
		t.Fatalf("want refusal, got %+v", s)
	}
	c := cfg(t)
	c.CallerNamespaces = append(c.CallerNamespaces, "sch")
	s, err = Parse(map[string]string{"nightly.other": "caller=sch/schedule-nightly user=exact:schedule:nightly methods=SendMessage"}, c)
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
		big[fmt.Sprintf("r%d.a%d", i, i)] = fmt.Sprintf("caller=ci/c%d user=exact:u%d methods=SendMessage", i, i)
	}
	if _, err := parse(t, big); err != nil {
		t.Fatalf("500 entries must fit: %v", err)
	}
	big["one.more"] = "caller=ci/more user=exact:more methods=SendMessage"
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
		if _, err := parse(t, map[string]string{"a.b": "caller=ci/a user=exact:x methods=" + m}); err != nil {
			t.Errorf("%s: %v", m, err)
		}
	}
}
