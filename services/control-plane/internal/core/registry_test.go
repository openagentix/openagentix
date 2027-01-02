package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/plan"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// ---- fakes ----

// linkingRuntime is the fake runtime with a link of its own: the gadget holds the tool server the agent's tools point at, as the real AgentTemplate does.
type linkingRuntime struct{ *fakeRuntime }

func (l linkingRuntime) Desired(p plan.Plan) ([]kube.Manifest, error) {
	ms, err := l.fakeRuntime.Desired(p)
	for i := range ms {
		if ms[i].Resource == gadgets {
			spec := ms[i].Object["spec"].(kube.Object)
			if len(p.Tools) > 0 {
				spec["tools"] = []any{map[string]any{"server": map[string]any{"kind": "RemoteMCPServer", "name": p.ToolBackend}}}
			}
		}
	}
	return ms, err
}
func (l linkingRuntime) ToolLinkObject(def string) (kube.Resource, string) {
	return gadgets, def + "-g"
}
func (l linkingRuntime) ToolLinkOf(o kube.Object) (string, bool) {
	spec, _ := o["spec"].(map[string]any)
	tools, _ := spec["tools"].([]any)
	if len(tools) != 1 {
		return "", false
	}
	t, _ := tools[0].(map[string]any)
	srv, _ := t["server"].(map[string]any)
	n, _ := srv["name"].(string)
	return n, n != ""
}

// fakeLinker answers with the decision it is given, and records what it was asked.
type fakeLinker struct {
	mu        sync.Mutex
	dec       func(d *api.AgentDefinition, link registrylink.RunningLink) registrylink.Decision
	links     map[string]registrylink.RunningLink
	calls     map[string]int
	forgotten []string
	wake      func([]string)
	known     []bool
	// sdec answers ResolveString and PeekString (the string toolProfile); sresolves and speeks count the calls for each definition
	sdec      func(d *api.AgentDefinition) registrylink.Decision
	sresolves map[string]int
	speeks    map[string]int
}

func (f *fakeLinker) ResolveString(_ context.Context, d *api.AgentDefinition) registrylink.Decision {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.sresolves == nil {
		f.sresolves = map[string]int{}
	}
	f.sresolves[d.Metadata.Namespace+"/"+d.Metadata.Name]++
	if f.sdec == nil {
		return registrylink.Decision{}
	}
	return f.sdec(d)
}

func (f *fakeLinker) PeekString(_ context.Context, d *api.AgentDefinition) registrylink.Decision {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.speeks == nil {
		f.speeks = map[string]int{}
	}
	f.speeks[d.Metadata.Namespace+"/"+d.Metadata.Name]++
	if f.sdec == nil {
		return registrylink.Decision{}
	}
	return f.sdec(d)
}

func (f *fakeLinker) NeedsKnown(k bool) {
	f.mu.Lock()
	f.known = append(f.known, k)
	f.mu.Unlock()
}

func (f *fakeLinker) Resolve(_ context.Context, d *api.AgentDefinition, link registrylink.RunningLink) registrylink.Decision {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := d.Metadata.Namespace + "/" + d.Metadata.Name
	if f.links == nil {
		f.links, f.calls = map[string]registrylink.RunningLink{}, map[string]int{}
	}
	f.links[k] = link
	f.calls[k]++
	return f.dec(d, link)
}
func (f *fakeLinker) Forget(def string) {
	f.mu.Lock()
	f.forgotten = append(f.forgotten, def)
	f.mu.Unlock()
}
func (f *fakeLinker) SetWake(w func([]string)) {
	f.mu.Lock()
	f.wake = w
	f.mu.Unlock()
}

func use(gw string) registrylink.Decision {
	return registrylink.Decision{Kind: registrylink.KindUse, Gateway: gw, Tools: []string{"ts-osv-0_query"},
		Res: registry.Resolution{Outcome: registry.OutcomeUse, Namespace: "team-a", Profile: "lookup", Version: "1", Hash: "h", Current: true, CurrentCode: registry.CodeAccepted, Code: registry.CodeAccepted, Message: "the version 1 is approved"}}
}

