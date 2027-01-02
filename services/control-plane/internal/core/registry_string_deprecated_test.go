package core

import (
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// A deprecated seeded version keeps working for what runs with it and is refused for new use (ADR 0033 Amendment 12). What runs is read from the object that is stored
// for the agent, never from a status field and never guessed: an agent without the profile's tools in its stored object does not get them back.

func deprecatedStr() registrylink.Decision {
	return registrylink.Decision{Kind: registrylink.KindRefuse, Res: registry.Resolution{Outcome: registry.OutcomeRefused, Code: registry.CodeDeprecated,
		Message: "the version chart-0a1b2c3d of the tool profile lookup is deprecated: a new reference to it is refused, name a newer version"}}
}

func TestADeprecatedSeededVersionKeepsTheToolsOfARunningAgentAndIsRefusedForANewOne(t *testing.T) {
	t.Run("builtin keeps", func(t *testing.T) {
		e, fl := runningStr(t)
		fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return deprecatedStr() }
		e.pass(t)
		e.pass(t)
		st := e.status("a1")
		wantCond(t, st, "Ready", "True", "Ready")
		wantCond(t, st, "RegistryCurrent", "False", "Deprecated")
		if st.Condition("ToolsAvailable").Status == "False" || len(st.EffectiveTools) == 0 || st.Controller.ToolServer == "" || len(e.lastPlan().Tools) == 0 {
			t.Fatalf("a deprecated version keeps what runs: %+v", st)
		}
	})
	t.Run("container keeps", func(t *testing.T) {
		e, fl, fc := runningContainerStr(t)
		fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return deprecatedStr() }
		e.pass(t)
		e.pass(t)
		st := e.status("c1")
		wantCond(t, st, "RegistryCurrent", "False", "Deprecated")
		if fc.lastPlan().ToolAccess == nil || st.Condition("ToolsAvailable").Status == "False" {
			t.Fatalf("a deprecated version keeps what runs: %+v", st.Conditions)
		}
	})
	t.Run("new agent is refused", func(t *testing.T) {
		e, fl := strEnv(t)
		fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return deprecatedStr() }
		e.seed("a1", nil)
		e.pass(t)
		if e.exists("widgets", "a1-w") {
			t.Fatal("nothing is written for a new agent on a deprecated version")
		}
		wantCond(t, e.status("a1"), "Accepted", "False", "PolicyViolation")
	})
}

// Must never: a stopped agent gets its tools back through the keep of a deprecated version.
func TestAStoppedStringAgentStaysStoppedWhenTheVersionIsDeprecated(t *testing.T) {
	t.Run("builtin", func(t *testing.T) {
		e, fl := runningStr(t)
		fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(registry.CodeToolRetired) }
		e.pass(t)
		wantCond(t, e.status("a1"), "ToolsAvailable", "False", "ToolRetired")
		fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return deprecatedStr() }
		e.pass(t)
		e.pass(t)
		st := e.status("a1")
		if st.Controller.ToolServer != "" || len(st.EffectiveTools) != 0 || len(e.lastPlan().Tools) != 0 {
			t.Fatalf("the stopped agent got its tools back: %+v", st)
		}
		wantCond(t, st, "ToolsAvailable", "False", "ToolStopped")
	})
	t.Run("container", func(t *testing.T) {
		e, fl, fc := runningContainerStr(t)
		fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return refuseStr(registry.CodeToolRetired) }
		e.pass(t)
		fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return deprecatedStr() }
		e.pass(t)
		e.pass(t)
		if fc.lastPlan().ToolAccess != nil {
			t.Fatal("the stopped agent got its access back")
		}
	})
}

// A refused edit keeps the previous generation running: on a deprecated version it keeps the tools that it runs with, and one that was stopped stays stopped.
func TestARefusedEditOnADeprecatedVersionKeepsTheToolsThatRun(t *testing.T) {
	e, fl := runningStr(t)
	fl.sdec = func(*api.AgentDefinition) registrylink.Decision { return deprecatedStr() }
	e.pass(t)
	o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
	o["spec"].(map[string]any)["model"] = "gpt-9" // the policy refuses this edit on its own
	o["metadata"].(map[string]any)["generation"] = float64(2)
	e.srv.Seed("agentdefinitions", o)
	e.pass(t)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Accepted", "False", "PolicyViolation")
	if len(e.lastPlan().Tools) == 0 || st.Condition("ToolsAvailable").Status == "False" {
		t.Fatalf("the previous generation keeps its tools: %+v", st.Conditions)
	}
}
