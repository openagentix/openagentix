package server_test

import (
	"context"
	"testing"

	"github.com/openagentix/openagentix/services/console/internal/server"
)

// ADR 0016: an agent that an AgentAccess resource gives the console's caller is offered in the Playground next to the chart's agents.

func grantRig(t *testing.T, agents []string, grants func(context.Context) []string) *rig {
	return playRig(t, &recSender{}, func(o *rigOpt) {
		prev := o.mod
		o.mod = func(so *server.Options) {
			prev(so)
			so.PlaygroundAgents = agents
			so.PlaygroundGrants = grants
		}
	})
}

func sessionAgents(t *testing.T, r *rig) ([]any, bool) {
	_, b := r.do(t, "GET", "/api/v1/session", nil)
	pg := decodeInto[map[string]any](t, b)["playground"].(map[string]any)
	got, has := pg["agents"]
	l, _ := got.([]any)
	return l, has
}

func TestSessionAddsTheAgentsAResourceGrantsTheConsole(t *testing.T) {
	r := grantRig(t, []string{"kagent/assistant"}, func(context.Context) []string { return []string{"kagent/mine", "kagent/assistant"} })
	got, _ := sessionAgents(t, r)
	if len(got) != 2 || got[0] != "kagent/assistant" || got[1] != "kagent/mine" {
		t.Fatalf("the chart's agents first, then the granted ones, no duplicate: %v", got)
	}
}

func TestSessionStaysUnknownWhenTheChartListIsUnknown(t *testing.T) {
	r := grantRig(t, nil, func(context.Context) []string { return []string{"kagent/mine"} })
	if got, has := sessionAgents(t, r); has {
		t.Fatalf("unknown stays unknown (the page offers every Ready agent and the gate decides): %v", got)
	}
}

func TestSessionWithoutGrantsIsTheChartList(t *testing.T) {
	r := grantRig(t, []string{"kagent/assistant"}, nil)
	if got, _ := sessionAgents(t, r); len(got) != 1 {
		t.Fatalf("%v", got)
	}
	r = grantRig(t, []string{"kagent/assistant"}, func(context.Context) []string { return nil })
	if got, _ := sessionAgents(t, r); len(got) != 1 {
		t.Fatalf("%v", got)
	}
}
