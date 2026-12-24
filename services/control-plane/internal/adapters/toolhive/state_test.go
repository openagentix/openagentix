package toolhive

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
)

// vmcp builds the status of a ToolHive VirtualMCPServer in the shape of the CRD of chart 0.67.1 (conditions[type=Ready],
// discoveredBackends[].name and .status). The shapes of a backend that is gone are from the CRD's own field description, not
// from a cluster (issue 389).
func vmcp(ready string, backends ...string) kube.Object {
	var db []any
	for i := 0; i+1 < len(backends); i += 2 {
		db = append(db, kube.Object{"name": backends[i], "status": backends[i+1]})
	}
	st := kube.Object{"phase": "Ready", "discoveredBackends": db}
	if ready != "" {
		st["conditions"] = []any{kube.Object{"type": "Ready", "status": ready, "reason": "x", "message": "upstream words"}}
	}
	return kube.Object{"status": st}
}

type getter struct {
	objs  map[string]kube.Object
	err   error
	calls *atomic.Int32
	gate  chan struct{}
	ns    *string
}

func (g getter) Get(_ context.Context, r kube.Resource, ns, name string) (kube.Object, error) {
	if g.calls != nil {
		g.calls.Add(1)
	}
	if g.ns != nil {
		*g.ns = r.Group + "/" + r.Plural + " " + ns + "/" + name
	}
	if g.gate != nil {
		<-g.gate
	}
	if g.err != nil {
		return nil, g.err
	}
	if o, ok := g.objs[name]; ok {
		return o, nil
	}
	return nil, &kube.Error{Op: "get", Code: 404, Reason: "NotFound"}
}

func settings() *catalog.Catalog {
	return &catalog.Catalog{
		Namespaces: catalog.Namespaces{Tools: "mcp-tools"},
		Tools: catalog.ToolSections{Toolhive: &catalog.ToolhiveSettings{Profiles: []catalog.ToolhiveProfile{
			{Name: "lookup", ToolServer: "toolhive-vmcp-lookup", VirtualServer: "tools-lookup", Backends: []string{"osv", "records"}, Tools: []string{"osv_x"}},
			{Name: "plain", ToolServer: "toolhive-vmcp-plain", Tools: []string{"fetch_x"}}, // an older catalog: no virtual server named
		}}},
	}
}

func TestToolServerState(t *testing.T) {
	for name, tc := range map[string]struct {
		o      kube.Object
		status string
		reason string
	}{
		"ready, every backend ready":             {vmcp("True", "osv", "ready", "records", "ready", "extra", "unavailable"), "True", "ToolsAvailable"},
		"ready, one backend of the profile down": {vmcp("True", "osv", "ready", "records", "unavailable"), "False", "ToolsMissing"},
		"ready, a backend is not listed":         {vmcp("True", "osv", "ready"), "False", "ToolsMissing"},
		"ready, the list is empty":               {vmcp("True"), "False", "ToolsMissing"},
		"the server is not ready":                {vmcp("False", "osv", "ready", "records", "ready"), "False", "ToolServerNotReady"},
		"no Ready condition":                     {vmcp("", "osv", "ready", "records", "ready"), "Unknown", "ToolsUnknown"},
		"a Ready status it cannot read":          {vmcp("Maybe", "osv", "ready", "records", "ready"), "Unknown", "ToolsUnknown"},
		"no list of backends at all":             {kube.Object{"status": kube.Object{"conditions": []any{kube.Object{"type": "Ready", "status": "True"}}}}, "Unknown", "ToolsUnknown"},
		"no status at all":                       {kube.Object{}, "Unknown", "ToolsUnknown"},
	} {
		t.Run(name, func(t *testing.T) {
			a := NewWithReader(settings(), getter{objs: map[string]kube.Object{"tools-lookup": tc.o}})
			s, ok, err := a.ToolServerState(context.Background(), "toolhive-vmcp-lookup")
			if err != nil || !ok {
				t.Fatalf("ok=%v err=%v", ok, err)
			}
			if s.Status != tc.status || s.Reason != tc.reason {
				t.Fatalf("want %s/%s, got %+v", tc.status, tc.reason, s)
			}
			if !api.ValidReason(api.CondToolsAvailable, s.Reason) {
				t.Fatalf("reason %q is not in the condition table", s.Reason)
			}
			if s.Message == "upstream words" {
				t.Fatal("the upstream's message must not be copied into the state")
			}
		})
	}
}

