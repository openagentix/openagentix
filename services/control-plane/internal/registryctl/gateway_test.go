package registryctl

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// Tests of what the gateway controller needs from the status controller (ADR 0033 Amendment 7): a hold on a version, the facts it reports back, and a
// read of the spec of a version.

func approveProfileVersion(e *env, ns, name, approval string) {
	e.t.Helper()
	o, ok := e.srv.Get("toolprofileversions", ns, name)
	if !ok {
		e.t.Fatalf("no profile version %s", name)
	}
	e.approve(ns, approval, api.ToolProfileVersionKind, name, hashOfSpec(o["spec"].(map[string]any)), api.StateApproved, "alice")
}

func TestHeldKeepsTheServedVersionUntilItIsReleased(t *testing.T) {
	e := newEnv(t, policy())
	server, h, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	e.start()
	e.waitStatus("toolprofiles", team, "lookup", func(s map[string]any) bool { return s["servedVersion"] == "1" })

	k := Key{team, api.ToolProfileKind, "lookup"}
	e.ctl.SetHeld(k, registry.Held{{Kind: api.ToolProfileVersionKind, Name: "lookup.2"}: "the tool gateway of version 2 is not ready yet"})
	v2 := e.profileVersion(team, "lookup", "2", "alice", [3]string{team, server, h})
	approveProfileVersion(e, team, v2, "ap2")
	e.quiet()
	if got := e.status("toolprofiles", team, "lookup")["servedVersion"]; got != "1" {
		t.Fatalf("a held version is not served: servedVersion %v, want 1", got)
	}
	res, _ := e.ctl.Profile(team, "lookup")
	if v := res.Version(v2); v == nil || v.NewUse.Allowed || v.NewUse.Code != registry.CodeNotRendered || !strings.Contains(v.NewUse.Message, "not ready yet") {
		t.Fatalf("a held version is refused for new use with the hold's sentence: %+v", v)
	}

	e.ctl.SetHeld(k, nil)
	e.waitStatus("toolprofiles", team, "lookup", func(s map[string]any) bool { return s["servedVersion"] == "2" })
}

func TestSetHeldOnlyStartsAnEvaluationWhenTheHoldChanges(t *testing.T) {
	e := newEnv(t, policy())
	_, _, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	e.start()
	e.waitReady()
	e.quiet()
	k := Key{team, api.ToolProfileKind, "lookup"}
	e.resetTrace()
	e.ctl.SetHeld(k, nil) // nothing held, nothing to change
	e.quiet()
	if n := len(e.trace()); n != 0 {
		t.Fatalf("no change, no evaluation: %d", n)
	}
	h := registry.Held{{Kind: api.ToolProfileVersionKind, Name: "lookup.9"}: "x"}
	e.ctl.SetHeld(k, h)
	e.ctl.SetHeld(k, h)
	e.quiet()
	if n := len(e.trace()); n != 1 {
		t.Fatalf("one change, one evaluation: %d", n)
	}
}

