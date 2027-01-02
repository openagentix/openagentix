package registrygw_test

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/agentgateway"
	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/kagent"
	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/toolhive"
	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/core"
	"github.com/openagentix/openagentix/services/control-plane/internal/keys"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// proc is the wiring of main.go for the registry: the status controller, the gateway controller, the linker and the core, on one cluster. Building a new one
// is a restart of the process (no memory of the old one).
type proc struct {
	t      *testing.T
	e      *env
	cat    *catalog.Catalog
	pol    *catalog.Policy
	ctl    *registryctl.Controller
	rec    *registrygw.Reconciler
	core   *core.Controller
	rt     *kagent.Adapter
	ad     *toolhive.Adapter
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// newProc builds the objects as run() in cmd/control-plane does.
func newProc(t *testing.T, e *env) *proc {
	t.Helper()
	cat, err := catalog.LoadCatalog("../../testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	cat.Namespaces.Agents = agents
	cat.Namespaces.Tools = tools
	cat.Tools.Toolhive.RegistryGateways = adapterCatalog().Tools.Toolhive.RegistryGateways
	cat.Tools.Toolhive.RegistryGateways.LinkTimeout, cat.Tools.Toolhive.RegistryGateways.LinkTokenSeconds = "60s", 3600
	pol, err := catalog.LoadPolicy("../../testdata/policy.json")
	if err != nil {
		t.Fatal(err)
	}
	pol.Registry = policy()
	pol.AllowedProfiles = []string{"lookup", team + "/*"}
	lg := slog.New(slog.NewJSONHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	p := &proc{t: t, e: e, cat: cat, pol: pol}
	p.rt = kagent.New(cat, e.cl)
	if p.ctl, err = registryctl.New(registryctl.Config{Kube: e.cl, Policy: pol.Registry, Log: lg, Backoff: 20 * time.Millisecond, GatewayGate: true}); err != nil {
		t.Fatal(err)
	}
	p.ad = toolhive.New(cat)
	k, err := registrygw.NewKube(e.cl, tools, p.ad.GatewayResources(), p.ad.GatewaySelector(), registrygw.NamespacedKind{Resource: p.rt.LinkResource(), Namespace: agents})
	if err != nil {
		t.Fatal(err)
	}
	p.rec = registrygw.New(registrygw.Config{Reg: p.ctl, Tools: p.ad, Kube: k, Caps: bigCaps, Log: lg, Backoff: 20 * time.Millisecond, MaxBackoff: testMaxBackoff,
		AllowedOrigins: pol.Registry.AllowedRemoteOrigins, Link: p.rt, AgentsNamespace: agents})
	l := registrylink.New(registrylink.Config{Reg: p.ctl, Gateways: p.rec, Platform: pol.Registry.PlatformNamespace, Served: pol.Registry.Namespaces, Allow: pol.AllowedProfiles})
	p.rec.OnGatewayChange(l.Touch)
	n := 0
	p.core = core.New(core.Config{
		Namespace: agents, Catalog: cat, Policy: pol, Kube: e.cl, Secrets: &keys.KubeSecrets{C: e.cl},
		Runtime: p.rt, Runtimes: map[string]core.Runtime{api.RuntimeBuiltin: p.rt}, Gateway: agentgateway.New(e.cl, cat.Namespaces.Gateway), Tools: toolhive.NewWithReader(cat, e.cl),
		Registry: l, StatusGap: time.Millisecond, Log: lg,
		Mint: func() (string, error) {
			n++
			return "vk-0123456789abcdef0123456789abcd" + string(rune('a'+n%20)) + "f", nil
		},
		Resync: 300 * time.Millisecond, Backoff: 20 * time.Millisecond, MinInterval: 10 * time.Millisecond,
	})
	t.Cleanup(p.stop)
	return p
}

// start runs the three controllers. The core (and the linker in it) starts coreAfter after the others, and the gateway controller gwAfter after the status
// controller: the two delays give every order in which the parts can come up.
func (p *proc) start(gwAfter, coreAfter time.Duration) {
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	run := func(after time.Duration, f func(context.Context)) {
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			select {
			case <-time.After(after):
				f(ctx)
			case <-ctx.Done():
			}
		}()
	}
	run(0, func(c context.Context) { _ = p.ctl.Run(c) })
	run(gwAfter, func(c context.Context) { _ = p.rec.Run(c) })
	run(coreAfter, func(c context.Context) { _ = p.core.Run(c) })
}

func (p *proc) stop() {
	if p.cancel != nil {
		p.cancel()
		p.wg.Wait()
		p.cancel = nil
	}
}

func (p *proc) gw(profile, version string) string { return p.ad.GatewayName(team, profile, version) }

func (p *proc) agent(name string, ref map[string]any) {
	p.e.srv.Seed("agentdefinitions", kubetest.Object{"apiVersion": api.APIVersion, "kind": "AgentDefinition",
		"metadata": kubetest.Object{"name": name, "namespace": agents, "creationTimestamp": "2026-11-25T10:00:00Z",
			"labels": kubetest.Object{"openagentix.io/team": "t", "openagentix.io/project": "p"}},
		"spec": kubetest.Object{"description": "d", "model": "claude-haiku", "instructions": "Be brief.\n", "toolProfileRef": ref}})
}

func (p *proc) setRef(name string, ref map[string]any) {
	o, _ := p.e.srv.Get("agentdefinitions", agents, name)
	o["spec"].(map[string]any)["toolProfileRef"] = ref
	o["metadata"].(map[string]any)["generation"] = float64(2)
	p.e.srv.Seed("agentdefinitions", o)
}

// link is the tool server that the AgentTemplate of an agent points at, and whether it has tools.
func (p *proc) link(name string) (string, bool) {
	res, tn := p.rt.ToolLinkObject(name)
	o, ok := p.e.srv.Get(res.Plural, agents, tn)
	if !ok {
		return "", false
	}
	return p.rt.ToolLinkOf(o)
}

func ref(name, version string) map[string]any {
	m := map[string]any{"namespace": team, "name": name}
	if version != "" {
		m["version"] = version
	}
	return m
}

// A version that only an agent's need keeps (an agent pinned to an older version, an agent that runs a deprecated version, an agent with a pending change of
// its reference) must keep its gateway, its link and its tools across a restart of the controller, in every order the parts can start in (ADR 0033 Amendment
// 10, point 12). After the first full pass a gateway that nobody needs any more is removed, so the gate opens.
func TestARestartKeepsEveryGatewayThatAnAgentStillNeeds(t *testing.T) {
	for _, order := range []struct {
		name            string
		gwAfter, coreAt time.Duration
	}{
		{"the gateway controller first", 0, 700 * time.Millisecond},
		{"the core first", 700 * time.Millisecond, 0},
	} {
		t.Run(order.name, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			e.srv.Seed("configmaps", kubetest.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": kubetest.Object{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}})
			server, h := e.scene("lookup")
			e.item("toolprofiles", team, "docs")
			e.item("toolprofiles", team, "other")
			for _, pr := range []string{"lookup", "docs", "other"} {
				nm, hh := e.profileVersion(team, pr, "1", server, h)
				e.approve(team, "ap-"+nm, api.ToolProfileVersionKind, nm, hh, api.StateApproved)
			}
			p := newProc(t, e)
			p.start(0, 0)
			ready := func(profile, version string) {
				g := p.gw(profile, version)
				until(t, "gateway "+g, func() bool { return e.has(g) })
				e.report(g, true)
			}
			for _, pr := range []string{"lookup", "docs", "other"} {
				ready(pr, "1")
			}
			// (a) pinned to lookup 1 while lookup 2 is served later; (b) on docs 1, which is deprecated later; (c) runs lookup 1 with a pending change to 3;
			// (d) "gone" is pinned to other 1 and is deleted while the process is down, so that its version loses its need
			p.agent("pinned", ref("lookup", "1"))
			p.agent("dep", ref("docs", "1"))
			p.agent("pending", ref("lookup", "1"))
			p.agent("gone", ref("other", "1"))
			for _, n := range []string{"pinned", "dep", "pending", "gone"} {
				n := n
				until(t, n+" has its tools", func() bool { g, ok := p.link(n); return ok && g != "" })
			}
			// newer versions are served now; the agents keep the versions they run, and their needs keep those gateways
			for _, pr := range []string{"lookup", "docs", "other"} {
				nm, hh := e.profileVersion(team, pr, "2", server, h)
				e.approve(team, "ap-"+nm, api.ToolProfileVersionKind, nm, hh, api.StateApproved)
				ready(pr, "2")
			}
			docs1 := "docs.1"
			dh := hashOf(map[string]any{"toolProfile": "docs", "version": "1", "publishedBy": "alice", "codeMode": false,
				"servers": []any{map[string]any{"toolServerVersion": map[string]any{"namespace": team, "name": server, "hash": h}, "tools": []any{"q"}}}})
			want := map[string]string{"pinned": p.gw("lookup", "1"), "dep": p.gw("docs", "1"), "pending": p.gw("lookup", "1")}
			// docs 1 is deprecated; lookup 3 is a draft (no approval)
			e.approve(team, "ap-"+docs1+"-dep", api.ToolProfileVersionKind, docs1, dh, api.StateDeprecated)
			e.profileVersion(team, "lookup", "3", server, h)
			p.setRef("pending", ref("lookup", "3"))
			until(t, "the pending agent says it waits", func() bool {
				o, _ := e.srv.Get("agentdefinitions", agents, "pending")
				st, _ := o["status"].(map[string]any)
				c := cond(st, "Accepted")
				return c != nil && c["status"] == "False" && c["observedGeneration"] == float64(2)
			})
			until(t, "docs 1 is deprecated", func() bool {
				for _, v := range []string{"dep"} {
					o, _ := e.srv.Get("agentdefinitions", agents, v)
					st, _ := o["status"].(map[string]any)
					c := cond(st, "RegistryCurrent")
					if c == nil || c["reason"] != "Deprecated" {
						return false
					}
				}
				return true
			})
			p.stop()
			e.srv.ResetRequests()
			// while the process is down the agent "gone" is deleted: its pinned version of "other" is kept by nothing, and must go once the needs are known
			if err := e.cl.Delete(context.Background(), kube.Resource{Group: api.Group, Version: api.Version, Plural: api.Plural, Kind: api.Kind, Namespaced: true}, agents, "gone"); err != nil {
				t.Fatal(err)
			}
			// watch every template for the moment it has no tools, and every delete request
			var lost atomic.Value
			stopWatch := make(chan struct{})
			var wwg sync.WaitGroup
			wwg.Add(1)
			go func() {
				defer wwg.Done()
				for {
					select {
					case <-stopWatch:
						return
					case <-time.After(2 * time.Millisecond):
					}
					for n := range want {
						if g, ok := p.link(n); !ok || g != want[n] {
							lost.Store(n + " link is " + g)
						}
					}
				}
			}()
			p2 := newProc(t, e)
			p2.start(order.gwAfter, order.coreAt)
			until(t, "the first full pass of the core", func() bool { return p2.core.Ready() })
			time.Sleep(1500 * time.Millisecond)
			close(stopWatch)
			wwg.Wait()
			if v := lost.Load(); v != nil {
				t.Fatalf("an agent lost its tools or its version: %v", v)
			}
			for _, r := range e.srv.Requests() {
				if r.Method == "DELETE" && (strings.Contains(r.Path, "/virtualmcpservers/"+want["pinned"]) || strings.Contains(r.Path, "/virtualmcpservers/"+want["dep"]) ||
					strings.Contains(r.Path, "/remoteservers/"+want["pinned"]) || strings.Contains(r.Path, "/remoteservers/"+want["dep"]) ||
					strings.Contains(r.Path, "/remotemcpservers/"+want["pinned"]) || strings.Contains(r.Path, "/remotemcpservers/"+want["dep"])) {
					t.Fatalf("a gateway or link that an agent needs was deleted: %s", r.Path)
				}
			}
			for n, g := range want {
				if !e.has(g) {
					t.Fatalf("the gateway %s of %s is gone", g, n)
				}
			}
			// the gate opens after the first full pass: the gateway that nothing needs any more is removed, the served one stays
			until(t, "the gateway that nothing needs is removed", func() bool { return !e.has(p.gw("other", "1")) })
			if !e.has(p.gw("other", "2")) {
				t.Fatal("the served version lost its gateway")
			}
		})
	}
}