func stop(code string) registrylink.Decision {
	return registrylink.Decision{Kind: registrylink.KindStop, Running: true, Res: registry.Resolution{Outcome: registry.OutcomeRefused, Code: code, Message: "the version 1 is retired: its tools stop"}}
}

func kind(k registrylink.Kind, msg string) registrylink.Decision {
	d := registrylink.Decision{Kind: k, Message: msg, Res: registry.Resolution{Message: msg}}
	switch k {
	case registrylink.KindAwait:
		d.Res.Outcome, d.Res.Code = registry.OutcomeAwaiting, registry.CodeAwaitingApproval
	case registrylink.KindUnknown:
		d.Res.Outcome, d.Res.Code = registry.OutcomeUnknown, registry.CodeUnknown
	case registrylink.KindRefuse:
		d.Res.Outcome, d.Res.Code = registry.OutcomeRefused, registry.CodeReferenceNotFound
	}
	return d
}

// regEnv is newEnv with the registry on: the runtime has a link, and the core has a linker that answers as the test says.
func regEnv(t *testing.T) (*env, *fakeLinker) {
	t.Helper()
	e, _ := newEnv(t)
	lr := linkingRuntime{e.rt}
	fl := &fakeLinker{dec: func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
		return use("tp-lookup-aaaaaaaaaaaaaaaa")
	}}
	e.c.cfg.Runtime = lr
	e.c.cfg.Runtimes = map[string]Runtime{api.RuntimeBuiltin: lr}
	e.c.cfg.Registry = fl
	// the chart always says which profiles it seeded when the registry is on: here none, so a string toolProfile stays on the catalog path (ADR 0033 Amendment 12)
	e.cat.Registry = &catalog.CatalogRegistry{SeedHashes: []string{}, SeedProfiles: []string{}}
	return e, fl
}

func refSpec(spec map[string]any) {
	delete(spec, "toolProfile")
	delete(spec, "tools")
	spec["toolProfileRef"] = map[string]any{"namespace": "team-a", "name": "lookup"}
}

func (e *env) exists(plural, name string) bool {
	_, ok := e.srv.Get(plural, e.ns, name)
	return ok
}

func (e *env) objectWrites() int {
	n := 0
	for _, r := range e.srv.Requests() {
		if r.Method == "PATCH" && (strings.Contains(r.Path, "/widgets/") || strings.Contains(r.Path, "/gadgets/")) {
			n++
		}
	}
	return n
}

func (e *env) keyCount() int {
	n := len(e.gw.entries)
	for _, s := range e.srv.List("secrets", e.ns) {
		if strings.Contains(fmt.Sprint(kube.Meta(s)["name"]), "virtual-key") {
			n++
		}
	}
	return n
}

// ---- registry off: the reference stays refused, and the container runtime never gets it ----

func TestToolProfileRefStaysRefusedWithTheRegistryOff(t *testing.T) {
	e, _ := newEnv(t) // no Registry in the config
	e.seed("a1", refSpec)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Accepted", "False", "PolicyViolation")
	if len(st.Violations) == 0 || !strings.Contains(st.Violations[0], "not available yet") {
		t.Fatalf("%v", st.Violations)
	}
	if e.exists("widgets", "a1-w") || e.keyCount() != 0 {
		t.Fatal("a refused definition writes nothing")
	}
}

func TestToolProfileRefIsRefusedOnTheContainerRuntimeEvenWithTheRegistryOn(t *testing.T) {
	e, _ := regEnv(t)
	e.seed("c1", func(s map[string]any) {
		refSpec(s)
		s["runtime"] = map[string]any{"type": "container", "container": map[string]any{"image": "reg.example/x@sha256:" + strings.Repeat("a", 64), "port": 8080}}
	})
	e.pass(t)
	st := e.status("c1")
	joined := strings.Join(st.Violations, "\n")
	if !strings.Contains(joined, "toolProfileRef") {
		t.Fatalf("container agents keep the refusal: %v (%+v)", st.Violations, st.Conditions)
	}
}