func TestGatewayFactsFillTheStatusOfTheProfileItsVersionsAndItsServers(t *testing.T) {
	e := newEnv(t, policy())
	server, h, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	e.start()
	// no report from a gateway yet: unknown, as before
	e.waitStatus("toolprofiles", team, "lookup", has("Ready", "Unknown", "GatewayUnknown"))

	k := Key{team, api.ToolProfileKind, "lookup"}
	sk := registry.ServerKey{Namespace: team, Name: server}
	facts := func(f VersionGateway, reach string) GatewayFacts {
		return GatewayFacts{Versions: map[string]VersionGateway{v1: f}, Reach: map[registry.ServerKey]string{sk: reach}}
	}

	e.ctl.SetGatewayFacts(k, facts(VersionGateway{Name: "tp-lookup-1a2b3c4d", Tools: []string{"ts-vuln-00000000_q"}, Ready: "True", Message: "ready"}, "true"))
	st := e.waitStatus("toolprofiles", team, "lookup", has("Ready", "True", "Ready"))
	if st["servedVersion"] != "1" {
		t.Errorf("served %v", st["servedVersion"])
	}
	pv := e.waitStatus("toolprofileversions", team, v1, func(s map[string]any) bool { return s["gateway"] == "tp-lookup-1a2b3c4d" })
	if !slices.Equal(anyStrings(pv["tools"]), []string{"ts-vuln-00000000_q"}) {
		t.Errorf("tools: %v", pv["tools"])
	}
	e.waitStatus("toolserverversions", team, server, func(s map[string]any) bool { return s["reachable"] == "true" })

	e.ctl.SetGatewayFacts(k, facts(VersionGateway{Name: "tp-lookup-1a2b3c4d", Tools: []string{"ts-vuln-00000000_q"}, Ready: "False", Message: "one backend is not ready"}, "false"))
	st = e.waitStatus("toolprofiles", team, "lookup", has("Ready", "False", "GatewayNotReady"))
	if m, _ := cond(st, "Ready")["message"].(string); !strings.Contains(m, "one backend is not ready") {
		t.Errorf("message %q", m)
	}
	e.waitStatus("toolserverversions", team, server, func(s map[string]any) bool { return s["reachable"] == "false" })

	e.ctl.SetGatewayFacts(k, facts(VersionGateway{NotRendered: "the cap of 20 gateways for the namespace team is reached (controlPlane.registry.maxGatewaysPerNamespace)"}, "unknown"))
	st = e.waitStatus("toolprofiles", team, "lookup", has("Ready", "False", "NotRendered"))
	if m, _ := cond(st, "Ready")["message"].(string); !strings.Contains(m, "maxGatewaysPerNamespace") {
		t.Errorf("the cap is in the message: %q", m)
	}
	pv = e.waitStatus("toolprofileversions", team, v1, func(s map[string]any) bool { _, has := s["gateway"]; return !has })
	if len(anyStrings(pv["tools"])) != 0 {
		t.Errorf("a version with no gateway has no tool names: %v", pv["tools"])
	}
	e.waitStatus("toolserverversions", team, server, func(s map[string]any) bool { return s["reachable"] == "unknown" })

	e.ctl.SetGatewayFacts(k, facts(VersionGateway{Name: "tp-lookup-1a2b3c4d", Ready: "Unknown", Message: "no report"}, "unknown"))
	e.waitStatus("toolprofiles", team, "lookup", has("Ready", "Unknown", "GatewayUnknown"))
	e.ctl.SetGatewayFacts(k, GatewayFacts{})
	e.waitStatus("toolprofiles", team, "lookup", has("Ready", "Unknown", "GatewayUnknown"))
	_ = h
}

func TestReachableIsTheWorstReportOfTheGatewaysThatHoldTheServer(t *testing.T) {
	e := newEnv(t, policy())
	server, h, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	e.item("toolprofiles", team, "other")
	o1 := e.profileVersion(team, "other", "1", "alice", [3]string{team, server, h})
	approveProfileVersion(e, team, o1, "ap2")
	e.start()
	e.waitReady()
	sk := registry.ServerKey{Namespace: team, Name: server}
	a, b := Key{team, api.ToolProfileKind, "lookup"}, Key{team, api.ToolProfileKind, "other"}
	e.ctl.SetGatewayFacts(a, GatewayFacts{Reach: map[registry.ServerKey]string{sk: "true"}})
	e.waitStatus("toolserverversions", team, server, func(s map[string]any) bool { return s["reachable"] == "true" })
	e.ctl.SetGatewayFacts(b, GatewayFacts{Reach: map[registry.ServerKey]string{sk: "false"}})
	e.waitStatus("toolserverversions", team, server, func(s map[string]any) bool { return s["reachable"] == "false" })
	e.ctl.SetGatewayFacts(b, GatewayFacts{Reach: map[registry.ServerKey]string{sk: "unknown"}})
	e.waitStatus("toolserverversions", team, server, func(s map[string]any) bool { return s["reachable"] == "unknown" })
}

func TestCredentialSecretIsDerivedFromTheSpecAndNamesNoValue(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	spec := serverSpec("vuln", "1", "alice", "https://mcp.vuln.example/mcp")
	spec["source"].(map[string]any)["remote"].(map[string]any)["credential"] = map[string]any{"header": "Authorization", "key": "value"}
	e.srv.Seed("toolserverversions", map[string]any{"metadata": meta(team, "vuln.1"), "spec": spec})
	plain, _ := e.serverVersion(team, "vuln", "2", "alice")
	e.start()
	want, _ := registry.CredentialSecretName(team, "vuln", "https://mcp.vuln.example/mcp")
	e.waitStatus("toolserverversions", team, "vuln.1", func(s map[string]any) bool { return s["credentialSecret"] == want })
	if !strings.HasPrefix(want, "toolserver.team.vuln.") {
		t.Fatalf("name %q", want)
	}
	st := e.waitStatus("toolserverversions", team, plain, stateIs("Draft"))
	if _, has := st["credentialSecret"]; has {
		t.Errorf("a version with no credential has no Secret name: %v", st["credentialSecret"])
	}
}

