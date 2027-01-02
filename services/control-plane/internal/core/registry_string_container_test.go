package core

import (
	"reflect"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/plan"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// A string toolProfile of a profile that the chart seeded is governed for every runtime that gets tool access from it (ADR 0033 Amendment 12): the builtin runtime
// (a backend and tools) and the container runtime (workload access). A container agent is also what "bring your own A2A agent" runs as.

func openLookupWorkload(c *catalog.Catalog) {
	c.Tools.Toolhive.Profiles[0].Workload = &catalog.WorkloadAccess{URL: "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp",
		Audience: "openagentix-vmcp-lookup-workload", Namespace: "mcp-tools", PodSelector: map[string]string{"toolhive-name": "tools-lookup-workload"}, Port: 4483}
}

// strContainerEnv is a registry environment with the container runtime too. The chart seeded "lookup" and opened it to container agents.
func strContainerEnv(t *testing.T) (*env, *fakeLinker, *fakeContainerRuntime) {
	t.Helper()
	e, fl := strEnv(t)
	openLookupWorkload(e.cat)
	e.cat.Adapters.Runtimes = map[string]string{"builtin": "kagent", "container": "container"}
	e.pol.AllowedRuntimes = []string{"builtin", "container"}
	e.pol.Runtimes.Container.Images = []string{"ghcr.io/acme/agents/"}
	fc := &fakeContainerRuntime{ready: plan.Readiness{Ready: true, Reason: "Ready"}}
	cfg := e.c.cfg
	cfg.Runtimes[api.RuntimeContainer] = fc
	cfg.Routes = &fakeRoutes{set: map[string]bool{}}
	e.c = New(cfg)
	return e, fl, fc
}

func (f *fakeContainerRuntime) lastPlan() plan.Plan {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.last
}

func runningContainerStr(t *testing.T) (*env, *fakeLinker, *fakeContainerRuntime) {
	t.Helper()
	e, fl, fc := strContainerEnv(t)
	e.seedContainer("c1", func(s map[string]any) { s["toolProfile"] = "lookup" })
	e.pass(t)
	wantCond(t, e.status("c1"), "Ready", "True", "Ready")
	if fc.lastPlan().ToolAccess == nil {
		t.Fatal("setup: a yes gives the workload access")
	}
	return e, fl, fc
}

// Must never: a container agent keeps the tool access of a profile that the registry retired or denied.
func TestAContainerAgentOnASeededProfileLosesToolAccessOnRetireAndOnDeny(t *testing.T) {
	for code, reasons := range map[string][2]string{
		registry.CodeToolRetired:       {"ToolRetired", "ToolRetired"},
		registry.CodeToolBlocked:       {"ToolBlocked", "ToolBlocked"},
		registry.CodeReferenceNotFound: {"ToolStopped", "ReferenceNotFound"},
	} {
		t.Run(code, func(t *testing.T) {
			e, fl, fc := runningContainerStr(t)
			keys := e.keyCount()
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(code) }
			e.pass(t)
			if fc.lastPlan().ToolAccess != nil {
				t.Fatalf("the stopped agent still has tool access: %+v", fc.lastPlan().ToolAccess)
			}
			st := e.status("c1")
			wantCond(t, st, "ToolsAvailable", "False", reasons[0])
			wantCond(t, st, "RegistryCurrent", "False", reasons[1])
			wantCond(t, st, "Ready", "True", "Ready")
			if _, ok := e.srv.Get("deployments", workloadNS, "c1"); !ok || e.keyCount() != keys {
				t.Fatal("the agent and its key stay")
			}
			e.pass(t)
			if fc.lastPlan().ToolAccess != nil {
				t.Fatal("stays stopped")
			}
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return useStr() }
			e.pass(t)
			if fc.lastPlan().ToolAccess == nil {
				t.Fatal("a new seed brings the access back")
			}
			wantCond(t, e.status("c1"), "RegistryCurrent", "True", "Current")
		})
	}
}

// A stopped builtin string agent that is edited to the container runtime, with the same profile, does not get the access back.
func TestAStoppedStringAgentEditedToContainerStaysWithoutToolAccess(t *testing.T) {
	e, fl, fc := strContainerEnv(t)
	e.seed("a1", nil)
	e.pass(t)
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(registry.CodeToolRetired) }
	e.pass(t)
	wantCond(t, e.status("a1"), "ToolsAvailable", "False", "ToolRetired")
	o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
	spec := o["spec"].(map[string]any)
	delete(spec, "tools")
	delete(spec, "instructions")
	spec["runtime"] = map[string]any{"type": "container", "container": map[string]any{"image": imageRef, "port": float64(8080)}}
	o["metadata"].(map[string]any)["generation"] = float64(2)
	e.srv.Seed("agentdefinitions", o)
	e.pass(t)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Accepted", "True", "Accepted")
	if _, ok := e.srv.Get("deployments", workloadNS, "a1"); !ok {
		t.Fatalf("the container agent is written: %+v", st.Conditions)
	}
	if fc.lastPlan().ToolAccess != nil {
		t.Fatalf("the stopped profile gives the container agent access again: %+v", fc.lastPlan().ToolAccess)
	}
	wantCond(t, st, "ToolsAvailable", "False", "ToolRetired")
}