// ---- a new agent ----

func TestNewAgentWithAnApprovedVersionGetsItsTools(t *testing.T) {
	e, fl := regEnv(t)
	e.seed("a1", refSpec)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Ready", "True", "Ready")
	wantCond(t, st, "RegistryCurrent", "True", "Current")
	if st.Controller.ToolServer != "tp-lookup-aaaaaaaaaaaaaaaa" || len(st.EffectiveTools) != 1 || st.EffectiveTools[0] != "ts-osv-0_query" {
		t.Fatalf("%+v", st)
	}
	if fl.calls["kagent/a1"] != 1 {
		t.Fatalf("calls %v", fl.calls)
	}
	// the second pass finds the link in the rendered gadget, and gives it to the linker (what runs is read from the objects, never from a field of the definition)
	e.pass(t)
	if l := fl.links["kagent/a1"]; !l.Found || l.Gateway != "tp-lookup-aaaaaaaaaaaaaaaa" {
		t.Fatalf("link %+v", l)
	}
}

// A new agent that waits writes nothing and mints no key (must-never 5).
func TestWaitingNewAgentWritesNothingAndMintsNoKey(t *testing.T) {
	for name, tc := range map[string]struct {
		dec    registrylink.Decision
		reason string
	}{
		"awaiting approval":   {kind(registrylink.KindAwait, "the version 1 waits: AwaitingApproval"), "AwaitingApproval"},
		"gateway not ready":   {kind(registrylink.KindGatewayWait, "the tool gateway is not ready yet"), "ToolGatewayNotReady"},
		"registry not synced": {kind(registrylink.KindUnknown, "the registry is not ready yet"), "RegistryUnknown"},
	} {
		t.Run(name, func(t *testing.T) {
			e, fl := regEnv(t)
			fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision { return tc.dec }
			e.seed("a1", refSpec)
			e.pass(t)
			st := e.status("a1")
			wantCond(t, st, "Ready", "False", tc.reason)
			wantCond(t, st, "Accepted", "True", "Accepted")
			if e.objectWrites() != 0 || e.exists("widgets", "a1-w") || e.exists("gadgets", "a1-g") {
				t.Fatal("objects were written for an agent that waits")
			}
			if e.keyCount() != 0 || e.gw.regCalls != 0 {
				t.Fatalf("a key was minted or registered for an agent that waits: entries %v calls %d", e.gw.entries, e.gw.regCalls)
			}
			if st.AgentRef != nil || st.Endpoint != nil {
				t.Fatalf("%+v", st)
			}
		})
	}
}

func TestRefusedNewReferenceIsAViolationAndWritesNothing(t *testing.T) {
	e, fl := regEnv(t)
	fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
		return kind(registrylink.KindRefuse, "the tool profile team-a/lookup does not exist")
	}
	e.seed("a1", refSpec)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Accepted", "False", "PolicyViolation")
	if len(st.Violations) != 1 || !strings.Contains(st.Violations[0], "does not exist") || e.objectWrites() != 0 || e.keyCount() != 0 {
		t.Fatalf("%+v writes=%d", st.Violations, e.objectWrites())
	}
}

// ---- an agent that runs ----

func running(t *testing.T) (*env, *fakeLinker) {
	t.Helper()
	e, fl := regEnv(t)
	e.seed("a1", refSpec)
	e.pass(t)
	wantCond(t, e.status("a1"), "Ready", "True", "Ready")
	return e, fl
}

