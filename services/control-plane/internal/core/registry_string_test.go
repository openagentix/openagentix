package core

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/plan"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// The string spec.toolProfile of a profile that the chart seeded goes through the registry (ADR 0033 Amendment 12). The fake linker answers as the test says; the
// decision logic and the linker have their own tests.

func useStr() registrylink.Decision {
	return registrylink.Decision{Kind: registrylink.KindUse, Res: registry.Resolution{Outcome: registry.OutcomeUse, Namespace: "platform", Profile: "lookup", Version: "chart-0a1b2c3d", Current: true,
		CurrentCode: registry.CodeAccepted, Code: registry.CodeAccepted, Message: "the version chart-0a1b2c3d is approved"}}
}

func refuseStr(code string) registrylink.Decision {
	return registrylink.Decision{Kind: registrylink.KindRefuse, Res: registry.Resolution{Outcome: registry.OutcomeRefused, Code: code, Message: "the version chart-0a1b2c3d is retired: its tools stop"}}
}

// strEnv is a registry environment where the chart seeded the profile "lookup", and a string agent a1 names it.
func strEnv(t *testing.T) (*env, *fakeLinker) {
	t.Helper()
	e, fl := regEnv(t)
	e.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{"lookup"}}
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return useStr() }
	fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
		t.Error("the reference path was asked about a string toolProfile")
		return kind(registrylink.KindUnknown, "x")
	}
	return e, fl
}

func runningStr(t *testing.T) (*env, *fakeLinker) {
	t.Helper()
	e, fl := strEnv(t)
	e.seed("a1", nil)
	e.pass(t)
	wantCond(t, e.status("a1"), "Ready", "True", "Ready")
	return e, fl
}

func (e *env) lastPlan() plan.Plan {
	e.rt.pmu.Lock()
	defer e.rt.pmu.Unlock()
	return e.rt.plans[len(e.rt.plans)-1]
}

// On a yes the plan is what it was before: the backend is the chart's and the tools are the agent's own. With the registry off, or for a profile that is not seeded,
// the plan is the same plan. Status adds the registry condition and nothing else.
func TestAStringYesBuildsTheSamePlanAsBeforeAndRegistryOffChangesNothing(t *testing.T) {
	off, _ := newEnv(t)
	off.c.cfg.Runtime = linkingRuntime{off.rt}
	off.c.cfg.Runtimes = map[string]Runtime{api.RuntimeBuiltin: linkingRuntime{off.rt}}
	off.seed("a1", nil)
	off.pass(t)

	on, fl := strEnv(t)
	on.seed("a1", nil)
	on.pass(t)

	if fl.sresolves["kagent/a1"] == 0 {
		t.Fatal("the registry was not asked")
	}
	pOff, pOn := off.lastPlan(), on.lastPlan()
	if !reflect.DeepEqual(pOff, pOn) {
		t.Fatalf("the plan must be byte for byte the same:\n off %+v\n on  %+v", pOff, pOn)
	}
	if pOn.ToolBackend == "" || len(pOn.Tools) == 0 || strings.HasPrefix(pOn.ToolBackend, "tp-") {
		t.Fatalf("the backend is the chart's, not a gateway of the controller: %+v", pOn)
	}
	for _, res := range []string{"widgets", "gadgets"} {
		a, _ := off.srv.Get(res, off.ns, "a1-"+res[:1])
		b, _ := on.srv.Get(res, on.ns, "a1-"+res[:1])
		if !reflect.DeepEqual(a["spec"], b["spec"]) {
			t.Fatalf("%s: the rendered spec differs:\n%v\n%v", res, a["spec"], b["spec"])
		}
	}
	sOff, sOn := off.status("a1"), on.status("a1")
	wantCond(t, sOn, "RegistryCurrent", "True", "Current")
	if sOff.Condition("RegistryCurrent").Type != "" {
		t.Fatal("registry off: no registry condition")
	}
	if sOff.Controller.ToolServer != sOn.Controller.ToolServer || !reflect.DeepEqual(sOff.EffectiveTools, sOn.EffectiveTools) || sOff.Revision != sOn.Revision {
		t.Fatalf("status facts differ: %+v / %+v", sOff, sOn)
	}
}

