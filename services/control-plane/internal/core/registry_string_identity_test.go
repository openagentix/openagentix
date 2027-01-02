package core

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// The keep of a deprecated seeded version applies to the profile that the stored object carries, and to no other (ADR 0033 Amendment 12, point 5a). "other" is a second
// seeded profile; lookup is approved and other is deprecated, or the reverse.

// twoProfiles gives the environment a second seeded profile "other" that the policy allows, with its own tool server and its own workload access.
func twoProfiles(e *env) {
	th := e.cat.Tools.Toolhive
	o := th.Profiles[0]
	o.Name, o.ToolServer, o.VirtualServer = "other", "toolhive-vmcp-other", "tools-other"
	o.Workload = &catalog.WorkloadAccess{URL: "http://vmcp-tools-other-workload.mcp-tools.svc.cluster.local:4483/mcp", Audience: "openagentix-vmcp-other-workload",
		Namespace: "mcp-tools", PodSelector: map[string]string{"toolhive-name": "tools-other-workload"}, Port: 4483}
	th.Profiles = append(th.Profiles, o)
	e.pol.AllowedProfiles = append(e.pol.AllowedProfiles, "other")
	e.cat.Registry.SeedProfiles = append(e.cat.Registry.SeedProfiles, "other")
}

// answers makes the fake linker answer by the profile the string names.
func answers(fl *fakeLinker, m map[string]registrylink.Decision) {
	fl.sdec = func(d *api.AgentDefinition) registrylink.Decision { return m[d.Spec.ToolProfile] }
}

// setString edits the stored definition: its string names profile now, and the generation moves.
func (e *env) setString(name, profile string, gen int) {
	o, _ := e.srv.Get("agentdefinitions", e.ns, name)
	o["spec"].(map[string]any)["toolProfile"] = profile
	o["metadata"].(map[string]any)["generation"] = float64(gen)
	e.srv.Seed("agentdefinitions", o)
}

func identEnv(t *testing.T, containerAgent bool) (*env, *fakeLinker, *fakeContainerRuntime, string) {
	t.Helper()
	e, fl, fc := strContainerEnv(t)
	twoProfiles(e)
	if containerAgent {
		e.seedContainer("x1", func(s map[string]any) { s["toolProfile"] = "lookup" })
	} else {
		e.seed("x1", nil)
	}
	return e, fl, fc, "x1"
}

// granted says whether the agent's last plan gives access to the profile, and which one.
func granted(e *env, fc *fakeContainerRuntime, containerAgent bool) (bool, string) {
	if containerAgent {
		p := fc.lastPlan()
		if p.ToolAccess == nil {
			return false, ""
		}
		return true, p.ToolAccess.Profile
	}
	p := e.lastPlan()
	return p.GrantsProfileAccess(), p.ToolBackend
}