// A stop removes the profile tools and nothing else: the agent's objects and its key stay (must-never 4), and the condition names the reason.
func TestStopRemovesOnlyTheProfileTools(t *testing.T) {
	for code, reason := range map[string]string{registry.CodeToolRetired: "ToolRetired", registry.CodeToolBlocked: "ToolBlocked", registry.CodeReferenceNotFound: "ToolStopped"} {
		t.Run(code, func(t *testing.T) {
			e, fl := running(t)
			keysBefore := e.keyCount()
			fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision { return stop(code) }
			e.pass(t)
			st := e.status("a1")
			wantCond(t, st, "ToolsAvailable", "False", reason)
			wantCond(t, st, "RegistryCurrent", "False", map[string]string{registry.CodeToolRetired: "ToolRetired", registry.CodeToolBlocked: "ToolBlocked", registry.CodeReferenceNotFound: "ReferenceNotFound"}[code])
			if len(st.EffectiveTools) != 0 || st.Controller.ToolServer != "" {
				t.Fatalf("the tools must be gone: %+v", st)
			}
			if !e.exists("widgets", "a1-w") || !e.exists("gadgets", "a1-g") || e.keyCount() != keysBefore {
				t.Fatal("a stop of the tools must not remove the agent or its key")
			}
			if st.Condition("Applied").Reason == "PolicyRemoved" {
				t.Fatal("a registry reason reached removeRunning")
			}
			// the rendered link has no tools any more
			g, _ := e.srv.Get("gadgets", e.ns, "a1-g")
			if spec := g["spec"].(map[string]any); spec["tools"] != nil {
				t.Fatalf("tools still in the link: %v", spec)
			}
			// and it stays stopped on the next pass: the same answer (a new agent with this reference would get a refusal)
			fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
				return kind(registrylink.KindRefuse, "retired")
			}
			e.pass(t)
			wantCond(t, e.status("a1"), "ToolsAvailable", "False", "ToolStopped")
			if !e.exists("widgets", "a1-w") {
				t.Fatal("the agent is gone")
			}
		})
	}
}

// Unknown is neither a yes nor a stop for an agent that runs: nothing is written.
func TestUnknownChangesNothingForARunningAgent(t *testing.T) {
	e, fl := running(t)
	before := e.objectWrites()
	fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
		return kind(registrylink.KindUnknown, "a newer version cannot be judged yet")
	}
	e.pass(t)
	st := e.status("a1")
	if e.objectWrites() != before {
		t.Fatal("objects were written for an answer that is not an answer")
	}
	wantCond(t, st, "RegistryCurrent", "Unknown", "RegistryUnknown")
	wantCond(t, st, "Ready", "True", "Ready")
	if len(st.EffectiveTools) != 1 {
		t.Fatalf("tools changed: %+v", st)
	}
}

// Second line of defence: a decision that names a gateway and has no tools is refused by the core. Nothing is written, what runs stays, and the registry
// condition says Unknown. A new agent is never Ready from that pass.
func TestADecisionWithAGatewayAndNoToolsWritesNothing(t *testing.T) {
	for _, k := range []registrylink.Kind{registrylink.KindUse, registrylink.KindKeep, registrylink.KindKeepPrevious} {
		noTools := func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
			d := use("tp-lookup-bbbbbbbbbbbbbbbb")
			d.Kind, d.Tools = k, nil
			return d
		}
		t.Run("running "+fmt.Sprint(k), func(t *testing.T) {
			e, fl := running(t)
			before := e.objectWrites()
			fl.dec = noTools
			e.pass(t)
			st := e.status("a1")
			if e.objectWrites() != before {
				t.Fatal("objects were written for a gateway with no tools")
			}
			wantCond(t, st, "RegistryCurrent", "Unknown", "RegistryUnknown")
			if st.Controller.ToolServer != "tp-lookup-aaaaaaaaaaaaaaaa" || len(st.EffectiveTools) != 1 {
				t.Fatalf("what runs must stay: %+v", st)
			}
		})
		t.Run("new "+fmt.Sprint(k), func(t *testing.T) {
			e, fl := regEnv(t)
			fl.dec = noTools
			e.seed("a1", refSpec)
			e.pass(t)
			st := e.status("a1")
			if e.objectWrites() != 0 || e.exists("widgets", "a1-w") || e.exists("gadgets", "a1-g") || e.keyCount() != 0 {
				t.Fatal("objects were written for a gateway with no tools")
			}
			if c := st.Condition("Ready"); c.Status == "True" {
				t.Fatalf("Ready from a pass with no tools: %+v", c)
			}
			wantCond(t, st, "RegistryCurrent", "Unknown", "RegistryUnknown")
		})
	}
}