// Must never: registry off changes any behaviour. The catalog lists the profile as seeded, the core has no linker: the string is answered from the catalog.
func TestWithoutALinkerAStringIsAnsweredFromTheCatalogWhateverTheCatalogSays(t *testing.T) {
	e, _ := newEnv(t)
	e.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{"lookup"}}
	e.seed("a1", nil)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Ready", "True", "Ready")
	if st.Condition("RegistryCurrent").Type != "" || len(st.EffectiveTools) == 0 {
		t.Fatalf("%+v", st)
	}
}

// Must never: a non-seeded chart profile (knowledge, notify, diagnostics) stops working with the registry on. It is not in the list, so the registry is not asked,
// and it gets what it got.
func TestAProfileThatWasNotSeededStaysOnTheCatalogPath(t *testing.T) {
	e, fl := regEnv(t)
	e.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{"other"}} // "lookup" is not seeded
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision {
		t.Error("asked for a profile that was not seeded")
		return refuseStr(registry.CodeToolRetired)
	}
	e.seed("a1", nil)
	e.pass(t)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Ready", "True", "Ready")
	if st.Condition("RegistryCurrent").Type != "" || len(st.EffectiveTools) == 0 || st.Controller.ToolServer == "" {
		t.Fatalf("no registry condition, and the tools stay: %+v", st)
	}
	if len(fl.sresolves) != 0 || len(fl.speeks) != 0 {
		t.Fatalf("%v", fl.sresolves)
	}
}

// A container agent names a profile by the string too, and reaches it another way; the registry has its say over it as over a builtin agent (Amendment 12). Its
// tests are in registry_string_container_test.go. The reference stays refused for a container agent.
func TestAContainerAgentsStringIsTheRegistrysToo(t *testing.T) {
	e, fl := strEnv(t)
	if fl.sresolves != nil {
		t.Fatal("setup")
	}
	d := &api.AgentDefinition{}
	d.Spec.ToolProfile = "lookup"
	d.Spec.Runtime = api.Runtime{Type: api.RuntimeContainer}
	if e.c.stringGoverned(d) != stringViaRegistry {
		t.Fatal("a container agent's string of a seeded profile is the registry's")
	}
	d.Spec.Runtime = api.Runtime{}
	if e.c.stringGoverned(d) != stringViaRegistry {
		t.Fatal("a builtin agent's string is")
	}
}

// Must never: a retired or denied seed keeps serving tools to a string agent after the controller saw the change. A stop removes the tools and nothing else: the
// agent's objects and its key stay (ToolRetired, ToolBlocked, and the other reasons), and a new seed brings the tools back.
func TestAStopOfAStringRemovesOnlyTheProfileTools(t *testing.T) {
	for code, reasons := range map[string][2]string{
		registry.CodeToolRetired:       {"ToolRetired", "ToolRetired"},
		registry.CodeToolBlocked:       {"ToolBlocked", "ToolBlocked"},
		registry.CodeReferenceNotFound: {"ToolStopped", "ReferenceNotFound"},
	} {
		t.Run(code, func(t *testing.T) {
			e, fl := runningStr(t)
			keysBefore := e.keyCount()
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(code) }
			e.pass(t)
			st := e.status("a1")
			wantCond(t, st, "ToolsAvailable", "False", reasons[0])
			wantCond(t, st, "RegistryCurrent", "False", reasons[1])
			if len(st.EffectiveTools) != 0 || st.Controller.ToolServer != "" {
				t.Fatalf("the tools must be gone: %+v", st)
			}
			if p := e.lastPlan(); p.ToolBackend != "" || len(p.Tools) != 0 {
				t.Fatalf("the plan has no tools: %+v", p)
			}
			if !e.exists("widgets", "a1-w") || !e.exists("gadgets", "a1-g") || e.keyCount() != keysBefore {
				t.Fatal("a stop of the tools must not remove the agent or its key")
			}
			if st.Condition("Applied").Reason == "PolicyRemoved" {
				t.Fatal("a registry reason reached removeRunning")
			}
			if g, _ := e.srv.Get("gadgets", e.ns, "a1-g"); g["spec"].(map[string]any)["tools"] != nil {
				t.Fatalf("tools still in the link: %v", g["spec"])
			}
			e.pass(t) // and it stays stopped
			wantCond(t, e.status("a1"), "ToolsAvailable", "False", reasons[0])
			// a new seed is served: the tools come back, with the chart's backend
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return useStr() }
			e.pass(t)
			st = e.status("a1")
			wantCond(t, st, "RegistryCurrent", "True", "Current")
			if len(st.EffectiveTools) == 0 || st.Controller.ToolServer == "" || strings.HasPrefix(st.Controller.ToolServer, "tp-") {
				t.Fatalf("the tools are back: %+v", st)
			}
		})
	}
}

