package registryctl

import (
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// A chart-seeded version (ADR 0033 section 6, Amendment 4 point 7, Amendment 11): its trust comes from the seed list the chart renders and from a platform
// approval. The list reaches the evaluation through Config.Seeds.

// seeded puts one seeded server version and its platform approval in the platform namespace and returns the version object name and its hash.
func (e *env) seeded(item, ver string) (name, hash string) {
	e.item("toolservers", plat, item)
	spec := serverSpec(item, ver, "platform:chart", "https://mcp.vuln.example/mcp")
	name = item + "." + ver
	e.srv.Seed("toolserverversions", map[string]any{"metadata": meta(plat, name), "spec": spec})
	hash = hashOfSpec(spec)
	e.srv.Seed("registryapprovals", map[string]any{"metadata": meta(plat, "chart-"+hash[7:]), "spec": map[string]any{
		"subject": map[string]any{"kind": api.ToolServerVersionKind, "name": name, "hash": hash}, "state": api.StateApproved,
		"approver": map[string]any{"platform": map[string]any{}}, "reason": "seeded"}})
	return name, hash
}

func TestASeededVersionInTheSeedListIsApprovedAndServed(t *testing.T) {
	hash := hashOfSpec(serverSpec("osv", "chart-0a1b2c3d", "platform:chart", "https://mcp.vuln.example/mcp"))
	e := newEnv(t, policy(), func(c *Config) { c.Seeds = []string{hash} })
	name, h := e.seeded("osv", "chart-0a1b2c3d")
	if h != hash {
		t.Fatalf("hash differs between runs: %s %s", h, hash)
	}
	e.start()
	st := e.waitStatus("toolserverversions", plat, name, stateIs("Approved"))
	if cond(st, "Accepted")["status"] != "True" {
		t.Errorf("Accepted: %v", cond(st, "Accepted"))
	}
	it := e.waitStatus("toolservers", plat, "osv", has("Ready", "True", ""))
	if it == nil {
		t.Fatal("the item is not Ready")
	}
}

func TestASeededVersionLeftOutOfTheSeedListIsRetired(t *testing.T) {
	other := "sha256:0000000000000000000000000000000000000000000000000000000000000001"
	e := newEnv(t, policy(), func(c *Config) { c.Seeds = []string{other} })
	name, _ := e.seeded("osv", "chart-0a1b2c3d")
	e.start()
	e.waitStatus("toolserverversions", plat, name, stateIs("Retired"))
}

func TestASeededVersionWithNoSeedListIsNotServed(t *testing.T) {
	e := newEnv(t, policy())
	name, _ := e.seeded("osv", "chart-0a1b2c3d")
	e.start()
	e.waitStatus("toolserverversions", plat, name, func(st map[string]any) bool { return st["hash"] != nil })
	it := e.waitStatus("toolservers", plat, "osv", func(st map[string]any) bool { return cond(st, "Ready") != nil })
	if cond(it, "Ready")["status"] == "True" {
		t.Errorf("an empty seed list must fail closed, but the item is Ready: %v", cond(it, "Ready"))
	}
}

// A seeded profile (ADR 0033 section 6, Amendment 11): its tool gateway is the chart's own and the controller renders none for it, so the gate that holds a
// profile version back until "its gateway" reports ready must not apply, or the profile would never be served. What the controller cannot see, it says is unknown.
func TestASeededProfileIsServedWithTheGatewayGateOn(t *testing.T) {
	sspec := serverSpec("osv", "chart-0a1b2c3d", "platform:chart", "https://mcp.vuln.example/mcp")
	shash := hashOfSpec(sspec)
	pspec := map[string]any{"toolProfile": "lookup", "version": "chart-11223344", "publishedBy": "platform:chart", "codeMode": false, "servers": []any{
		map[string]any{"toolServerVersion": map[string]any{"namespace": plat, "name": "osv.chart-0a1b2c3d", "hash": shash}, "tools": []any{"q"}}}}
	phash := hashOfSpec(pspec)

	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true; c.Seeds = []string{shash, phash} })
	e.seeded("osv", "chart-0a1b2c3d")
	e.item("toolprofiles", plat, "lookup")
	e.srv.Seed("toolprofileversions", map[string]any{"metadata": meta(plat, "lookup.chart-11223344"), "spec": pspec})
	e.srv.Seed("registryapprovals", map[string]any{"metadata": meta(plat, "chart-"+phash[7:]), "spec": map[string]any{
		"subject": map[string]any{"kind": api.ToolProfileVersionKind, "name": "lookup.chart-11223344", "hash": phash}, "state": api.StateApproved,
		"approver": map[string]any{"platform": map[string]any{}}, "reason": "seeded"}})
	e.start()

	st := e.waitStatus("toolprofiles", plat, "lookup", func(st map[string]any) bool { return st["servedVersion"] == "chart-11223344" })
	ready := cond(st, "Ready")
	if ready == nil || ready["status"] != "Unknown" || ready["reason"] != "GatewayUnknown" {
		t.Fatalf("Ready of a seeded profile is Unknown, GatewayUnknown (the chart's gateway is not read here): %v", ready)
	}
	if msg, _ := ready["message"].(string); !strings.Contains(msg, "seeded by the chart") {
		t.Errorf("the message says why: %q", msg)
	}
	res, pres := e.ctl.Profile(plat, "lookup")
	if pres != Present || res.Served != "chart-11223344" {
		t.Errorf("a reference to the seeded profile resolves: %v %+v", pres, res)
	}
}

// A list that is there and empty says that nothing is seeded now: the chart- versions of an earlier value are retired, as with a shorter list. A list that is not
// there (nil) only holds them (ADR 0033 Amendment 11, point 9).
func TestAnEmptySeedListRetiresAChartVersion(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.Seeds = []string{} })
	name, _ := e.seeded("osv", "chart-0a1b2c3d")
	e.start()
	e.waitStatus("toolserverversions", plat, name, stateIs("Retired"))
}

// The origins of the seeded endpoints are not the operator's allow-list: the seeded version on such an origin is served, and a team version on the same origin stays
// blocked by the allow-list (ADR 0033 Amendment 11, point 7).
func TestASeedOriginAdmitsTheSeededVersionAndNotATeamVersion(t *testing.T) {
	pol := policy()
	pol.AllowedRemoteOrigins = nil
	spec := serverSpec("vuln", "chart-0a1b2c3d", "platform:chart", "https://mcp.vuln.example/mcp")
	hash := hashOfSpec(spec)
	e := newEnv(t, pol, func(c *Config) { c.Seeds = []string{hash}; c.SeedOrigins = []string{"https://mcp.vuln.example"} })
	sname, _ := e.seeded("vuln", "chart-0a1b2c3d")
	e.item("toolservers", team, "vuln")
	tname, th := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "a1", api.ToolServerVersionKind, tname, th, api.StateApproved, "alice")
	e.start()
	e.waitStatus("toolserverversions", plat, sname, has("Accepted", "True", ""))
	e.waitStatus("toolservers", plat, "vuln", has("Ready", "True", ""))
	e.waitStatus("toolserverversions", team, tname, has("Accepted", "False", "OriginNotAllowed"))
	e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "Blocked"))
}
