package registry

import (
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// The origins of the chart's seeded endpoints are a list of their own (ADR 0033 Amendment 11, point 7). They let a seeded version count, and nothing else: the operator's
// allow-list stays what the operator wrote, so a team version on the same origin is judged as before.
const seedOrigin = "https://mcp.seeded.example"

func originPolicy(seedOrigins ...string) Policy { return Policy{SeedOrigins: seedOrigins} }

func TestASeedOriginLetsOnlyASeededVersionCount(t *testing.T) {
	seeded := serverVersion("vulndb", "chart-12345678", "platform:chart", 1)
	seeded.Spec = mustJSON(serverSpecAt("vulndb", "chart-12345678", "platform:chart", seedOrigin+"/mcp"))
	pn := Namespace{Name: platformNS, Mode: api.ModeSelf}
	in := ItemInput{Policy: originPolicy(seedOrigin), Namespace: pn, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{seeded}, Approvals: []Approval{platformApproval("p", 2, seeded, "")}, Seeds: map[string]bool{hashOf(seeded): true}}
	got := only(t, EvaluateItem(in))
	if got.Blocked || got.State != api.StateApproved {
		t.Fatalf("the seeded version on a seed origin: blocked %v (%s) state %s", got.Blocked, got.BlockedBy, got.State)
	}

	// the same origin, a version of a team in a team namespace, the operator's list empty: blocked as before
	team := serverVersion("vulndb", "1.0.0", author, 1)
	team.Spec = mustJSON(serverSpecAt("vulndb", "1.0.0", author, seedOrigin+"/mcp"))
	tr := evalServer(ns(api.ModeSelf), originPolicy(seedOrigin), []Version{team}, []Approval{approval("a", 2, team, api.StateApproved, other)})
	tg := only(t, tr)
	if !tg.Blocked || tg.BlockedBy != BlockedByAllowList {
		t.Fatalf("a team version on a seed origin must stay blocked by the allow-list: blocked %v by %q", tg.Blocked, tg.BlockedBy)
	}

	// a version in the platform namespace that is not a chart- version is a team-like version: blocked
	plat := serverVersion("vulndb", "1.0.0", author, 1)
	plat.Spec = mustJSON(serverSpecAt("vulndb", "1.0.0", author, seedOrigin+"/mcp"))
	in.Versions, in.Approvals, in.Seeds = []Version{plat}, []Approval{approval("a", 2, plat, api.StateApproved, other)}, map[string]bool{hashOf(plat): true}
	if pg := only(t, EvaluateItem(in)); !pg.Blocked || pg.BlockedBy != BlockedByAllowList {
		t.Fatalf("a non-chart version of the platform namespace on a seed origin: blocked %v by %q", pg.Blocked, pg.BlockedBy)
	}

	// a chart- version whose hash is not in the seed list is not seeded: blocked (and retired by the list)
	in.Versions, in.Approvals, in.Seeds = []Version{seeded}, []Approval{platformApproval("p", 2, seeded, "")}, map[string]bool{"sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef": true}
	if sg := only(t, EvaluateItem(in)); !sg.Blocked {
		t.Fatalf("a chart- version that is not in the seed list on a seed origin is blocked: %+v", sg)
	}
	// no seed list at all: the same
	in.Seeds = nil
	if sg := only(t, EvaluateItem(in)); !sg.Blocked {
		t.Fatalf("no seed list: blocked")
	}
}

// An empty seed list and a missing one differ (ADR 0033 Amendment 11, point 9): a list that is there and empty says that nothing is seeded now, so the chart- versions of
// an earlier value are retired. A missing list says nothing is known yet: nothing is served, and what runs keeps running.
func TestAnEmptySeedListRetiresAndAMissingOneOnlyHolds(t *testing.T) {
	v := serverVersion("vulndb", "chart-deadbeef", "platform:chart", 0)
	pn := Namespace{Name: platformNS, Mode: api.ModeSelf}
	run := func(seeds map[string]bool) ItemResult {
		return EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: pn, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
			Versions: []Version{v}, Approvals: []Approval{platformApproval("p", 1, v, "")}, Seeds: seeds})
	}
	missing, empty := run(nil), run(map[string]bool{})
	if missing.Served != "" || !missing.Versions[0].KeepRunning.Allowed || missing.Versions[0].State == api.StateRetired {
		t.Errorf("a missing list: served %q keep %v state %s", missing.Served, missing.Versions[0].KeepRunning.Allowed, missing.Versions[0].State)
	}
	if empty.Served != "" || empty.Versions[0].KeepRunning.Allowed || empty.Versions[0].State != api.StateRetired {
		t.Errorf("an empty list: served %q keep %v state %s", empty.Served, empty.Versions[0].KeepRunning.Allowed, empty.Versions[0].State)
	}
}

func serverSpecAt(item, ver, by, url string) api.ToolServerVersionSpec {
	s := serverSpec(item, ver, by)
	s.Source.Remote.URL = url
	return s
}