// A new string agent that is refused is a violation and writes nothing; one that waits writes nothing and mints no key.
func TestANewStringAgentThatIsRefusedOrWaitsWritesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		dec    registrylink.Decision
		reason string
	}{
		"awaiting approval": {kind(registrylink.KindAwait, "the version waits"), "AwaitingApproval"},
		"unknown":           {kind(registrylink.KindUnknown, "the registry is not ready yet"), "RegistryUnknown"},
		"refused":           {refuseStr(registry.CodeReferenceNotFound), ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, fl := strEnv(t)
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return tc.dec }
			e.seed("a1", nil)
			e.pass(t)
			st := e.status("a1")
			if tc.reason == "" {
				wantCond(t, st, "Accepted", "False", "PolicyViolation")
				if len(st.Violations) != 1 || !strings.Contains(st.Violations[0], "toolProfile") {
					t.Fatalf("%v", st.Violations)
				}
			} else {
				wantCond(t, st, "Ready", "False", tc.reason)
			}
			if e.objectWrites() != 0 || e.exists("widgets", "a1-w") || e.keyCount() != 0 || e.gw.regCalls != 0 {
				t.Fatal("something was written or minted for a string agent that does not get its profile")
			}
		})
	}
}

// Unknown, and a wait, are neither a yes nor a stop for an agent that runs: nothing is written.
func TestAnAnswerThatIsNotAnAnswerChangesNothingForARunningStringAgent(t *testing.T) {
	for name, d := range map[string]registrylink.Decision{
		"unknown": kind(registrylink.KindUnknown, "not ready"), "await": kind(registrylink.KindAwait, "waits"),
	} {
		t.Run(name, func(t *testing.T) {
			e, fl := runningStr(t)
			before := e.objectWrites()
			fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return d }
			e.pass(t)
			st := e.status("a1")
			if e.objectWrites() != before {
				t.Fatal("objects were written")
			}
			wantCond(t, st, "RegistryCurrent", "Unknown", "RegistryUnknown")
			wantCond(t, st, "Ready", "True", "Ready")
			if len(st.EffectiveTools) == 0 {
				t.Fatalf("tools changed: %+v", st)
			}
		})
	}
}