func TestTheKeepOfADeprecatedVersionIsForTheProfileThatRunsAndForNoOther(t *testing.T) {
	for _, containerAgent := range []bool{false, true} {
		name := map[bool]string{false: "builtin", true: "container"}[containerAgent]
		t.Run(name+" running on lookup moved to a deprecated other", func(t *testing.T) {
			e, fl, fc, n := identEnv(t, containerAgent)
			answers(fl, map[string]registrylink.Decision{"lookup": useStr(), "other": deprecatedStr()})
			e.pass(t)
			if ok, _ := granted(e, fc, containerAgent); !ok {
				t.Fatal("setup: lookup gives access")
			}
			e.setString(n, "other", 2)
			e.pass(t)
			e.pass(t)
			if ok, who := granted(e, fc, containerAgent); ok {
				t.Fatalf("a new use of a deprecated version is refused; the agent got %q", who)
			}
		})
		t.Run(name+" stopped on other, moved to lookup, moved back to a deprecated other", func(t *testing.T) {
			e, fl, fc, n := identEnv(t, containerAgent)
			twoProfiles2 := map[string]registrylink.Decision{"lookup": useStr(), "other": useStr()}
			answers(fl, twoProfiles2)
			e.setString(n, "other", 1)
			e.pass(t)
			twoProfiles2["other"] = refuseStr(registry.CodeToolRetired)
			e.pass(t)
			if ok, _ := granted(e, fc, containerAgent); ok {
				t.Fatal("setup: stopped on other")
			}
			e.setString(n, "lookup", 2)
			e.pass(t)
			if ok, who := granted(e, fc, containerAgent); !ok || who == "" {
				t.Fatal("setup: lookup gives access")
			}
			twoProfiles2["other"] = deprecatedStr()
			e.setString(n, "other", 3)
			e.pass(t)
			e.pass(t)
			if ok, who := granted(e, fc, containerAgent); ok {
				t.Fatalf("the agent that ran lookup got the deprecated other: %q", who)
			}
		})
		t.Run(name+" a refused edit keeps the previous generation, which ran another profile", func(t *testing.T) {
			e, fl, fc, n := identEnv(t, containerAgent)
			answers(fl, map[string]registrylink.Decision{"lookup": useStr(), "other": deprecatedStr()})
			e.pass(t)
			// the previous generation's string is "other" in the record of what was applied: the edit to it is refused by the policy, which keeps the previous
			// generation (lookup) running; the previous spec is answered by the registry, and its stored object is lookup's.
			o, _ := e.srv.Get("agentdefinitions", e.ns, n)
			o["spec"].(map[string]any)["model"] = "gpt-9" // refused by the policy on its own
			o["metadata"].(map[string]any)["generation"] = float64(2)
			e.srv.Seed("agentdefinitions", o)
			// the applied spec names "other" (a deprecated version) while the stored object is lookup's
			d, _ := e.srv.Get("agentdefinitions", e.ns, n)
			d["status"].(map[string]any)["controller"].(map[string]any)["appliedSpec"] = appliedWithProfile(d, "other")
			e.srv.Seed("agentdefinitions", d)
			e.pass(t)
			if ok, who := granted(e, fc, containerAgent); ok && who != "" && who != "lookup" && who != "toolhive-vmcp-lookup" {
				t.Fatalf("the previous generation got %q", who)
			}
			if containerAgent {
				if fc.lastPlan().ToolAccess != nil && fc.lastPlan().ToolAccess.Profile == "other" {
					t.Fatal("the previous generation got other")
				}
			}
		})
	}
}

// failingGet fails the reads of the objects that a runtime stores for an agent.
type failingGet struct {
	Kube
	plurals map[string]bool
}

func (f failingGet) Get(ctx context.Context, r kube.Resource, ns, name string) (kube.Object, error) {
	if f.plurals[r.Plural] {
		return nil, errors.New("read failed")
	}
	return f.Kube.Get(ctx, r, ns, name)
}

// A failed read of the stored object changes nothing: the tools are not kept, not removed, and nothing is written.
func TestAFailedReadOfTheStoredObjectHoldsAndWritesNothing(t *testing.T) {
	for _, containerAgent := range []bool{false, true} {
		name := map[bool]string{false: "builtin", true: "container"}[containerAgent]
		t.Run(name, func(t *testing.T) {
			e, fl, fc, n := identEnv(t, containerAgent)
			answers(fl, map[string]registrylink.Decision{"lookup": useStr()})
			e.pass(t)
			ok, _ := granted(e, fc, containerAgent)
			if !ok {
				t.Fatal("setup")
			}
			answers(fl, map[string]registrylink.Decision{"lookup": deprecatedStr()})
			before := e.objectWrites() + len(e.srv.Matching("PATCH", "/deployments/"))
			realKube := e.c.cfg.Kube
			e.c.cfg.Kube = failingGet{Kube: realKube, plurals: map[string]bool{"agenttemplates": true, "gadgets": true, "deployments": true}}
			e.pass(t)
			e.c.cfg.Kube = realKube
			after := e.objectWrites() + len(e.srv.Matching("PATCH", "/deployments/"))
			if after != before {
				t.Fatalf("a failed read writes nothing: %d -> %d", before, after)
			}
			st := e.status(n)
			wantCond(t, st, "RegistryCurrent", "Unknown", "RegistryUnknown")
		})
	}
}

// appliedWithProfile is the applied spec of a stored definition with another string profile.
func appliedWithProfile(d map[string]any, profile string) string {
	var sp map[string]any
	_ = json.Unmarshal([]byte(d["status"].(map[string]any)["controller"].(map[string]any)["appliedSpec"].(string)), &sp)
	sp["toolProfile"] = profile
	b, _ := json.Marshal(sp)
	return string(b)
}
