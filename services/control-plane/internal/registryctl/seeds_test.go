package registryctl

import (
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
