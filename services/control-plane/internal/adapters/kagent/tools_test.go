package kagent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
)

// remote builds the status of a kagent RemoteMCPServer in the shape read from kagent 1.0.1 on a live cluster (healthy state only):
// status.conditions[type=Accepted] and status.discoveredTools[].name. The failure shapes below are NOT observed on a cluster.
func remote(accepted, reason string, tools ...string) kube.Object {
	var dt []any
	for _, t := range tools {
		dt = append(dt, kube.Object{"name": t, "description": "d"})
	}
	st := kube.Object{"discoveredTools": dt}
	if accepted != "" {
		st["conditions"] = []any{kube.Object{"type": "Accepted", "status": accepted, "reason": reason, "message": "m"}}
	}
	return kube.Object{"status": st}
}

func TestToolsAvailability(t *testing.T) {
	c := loadCat(t)
	p := must(build(profileDemo(), c))
	all := p.Tools
	const key = "remotemcpservers/toolhive-vmcp-lookup"
	for name, tc := range map[string]struct {
		g      getter
		status string
		reason string
	}{
		"every declared tool is offered":        {getter{key: remote("True", "DiscoverySucceeded", append([]string{"other"}, all...)...)}, "True", "ToolsAvailable"},
		"the server lists no tool":              {getter{key: remote("True", "DiscoverySucceeded")}, "False", "ToolsMissing"},
		"one declared tool is not offered":      {getter{key: remote("True", "DiscoverySucceeded", all[1:]...)}, "False", "ToolsMissing"},
		"the runtime did not accept the server": {getter{key: remote("False", "DiscoveryFailed", all...)}, "False", "ToolServerNotReady"},
		"no Accepted condition":                 {getter{key: remote("", "", all...)}, "Unknown", "ToolsUnknown"},
		"an Accepted status it cannot read":     {getter{key: remote("Maybe", "x", all...)}, "Unknown", "ToolsUnknown"},
		"no status at all":                      {getter{key: kube.Object{}}, "Unknown", "ToolsUnknown"},
		"the object is not there":               {getter{}, "Unknown", "ToolsUnknown"},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := New(c, tc.g).ToolsAvailability(context.Background(), p)
			if err != nil {
				t.Fatal(err)
			}
			if s.Status != tc.status || s.Reason != tc.reason {
				t.Fatalf("want %s/%s, got %+v", tc.status, tc.reason, s)
			}
			if !api.ValidReason(api.CondToolsAvailable, s.Reason) {
				t.Fatalf("reason %q is not in the condition table", s.Reason)
			}
		})
	}
}

func TestToolsAvailabilityReadErrorIsAnError(t *testing.T) {
	c := loadCat(t)
	p := must(build(profileDemo(), c))
	if _, err := New(c, errGetter{}).ToolsAvailability(context.Background(), p); err == nil {
		t.Fatal("a failed read is an error, the core turns it into Unknown")
	}
}

type errGetter struct{}

func (errGetter) Get(context.Context, kube.Resource, string, string) (kube.Object, error) {
	return nil, errors.New("boom")
}

type countGetter struct {
	n atomic.Int32
	o kube.Object
}

func (g *countGetter) Get(context.Context, kube.Resource, string, string) (kube.Object, error) {
	g.n.Add(1)
	return g.o, nil
}

// Many agents on one profile must not mean many reads of the one server object.
func TestToolsAvailabilityReadsOneServerOncePerShortWindow(t *testing.T) {
	c := loadCat(t)
	p := must(build(profileDemo(), c))
	g := &countGetter{o: remote("True", "DiscoverySucceeded", p.Tools...)}
	a := New(c, g)
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	a.now = func() time.Time { return now }
	for i := 0; i < 50; i++ {
		if _, err := a.ToolsAvailability(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}
	if g.n.Load() != 1 {
		t.Fatalf("50 agents, %d reads", g.n.Load())
	}
	now = now.Add(time.Minute)
	_, _ = a.ToolsAvailability(context.Background(), p)
	if g.n.Load() != 2 {
		t.Fatalf("the cache must expire: %d reads", g.n.Load())
	}
}