// A change of reference that is refused or waits keeps the previous generation (nothing that runs stops), and a gateway wait of a running agent writes nothing.
func TestChangedReferenceKeepsThePreviousGeneration(t *testing.T) {
	e, fl := running(t)
	keep := use("tp-lookup-aaaaaaaaaaaaaaaa")
	keep.Kind = registrylink.KindKeepPrevious
	keep.Running = true
	keep.Res.Outcome, keep.Res.Code, keep.Res.Message = registry.OutcomeKeep, registry.CodePreviousGenerationRunning, "AwaitingApproval: the version 2 waits"
	fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision { return keep }
	o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
	spec := o["spec"].(map[string]any)
	spec["toolProfileRef"] = map[string]any{"namespace": "team-a", "name": "lookup", "version": "2"}
	o["metadata"].(map[string]any)["generation"] = float64(2)
	e.srv.Seed("agentdefinitions", o)
	e.pass(t)
	st := e.status("a1")
	wantCond(t, st, "Accepted", "False", "PolicyViolation")
	wantCond(t, st, "Applied", "True", "PreviousGenerationRunning")
	if len(st.Violations) != 1 || !strings.Contains(st.Violations[0], "AwaitingApproval") {
		t.Fatalf("%v", st.Violations)
	}
	if !e.exists("widgets", "a1-w") || st.Controller.ToolServer != "tp-lookup-aaaaaaaaaaaaaaaa" {
		t.Fatalf("the previous generation stopped: %+v", st)
	}
}

// must-never 4: for every answer the linker can give, an agent that runs keeps its objects and its key, and no pass reaches removeRunning (PolicyRemoved).
func TestRegistryNeverPolicyRemoved(t *testing.T) {
	decs := map[string]registrylink.Decision{
		"use": use("tp-lookup-aaaaaaaaaaaaaaaa"), "stop": stop(registry.CodeToolRetired), "refuse": kind(registrylink.KindRefuse, "gone"),
		"await": kind(registrylink.KindAwait, "waits"), "gateway wait": kind(registrylink.KindGatewayWait, "not ready"), "unknown": kind(registrylink.KindUnknown, "unknown"),
		"keep previous": func() registrylink.Decision {
			d := use("tp-lookup-aaaaaaaaaaaaaaaa")
			d.Kind, d.Res.Outcome, d.Res.Code, d.Res.Message = registrylink.KindKeepPrevious, registry.OutcomeKeep, registry.CodePreviousGenerationRunning, "x: y"
			return d
		}(),
	}
	for name, dec := range decs {
		for _, edit := range []string{"none", "refused edit"} {
			t.Run(name+"/"+edit, func(t *testing.T) {
				e, fl := running(t)
				keys := e.keyCount()
				fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision { return dec }
				if edit == "refused edit" {
					// an edit that the policy refuses on its own: the previous generation (which names a reference) must be built again with an answer of the registry
					o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
					o["spec"].(map[string]any)["model"] = "gpt-9"
					o["metadata"].(map[string]any)["generation"] = float64(2)
					e.srv.Seed("agentdefinitions", o)
				}
				e.pass(t)
				e.pass(t)
				st := e.status("a1")
				if st.Condition("Applied").Reason == "PolicyRemoved" {
					t.Fatalf("a registry answer reached removeRunning: %+v", st.Conditions)
				}
				if !e.exists("widgets", "a1-w") || !e.exists("gadgets", "a1-g") || e.keyCount() != keys {
					t.Fatalf("the agent or its key was removed (answer %s, edit %s)", name, edit)
				}
			})
		}
	}
}