// The seed list is unknown (the catalog has no registry section, or no list of profiles): nothing is served from seeds and nothing that runs is stopped. A new
// string agent waits and a running one keeps what it runs. The registry is not asked.
func TestWhenTheListOfSeededProfilesIsUnknownAStringAgentWaitsAndARunningOneKeepsItsTools(t *testing.T) {
	for name, reg := range map[string]*catalog.CatalogRegistry{
		"no registry section": nil,
		"no list of profiles": {SeedHashes: []string{}},
	} {
		t.Run(name, func(t *testing.T) {
			e, fl := runningStr(t)
			before := e.objectWrites()
			e.cat.Registry = reg
			e.pass(t)
			st := e.status("a1")
			if e.objectWrites() != before || len(st.EffectiveTools) == 0 || st.Controller.ToolServer == "" {
				t.Fatalf("what runs stays, nothing is written: %+v", st)
			}
			wantCond(t, st, "Ready", "True", "Ready")
			wantCond(t, st, "RegistryCurrent", "Unknown", "RegistryUnknown")
			keys := e.keyCount()
			e.seed("a2", nil)
			e.pass(t)
			st2 := e.status("a2")
			wantCond(t, st2, "Ready", "False", "RegistryUnknown")
			if e.exists("widgets", "a2-w") || e.keyCount() != keys {
				t.Fatal("a new agent writes nothing and mints no key while the list is unknown")
			}
			if fl.sresolves["kagent/a2"] != 0 {
				t.Fatal("the registry is not asked when the list of seeded profiles is unknown")
			}
		})
	}
}

// A string agent never keeps the restart gate closed: its answer comes without a gateway, and its applied spec names no reference.
func TestAStringAgentNeverKeepsTheNeedsGateClosedAndRegistersNoNeed(t *testing.T) {
	e, fl := runningStr(t)
	if k, n := fl.lastKnown(); !k || n == 0 {
		t.Fatalf("the needs are known after a full pass over a string agent: %v %d", k, n)
	}
	// even when its answer is Unknown
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return kind(registrylink.KindUnknown, "x") }
	_, before := fl.lastKnown()
	e.pass(t)
	if k, n := fl.lastKnown(); !k || n <= before {
		t.Fatalf("a string agent without an answer does not close the gate: %v %d", k, n)
	}
	if len(fl.calls) != 0 {
		t.Fatalf("the reference path was not asked: %v", fl.calls)
	}
}

// A toolProfileRef agent gets the gateway of the controller whatever the catalog says about a profile of the same name, and a definition that switches from a
// reference to a string is answered by the string path from then on.
func TestAReferenceAgentNeverGetsTheChartsServerAndASwitchToAStringIsAnsweredByTheStringPath(t *testing.T) {
	e, fl := regEnv(t)
	e.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{"lookup"}}
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return useStr() }
	e.seed("a1", func(s map[string]any) {
		refSpec(s)
		s["toolProfileRef"] = map[string]any{"namespace": "team-a", "name": "lookup"} // the name of a seeded profile
	})
	e.pass(t)
	st := e.status("a1")
	if st.Controller.ToolServer != "tp-lookup-aaaaaaaaaaaaaaaa" || len(fl.sresolves) != 0 {
		t.Fatalf("a reference gets a gateway, never the chart's server: %+v %v", st, fl.sresolves)
	}
	o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
	spec := o["spec"].(map[string]any)
	delete(spec, "toolProfileRef")
	spec["toolProfile"], spec["tools"] = "lookup", []any{"osv_query_vulnerability"}
	o["metadata"].(map[string]any)["generation"] = float64(2)
	e.srv.Seed("agentdefinitions", o)
	callsBefore := fl.calls["kagent/a1"]
	e.pass(t)
	st = e.status("a1")
	if fl.calls["kagent/a1"] != callsBefore || fl.sresolves["kagent/a1"] == 0 {
		t.Fatalf("the string path answered: %v %v", fl.calls, fl.sresolves)
	}
	if st.Controller.ToolServer == "" || strings.HasPrefix(st.Controller.ToolServer, "tp-") {
		t.Fatalf("a string gets the chart's server: %+v", st)
	}
	wantCond(t, st, "RegistryCurrent", "True", "Current")
}