func TestToolServerStateNamesWhatIsMissing(t *testing.T) {
	a := NewWithReader(settings(), getter{objs: map[string]kube.Object{"tools-lookup": vmcp("True", "osv", "ready", "records", "degraded")}})
	s, _, _ := a.ToolServerState(context.Background(), "toolhive-vmcp-lookup")
	if s.Message != "backends not ready: records" {
		t.Fatalf("message %q", s.Message)
	}
}

func TestToolServerStateObjectNotThereIsUnknown(t *testing.T) {
	a := NewWithReader(settings(), getter{})
	s, ok, err := a.ToolServerState(context.Background(), "toolhive-vmcp-lookup")
	if err != nil || !ok || s.Status != "Unknown" || s.Reason != "ToolsUnknown" {
		t.Fatalf("%+v %v %v", s, ok, err)
	}
}

func TestToolServerStateHasNoSourceWithoutAVirtualServerOrAReader(t *testing.T) {
	a := NewWithReader(settings(), getter{})
	if _, ok, err := a.ToolServerState(context.Background(), "toolhive-vmcp-plain"); ok || err != nil {
		t.Fatalf("a profile of an older catalog has no source: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := a.ToolServerState(context.Background(), "nope"); ok {
		t.Fatal("an unknown server has no source")
	}
	if _, ok, err := New(settings()).ToolServerState(context.Background(), "toolhive-vmcp-lookup"); ok || err != nil {
		t.Fatalf("with no reader there is no source: ok=%v err=%v", ok, err)
	}
}

func TestToolServerStateReadsTheObjectInTheToolsNamespace(t *testing.T) {
	var got string
	a := NewWithReader(settings(), getter{objs: map[string]kube.Object{"tools-lookup": vmcp("True", "osv", "ready", "records", "ready")}, ns: &got})
	if _, _, err := a.ToolServerState(context.Background(), "toolhive-vmcp-lookup"); err != nil {
		t.Fatal(err)
	}
	if got != "toolhive.stacklok.dev/virtualmcpservers mcp-tools/tools-lookup" {
		t.Fatalf("read %q", got)
	}
}

func TestToolServerStateAFailedReadIsAnError(t *testing.T) {
	a := NewWithReader(settings(), getter{err: errors.New("boom")})
	if _, ok, err := a.ToolServerState(context.Background(), "toolhive-vmcp-lookup"); err == nil || !ok {
		t.Fatalf("ok=%v err=%v", ok, err)
	}
}

// Thousands of agents on one profile read the server object about once per window; a failed read is kept for the window too.
func TestToolServerStateReadsOnceForManyAgents(t *testing.T) {
	var calls atomic.Int32
	now := time.Unix(1000, 0)
	a := NewWithReader(settings(), getter{objs: map[string]kube.Object{"tools-lookup": vmcp("True", "osv", "ready", "records", "ready")}, calls: &calls})
	a.now = func() time.Time { return now }
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, _ = a.ToolServerState(context.Background(), "toolhive-vmcp-lookup") }()
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("50 agents, %d reads", n)
	}
	now = now.Add(11 * time.Second)
	_, _, _ = a.ToolServerState(context.Background(), "toolhive-vmcp-lookup")
	if n := calls.Load(); n != 2 {
		t.Fatalf("after the window: %d reads", n)
	}
}

func TestToolServerStateConcurrentMissesShareOneRead(t *testing.T) {
	var calls atomic.Int32
	gate := make(chan struct{})
	a := NewWithReader(settings(), getter{objs: map[string]kube.Object{"tools-lookup": vmcp("True", "osv", "ready", "records", "ready")}, calls: &calls, gate: gate})
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _, _ = a.ToolServerState(context.Background(), "toolhive-vmcp-lookup") }()
	}
	time.Sleep(50 * time.Millisecond)
	close(gate)
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d reads", n)
	}
}