// A definition that no longer names toolProfileRef is forgotten by the linker (what it keeps is bounded by the definitions that exist), and one that goes is too.
func TestTheLinkerForgetsWhatIsGone(t *testing.T) {
	e, fl := running(t)
	o, _ := e.srv.Get("agentdefinitions", e.ns, "a1")
	spec := o["spec"].(map[string]any)
	delete(spec, "toolProfileRef")
	spec["toolProfile"], spec["tools"] = "lookup", []any{"osv_query_vulnerability"}
	o["metadata"].(map[string]any)["generation"] = float64(2)
	e.srv.Seed("agentdefinitions", o)
	e.pass(t)
	if len(fl.forgotten) != 1 || fl.forgotten[0] != "kagent/a1" {
		t.Fatalf("forgotten %v", fl.forgotten)
	}
	if e.status("a1").Condition("RegistryCurrent").Type != "" {
		t.Fatal("RegistryCurrent is only for a definition that names a reference")
	}
}

// ---- the cost of one registry event ----

func TestEventCostBounded(t *testing.T) {
	e, fl := regEnv(t)
	const n, profs = 1000, 10
	e.pol.MaxAgents = 5000
	profile := func(d *api.AgentDefinition) string { return d.Spec.ToolProfileRef.Name }
	fl.dec = func(d *api.AgentDefinition, _ registrylink.RunningLink) registrylink.Decision {
		return use("tp-" + profile(d) + "-aaaaaaaaaaaaaaaa")
	}
	for i := 0; i < n; i++ {
		i := i
		e.seed(fmt.Sprintf("a%04d", i), func(s map[string]any) {
			refSpec(s)
			s["toolProfileRef"] = map[string]any{"namespace": "team-a", "name": fmt.Sprintf("p%d", i%profs)}
		})
	}
	e.pass(t)
	for k := range fl.calls {
		fl.calls[k] = 0
	}
	// one event for the profile p3: the definitions that use it are woken, and one pass over them runs
	var woken []string
	for i := 3; i < n; i += profs {
		woken = append(woken, fmt.Sprintf("kagent/a%04d", i))
	}
	e.srv.ResetRequests()
	e.c.mark("kagent/ghost") // the linker knows a definition that no longer exists: a full pass forgets it, a targeted pass must not sweep
	e.c.Wake(woken)
	only := e.c.takeDirty()
	if len(only) != n/profs {
		t.Fatalf("%d woken", len(only))
	}
	if _, err := e.c.reconcileSet(context.Background(), true, only); err != nil {
		t.Fatal(err)
	}
	fl.mu.Lock()
	for _, f := range fl.forgotten {
		if f == "kagent/ghost" {
			t.Fatal("a pass over the woken definitions swept the linker: a sweep is the work of a full pass")
		}
	}
	fl.mu.Unlock()
	lists := 0
	for _, r := range e.srv.Requests() {
		if r.Method == "GET" && strings.HasSuffix(r.Path, "/agentdefinitions") && !strings.Contains(r.Query, "continue=") { // the first page of a list (a list is read in pages)
			lists++
		}
	}
	total := 0
	for _, c := range fl.calls {
		total += c
	}
	if total != n/profs {
		t.Fatalf("%d reconciles for %d definitions of the profile (of %d)", total, n/profs, n)
	}
	for i := 0; i < n; i++ {
		c := fl.calls[fmt.Sprintf("kagent/a%04d", i)]
		if (i%profs == 3) != (c == 1) || c > 1 {
			t.Fatalf("a%04d was reconciled %d times", i, c)
		}
	}
	if lists != 1 {
		t.Fatalf("%d lists of the definitions, want 1", lists)
	}
}