// The previous generation of a string agent that keeps running while an edit is refused is answered by the registry too: a stop is not undone by a refused edit.
func TestARefusedEditKeepsAStoppedStringAgentStopped(t *testing.T) {
	e, fl := runningStr(t)
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(registry.CodeToolRetired) }
	e.pass(t)
	wantCond(t, e.status("a1"), "ToolsAvailable", "False", "ToolRetired")
	o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
	o["spec"].(map[string]any)["model"] = "gpt-9" // the policy refuses this edit on its own
	o["metadata"].(map[string]any)["generation"] = float64(2)
	e.srv.Seed("agentdefinitions", o)
	e.pass(t)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Accepted", "False", "PolicyViolation")
	if st.Controller.ToolServer != "" || len(st.EffectiveTools) != 0 {
		t.Fatalf("the previous generation runs without the tools that the registry stopped: %+v", st)
	}
	if !e.exists("widgets", "a1-w") || st.Condition("Applied").Reason == "PolicyRemoved" {
		t.Fatalf("the agent stays: %+v", st.Conditions)
	}
	// and when the registry has no answer the previous generation is left as it is
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return kind(registrylink.KindUnknown, "x") }
	before := e.objectWrites()
	e.pass(t)
	if e.objectWrites() != before || !e.exists("widgets", "a1-w") {
		t.Fatal("nothing is written, nothing is removed")
	}
}

// A previous string generation that keeps running while a change to a reference waits is answered by the registry (a peek, so that what the linker keeps for the
// reference is not disturbed): the tools that the registry stopped do not come back.
func TestAWaitingReferenceKeepsAStoppedStringStopped(t *testing.T) {
	e, fl := runningStr(t)
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(registry.CodeToolRetired) }
	e.pass(t)
	wantCond(t, e.status("a1"), "ToolsAvailable", "False", "ToolRetired")
	fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
		return kind(registrylink.KindAwait, "the version waits")
	}
	o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
	spec := o["spec"].(map[string]any)
	refSpec(spec)
	o["metadata"].(map[string]any)["generation"] = float64(2)
	e.srv.Seed("agentdefinitions", o)
	e.pass(t)
	st := e.status("a1")
	if len(st.EffectiveTools) != 0 || st.Controller.ToolServer != "" {
		t.Fatalf("the stopped tools stay stopped: %+v", st)
	}
	if fl.speeks["kagent/a1"] == 0 {
		t.Fatal("the previous string generation was not asked (a peek)")
	}
	if !e.exists("widgets", "a1-w") {
		t.Fatal("the agent stays")
	}
}

// A string agent whose profile is no longer one that the chart seeded (the next install left it out) is answered by the catalog again, and the linker forgets it
// (what it keeps is bounded by the definitions that the registry answers for).
func TestAStringAgentWhoseProfileLeftTheSeededSetIsForgotten(t *testing.T) {
	e, fl := runningStr(t)
	e.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{"other"}}
	e.pass(t)
	if len(fl.forgotten) != 1 || fl.forgotten[0] != "kagent/a1" {
		t.Fatalf("forgotten %v", fl.forgotten)
	}
	st := e.status("a1")
	if st.Condition("RegistryCurrent").Type != "" || len(st.EffectiveTools) == 0 {
		t.Fatalf("answered by the catalog again: %+v", st)
	}
}

// Must never: a string agent gets tools from a gateway of the controller. Even an answer that names one (which the linker does not give) changes nothing: the core
// builds the plan from the catalog, with the chart's backend.
func TestAStringAgentNeverGetsAGatewayOfTheController(t *testing.T) {
	e, fl := strEnv(t)
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision {
		d := useStr()
		d.Gateway, d.Tools = "tp-lookup-aaaaaaaaaaaaaaaa", []string{"ts-osv-0_query"}
		return d
	}
	e.seed("a1", nil)
	e.pass(t)
	st := e.status("a1")
	if strings.HasPrefix(st.Controller.ToolServer, "tp-") || st.Controller.ToolServer == "" || len(st.EffectiveTools) == 0 || st.EffectiveTools[0] == "ts-osv-0_query" {
		t.Fatalf("%+v", st)
	}
}

var _ = context.Background