func TestVersionGivesTheSpecOfAVersionAndSaysAbsentFromNotLoaded(t *testing.T) {
	e := newEnv(t, policy())
	server, h, v1 := profileScene(e)
	_ = h
	if _, p := e.ctl.Version(team, api.ToolServerVersionKind, server); p != NotLoaded {
		t.Fatalf("before the caches are in sync: %v", p)
	}
	e.start()
	e.waitReady()
	until(e.t, "the namespace is loaded", func() bool { _, p := e.ctl.Version(team, api.ToolProfileVersionKind, v1); return p == Present })
	raw, p := e.ctl.Version(team, api.ToolServerVersionKind, server)
	if p != Present {
		t.Fatalf("present: %v", p)
	}
	var spec api.ToolServerVersionSpec
	if err := json.Unmarshal(raw, &spec); err != nil || spec.ToolServer != "vuln" || spec.Source.Remote == nil {
		t.Fatalf("%v %+v", err, spec)
	}
	if _, p := e.ctl.Version(team, api.ToolServerVersionKind, "nope.1"); p != Absent {
		t.Errorf("absent: %v", p)
	}
	if _, p := e.ctl.Version("elsewhere", api.ToolServerVersionKind, server); p != NotLoaded {
		t.Errorf("a namespace that is not served: %v", p)
	}
	if _, p := e.ctl.Version(team, api.ToolServerKind, "vuln"); p != NotLoaded {
		t.Errorf("only the two version kinds: %v", p)
	}
}

func anyStrings(v any) []string {
	var out []string
	l, _ := v.([]any)
	for _, x := range l {
		out = append(out, x.(string))
	}
	return out
}

func TestWithTheGateAVersionIsServedOnlyAfterItsGatewayReportsReady(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true })
	server, h, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	e.start()
	// the first version waits too: a version is served only once its gateway is known to be ready (after a restart the facts are not known yet, and nothing
	// is served on a guess)
	e.quiet()
	if got := e.status("toolprofiles", team, "lookup")["servedVersion"]; got != nil && got != "" {
		t.Fatalf("no gateway facts yet: nothing is served, got %v", got)
	}
	k1 := Key{team, api.ToolProfileKind, "lookup"}
	e.ctl.SetGatewayFacts(k1, GatewayFacts{Versions: map[string]VersionGateway{v1: {Name: "tp-lookup-1", Ready: "True", Message: "ready"}}})
	e.waitStatus("toolprofiles", team, "lookup", func(s map[string]any) bool { return s["servedVersion"] == "1" })

	v2 := e.profileVersion(team, "lookup", "2", "alice", [3]string{team, server, h})
	approveProfileVersion(e, team, v2, "ap2")
	e.quiet()
	if got := e.status("toolprofiles", team, "lookup")["servedVersion"]; got != "1" {
		t.Fatalf("version 2 has no ready gateway: servedVersion %v, want 1", got)
	}
	res, _ := e.ctl.Profile(team, "lookup")
	if v := res.Version(v2); v == nil || v.NewUse.Allowed || v.NewUse.Code != registry.CodeNotRendered || !strings.Contains(v.NewUse.Message, "not ready") {
		t.Fatalf("a version that waits for its gateway is refused for new use, and says why: %+v", v)
	}
	k := Key{team, api.ToolProfileKind, "lookup"}
	e.ctl.SetGatewayFacts(k, GatewayFacts{Versions: map[string]VersionGateway{v1: {Name: "tp-lookup-1", Ready: "True"}, v2: {Name: "tp-lookup-2", Ready: "False", Message: "not ready"}}})
	e.quiet()
	if got := e.status("toolprofiles", team, "lookup")["servedVersion"]; got != "1" {
		t.Fatalf("a gateway that is not ready does not move the served version: %v", got)
	}
	e.ctl.SetGatewayFacts(k, GatewayFacts{Versions: map[string]VersionGateway{v1: {Name: "tp-lookup-1", Ready: "True"}, v2: {Name: "tp-lookup-2", Ready: "True", Message: "ready"}}})
	e.waitStatus("toolprofiles", team, "lookup", func(s map[string]any) bool { return s["servedVersion"] == "2" })
}