// The status patches of a pass that a registry event starts are spaced by StatusGap.
func TestStatusPatchesOfAnEventPassArePaced(t *testing.T) {
	e, fl := regEnv(t)
	e.c.cfg.StatusGap = 20 * time.Millisecond
	for i := 0; i < 6; i++ {
		e.seed(fmt.Sprintf("a%d", i), refSpec)
	}
	e.pass(t)
	fl.dec = func(*api.AgentDefinition, registrylink.RunningLink) registrylink.Decision {
		return stop(registry.CodeToolRetired)
	}
	var all []string
	for i := 0; i < 6; i++ {
		all = append(all, fmt.Sprintf("kagent/a%d", i))
	}
	start := time.Now()
	if _, err := e.c.reconcileSet(context.Background(), true, map[string]bool{all[0]: true, all[1]: true, all[2]: true, all[3]: true, all[4]: true, all[5]: true}); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took < 5*e.c.cfg.StatusGap {
		t.Fatalf("six patches took %v: they are not paced at %v", took, e.c.cfg.StatusGap)
	}
	// a full pass is not paced
	start = time.Now()
	e.c.cfg.StatusGap = 200 * time.Millisecond
	e.pass(t)
	if time.Since(start) > 500*time.Millisecond {
		t.Fatalf("a full pass was paced")
	}
}

// ---- the restart rule: the needs are known after one full pass (ADR 0033 Amendment 10, point 12) ----

func (fl *fakeLinker) lastKnown() (bool, int) {
	fl.mu.Lock()
	defer fl.mu.Unlock()
	if len(fl.known) == 0 {
		return false, 0
	}
	return fl.known[len(fl.known)-1], len(fl.known)
}

// A full pass that gave every running agent an answer says the needs are known; a targeted pass says nothing.
func TestTheNeedsAreKnownAfterAFullPassThatAnsweredEveryAgent(t *testing.T) {
	e, fl := running(t) // one full pass (ReconcileAll) over a running agent that names a profile
	if k, n := fl.lastKnown(); !k || n == 0 {
		t.Fatalf("known %v (%d calls)", k, n)
	}
	_, before := fl.lastKnown()
	if _, err := e.c.reconcileSet(context.Background(), false, map[string]bool{"kagent/a1": true}); err != nil {
		t.Fatal(err)
	}
	if _, after := fl.lastKnown(); after != before {
		t.Fatalf("a targeted pass must not say that the needs are known (%d -> %d)", before, after)
	}
}

// An agent that runs with a profile and was not handled (it waits for its retry) or got no answer keeps the needs unknown.
func TestTheNeedsStayUnknownWhileARunningAgentGotNoAnswer(t *testing.T) {
	e, fl := running(t)
	fl.mu.Lock()
	fl.known = nil
	fl.mu.Unlock()
	e.c.noteFailure("kagent/a1", 1, true) // it backs off: the next full pass (honouring the back-off) does not handle it
	if _, err := e.c.reconcileSet(context.Background(), true, nil); err != nil {
		t.Fatal(err)
	}
	if k, n := fl.lastKnown(); n != 0 {
		t.Fatalf("an unhandled agent that runs with a profile: the needs are not known, but NeedsKnown(%v) was called", k)
	}
}

// An agent that runs with a profile and whose running link cannot be read (so the linker is not asked) has no answer: the needs stay unknown.
func TestTheNeedsStayUnknownWhenTheRunningLinkCannotBeRead(t *testing.T) {
	e, fl := running(t)
	fl.mu.Lock()
	fl.known = nil
	fl.mu.Unlock()
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/gadgets/") {
			return 500, map[string]any{"kind": "Status", "code": 500, "reason": "InternalError"}, true
		}
		return 0, nil, false
	}
	_, _ = e.c.reconcileSet(context.Background(), false, nil)
	if k, n := fl.lastKnown(); n != 0 {
		t.Fatalf("the link of a running agent could not be read: the needs are not known, but NeedsKnown(%v) was called", k)
	}
}

// When the definitions cannot be listed the needs are not known.
func TestTheNeedsAreNotKnownWhenTheListFails(t *testing.T) {
	e, fl := running(t)
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/agentdefinitions") {
			return 500, map[string]any{"kind": "Status", "code": 500, "reason": "InternalError"}, true
		}
		return 0, nil, false
	}
	if _, err := e.c.reconcileSet(context.Background(), false, nil); err == nil {
		t.Fatal("the list must fail")
	}
	if k, _ := fl.lastKnown(); k {
		t.Fatal("NeedsKnown(false) must be the last word after a failed list")
	}
}
