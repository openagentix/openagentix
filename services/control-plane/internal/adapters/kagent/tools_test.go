package kagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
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

// L1: nothing the upstream wrote (reason or message) is copied into the state.
func TestToolsAvailabilityCopiesNoUpstreamText(t *testing.T) {
	c := loadCat(t)
	p := must(build(profileDemo(), c))
	o := remote("False", "UpstreamReasonWord", p.Tools...)
	o["status"].(kube.Object)["conditions"].([]any)[0].(kube.Object)["message"] = "UPSTREAM-MESSAGE-TEXT"
	s, _ := New(c, getter{"remotemcpservers/toolhive-vmcp-lookup": o}).ToolsAvailability(context.Background(), p)
	if s.Reason != "ToolServerNotReady" || strings.Contains(s.Message, "UPSTREAM") || strings.Contains(s.Message, "UpstreamReasonWord") || s.Message == "" {
		t.Fatalf("%+v", s)
	}
}

// Missing tool names come from our catalog; they are capped in count and in length.
func TestMissingToolNamesAreCapped(t *testing.T) {
	c := loadCat(t)
	p := must(build(profileDemo(), c))
	p.Tools = nil
	for i := 0; i < 30; i++ {
		p.Tools = append(p.Tools, fmt.Sprintf("tool_%02d_%s", i, strings.Repeat("x", 100)))
	}
	o := remote("True", "DiscoverySucceeded", "other")
	s, _ := New(c, getter{"remotemcpservers/toolhive-vmcp-lookup": o}).ToolsAvailability(context.Background(), p)
	if s.Reason != "ToolsMissing" || len(s.Message) > 400 || !strings.Contains(s.Message, "and 25 more") {
		t.Fatalf("%d %q", len(s.Message), s.Message)
	}
}

type slowGetter struct {
	n       atomic.Int32
	release chan struct{}
	o       kube.Object
	err     error
}

func (g *slowGetter) Get(context.Context, kube.Resource, string, string) (kube.Object, error) {
	g.n.Add(1)
	<-g.release
	return g.o, g.err
}

// M2: N agents asking at the same moment cause one read (a cache miss is shared).
func TestConcurrentMissesShareOneRead(t *testing.T) {
	c := loadCat(t)
	p := must(build(profileDemo(), c))
	g := &slowGetter{release: make(chan struct{}), o: remote("True", "DiscoverySucceeded", p.Tools...)}
	a := New(c, g)
	var wg sync.WaitGroup
	for i := 0; i < 100; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := a.ToolsAvailability(context.Background(), p); err != nil {
				t.Error(err)
			}
		}()
	}
	for g.n.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // let the others queue behind the first read
	close(g.release)
	wg.Wait()
	if g.n.Load() != 1 {
		t.Fatalf("100 concurrent agents, %d reads", g.n.Load())
	}
}

// M2: a failed read (Forbidden, missing CRD, timeout) is remembered for the same short time, so a broken read is not repeated per agent.
func TestAFailedReadIsCachedToo(t *testing.T) {
	c := loadCat(t)
	p := must(build(profileDemo(), c))
	g := &slowGetter{release: make(chan struct{}), err: errors.New("forbidden")}
	close(g.release)
	a := New(c, g)
	for i := 0; i < 20; i++ {
		if _, err := a.ToolsAvailability(context.Background(), p); err == nil {
			t.Fatal("the error is returned every time")
		}
	}
	if g.n.Load() != 1 {
		t.Fatalf("%d reads", g.n.Load())
	}
}

func TestTheCacheIsBounded(t *testing.T) {
	c := loadCat(t)
	g := &slowGetter{release: make(chan struct{}), o: kube.Object{}}
	close(g.release)
	a := New(c, g)
	for i := 0; i < 5000; i++ {
		p := must(build(profileDemo(), c))
		p.ToolBackend = fmt.Sprintf("srv-%d", i)
		_, _ = a.ToolsAvailability(context.Background(), p)
	}
	a.mu.Lock()
	n := len(a.cache)
	a.mu.Unlock()
	if n > 256 {
		t.Fatalf("%d cached objects", n)
	}
}