// A new container agent that is refused or waits is treated as a new builtin one: nothing is written.
func TestANewContainerStringAgentThatIsRefusedOrWaitsWritesNothing(t *testing.T) {
	for name, dec := range map[string]registrylink.Decision{
		"refused": refuseStr(registry.CodeToolRetired),
		"waits":   {Kind: registrylink.KindAwait, Res: registry.Resolution{Message: "the version waits"}},
	} {
		t.Run(name, func(t *testing.T) {
			e, fl, _ := strContainerEnv(t)
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return dec }
			e.seedContainer("c1", func(s map[string]any) { s["toolProfile"] = "lookup" })
			e.pass(t)
			if _, ok := e.srv.Get("deployments", workloadNS, "c1"); ok {
				t.Fatal("nothing is written for a new agent that the registry does not allow")
			}
			if fl.sresolves["kagent/c1"] == 0 {
				t.Fatal("the registry was not asked")
			}
		})
	}
}

// Must never: a container agent on a profile that the chart did not seed, or one with no profile, is answered differently. With the registry off the plan and the
// objects are the same as without it.
func TestAContainerAgentOffTheRegistryPathIsUnchanged(t *testing.T) {
	base, bfc, _ := containerEnv(t)
	openLookupWorkload(base.cat)
	base.seedContainer("c1", func(s map[string]any) { s["toolProfile"] = "lookup" })
	base.pass(t)

	e, fl, fc := strContainerEnv(t)
	e.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{"other"}} // "lookup" is not seeded
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision {
		t.Error("asked for a profile that was not seeded")
		return refuseStr(registry.CodeToolRetired)
	}
	e.seedContainer("c1", func(s map[string]any) { s["toolProfile"] = "lookup" })
	e.seedContainer("c2", nil) // no profile: the registry has nothing to say
	e.pass(t)
	e.pass(t)
	if !reflect.DeepEqual(bfc.lastPlan().ToolAccess, fc.lastPlan().ToolAccess) && fc.lastPlan().Name == "c1" {
		t.Fatalf("the plan differs: %+v / %+v", bfc.lastPlan().ToolAccess, fc.lastPlan().ToolAccess)
	}
	a, _ := base.srv.Get("deployments", workloadNS, "c1")
	b, _ := e.srv.Get("deployments", workloadNS, "c1")
	if !reflect.DeepEqual(a["spec"], b["spec"]) {
		t.Fatalf("the Deployment differs:\n%v\n%v", a["spec"], b["spec"])
	}
	if e.status("c1").Condition("RegistryCurrent").Type != "" || e.status("c2").Condition("RegistryCurrent").Type != "" {
		t.Fatal("no registry condition off the registry path")
	}
	if len(fl.sresolves) != 0 || len(fl.speeks) != 0 {
		t.Fatalf("%v", fl.sresolves)
	}

	// registry off entirely: no linker in the controller
	off, ofc, _ := containerEnv(t)
	openLookupWorkload(off.cat)
	off.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{"lookup"}}
	off.seedContainer("c1", func(s map[string]any) { s["toolProfile"] = "lookup" })
	off.pass(t)
	if !reflect.DeepEqual(bfc.lastPlan(), ofc.lastPlan()) {
		t.Fatalf("registry off changed the plan")
	}
	o, _ := off.srv.Get("deployments", workloadNS, "c1")
	if !reflect.DeepEqual(a["spec"], o["spec"]) {
		t.Fatal("registry off changed the Deployment")
	}
}

// The single decision point: for every runtime type a stopped string profile leaves no tool access in the plan, and a runtime that reads the profile from the
// catalog without passing it fails here. A new runtime type has to be added to the table.
func TestEveryRuntimeTypeStopsAStringProfileThroughTheSameDecisionPoint(t *testing.T) {
	for _, rt := range catalog.RuntimeTypes() {
		t.Run(rt, func(t *testing.T) {
			var e *env
			var fl *fakeLinker
			var name string
			switch rt {
			case api.RuntimeBuiltin:
				e, fl = runningStr(t)
				name = "a1"
			case api.RuntimeContainer:
				e, fl, _ = runningContainerStr(t)
				name = "c1"
			default:
				t.Fatalf("runtime type %q has no fixture in this table: add one, and make its string toolProfile pass stringGoverned", rt)
			}
			d := &api.AgentDefinition{}
			d.Spec.ToolProfile = "lookup"
			d.Spec.Runtime = api.Runtime{Type: rt}
			if got := e.c.stringGoverned(d); got != stringViaRegistry {
				t.Fatalf("a string profile of a seeded profile is the registry's for the %s runtime, got %v", rt, got)
			}
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(registry.CodeToolRetired) }
			e.pass(t)
			wantCond(t, e.status(name), "ToolsAvailable", "False", "ToolRetired")
			var p plan.Plan
			if rt == api.RuntimeBuiltin {
				p = e.lastPlan()
			} else {
				p = e.c.cfg.Runtimes[rt].(*fakeContainerRuntime).lastPlan()
			}
			if p.RuntimeType != rt || p.GrantsProfileAccess() {
				t.Fatalf("a stopped string profile still gives tool access: %+v", p)
			}
		})
	}
}
