package registrygw_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/toolhive"
	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry/contenthash"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

// testMaxBackoff is the cap of the waits of a refused version in the tests: the first wait is 20 ms and it doubles to this.
const testMaxBackoff = 160 * time.Millisecond

const (
	plat  = "plat"
	team  = "team"
	team2 = "team2"
	tools = "mcp-tools"
)

type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *safeBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

type env struct {
	t      *testing.T
	srv    *kubetest.Server
	cl     *kube.Client
	ctl    *registryctl.Controller
	rec    *registrygw.Reconciler
	ad     *toolhive.Adapter
	caps   registrygw.Caps
	log    *safeBuf
	cancel context.CancelFunc
	wg     sync.WaitGroup
	tweak  func(*registrygw.Config) // a change to the reconciler's configuration, applied by restart
	link   registrygw.LinkAdapter   // the link of each gateway (ADR 0033 Amendment 10), nil for no link
	// gateClosed keeps the restart rule closed (the needs of the agents are not known): a gateway is not removed for "nobody needs it". The tests that are not about
	// that rule start as a process does after the core finished its first full pass.
	gateClosed bool
}

// agents is the namespace of the links.
const agents = "agents"

// linkKube is NewKube's extra kinds for a link adapter.
func linkKube(l registrygw.LinkAdapter) []registrygw.NamespacedKind {
	if l == nil {
		return nil
	}
	return []registrygw.NamespacedKind{{Resource: l.LinkResource(), Namespace: agents}}
}

// linkCfg sets the link in a reconciler's configuration.
func linkCfg(cfg *registrygw.Config, l registrygw.LinkAdapter) {
	if l != nil {
		cfg.Link, cfg.AgentsNamespace = l, agents
	}
}

func policy() *catalog.PolicyRegistry {
	return &catalog.PolicyRegistry{
		PlatformNamespace: plat, Namespaces: []string{plat, team, team2},
		Approval:             catalog.PolicyRegistryApproval{DefaultMode: "self", Namespaces: map[string]catalog.PolicyRegistryNamespace{}},
		AllowedRemoteOrigins: []string{"https://mcp.vuln.example", "https://mcp.docs.example", "http://records.team.svc.cluster.local:8080"},
	}
}

func adapterCatalog() *catalog.Catalog {
	return &catalog.Catalog{
		Namespaces: catalog.Namespaces{Tools: tools},
		Tools: catalog.ToolSections{Toolhive: &catalog.ToolhiveSettings{RegistryGateways: &catalog.RegistryGateways{
			Role: "openagentix-registry-gateway", IdentityConfig: "substrate-actor-jwt", Port: 4483, PrefixFormat: "{workload}_",
			Peers: []catalog.GatewayPeer{{Namespace: "ate-system", PodLabels: map[string]string{"app": "atenet-egress"}}},
		}}},
	}
}

var (
	schemaOnce sync.Once
	schemas    map[string]map[string]any
	schemaErr  error
)

func statusSchemas(t *testing.T) map[string]map[string]any {
	t.Helper()
	if _, err := exec.LookPath("yq"); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal("yq is not installed: the CRD status schemas cannot be read, and in CI that is a failure, not a skip")
		}
		t.Skip("SKIPPED, NOT PASSED: yq (pip install yq==3.4.3) is not installed, so the CRD status schemas cannot be read and this test did not run")
	}
	schemaOnce.Do(func() {
		schemas = map[string]map[string]any{}
		for plural, file := range map[string]string{"toolservers": "toolserver", "toolserverversions": "toolserverversion", "toolprofiles": "toolprofile",
			"toolprofileversions": "toolprofileversion", "registryapprovals": "registryapproval"} {
			out, err := exec.Command("yq", "-c", ".spec.versions[0].schema.openAPIV3Schema.properties.status", "../../crd/"+file+".yaml").Output()
			if err != nil {
				schemaErr = err
				return
			}
			var m map[string]any
			if schemaErr = json.Unmarshal(out, &m); schemaErr != nil {
				return
			}
			schemas[plural] = m
		}
	})
	if schemaErr != nil {
		t.Fatalf("the CRD status schemas: %v", schemaErr)
	}
	raw, _ := json.Marshal(schemas)
	cp := map[string]map[string]any{}
	_ = json.Unmarshal(raw, &cp)
	return cp
}

func newEnv(t *testing.T, caps registrygw.Caps) *env { return newEnvWith(t, caps, nil) }

// newEnvWith is newEnv with a change to the tools adapter before anything uses it.
func newEnvWith(t *testing.T, caps registrygw.Caps, tweak func(*toolhive.Adapter)) *env {
	return newEnvLinked(t, caps, tweak, nil)
}

// newEnvLinked is newEnvWith with a link adapter: the reconciler then writes one link object for each gateway, in the agents namespace.
func newEnvLinked(t *testing.T, caps registrygw.Caps, tweak func(*toolhive.Adapter), link registrygw.LinkAdapter) *env {
	t.Helper()
	srv := kubetest.New()
	t.Cleanup(srv.Close)
	for plural, sc := range statusSchemas(t) {
		srv.StatusSchema(plural, sc)
	}
	cl := kube.New(srv.URL, http.DefaultClient, func() (string, error) { return "", nil })
	e := &env{t: t, srv: srv, cl: cl, log: &safeBuf{}, link: link}
	for _, ns := range []string{plat, team, team2, agents} {
		srv.SeedNamespace(ns, "Active")
	}
	lg := slog.New(slog.NewJSONHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctl, err := registryctl.New(registryctl.Config{Kube: cl, Policy: policy(), Log: lg, Backoff: 20 * time.Millisecond, GatewayGate: true})
	if err != nil {
		t.Fatal(err)
	}
	ad := toolhive.New(adapterCatalog())
	if tweak != nil {
		tweak(ad)
	}
	k, err := registrygw.NewKube(cl, tools, ad.GatewayResources(), ad.GatewaySelector(), linkKube(link)...)
	if err != nil {
		t.Fatal(err)
	}
	e.ctl, e.ad, e.caps = ctl, ad, caps
	cfg := registrygw.Config{Reg: ctl, Tools: ad, Kube: k, Caps: caps, Log: lg, Backoff: 20 * time.Millisecond, MaxBackoff: testMaxBackoff, AllowedOrigins: policy().AllowedRemoteOrigins}
	linkCfg(&cfg, link)
	e.rec = registrygw.New(cfg)
	t.Cleanup(e.stop)
	return e
}

// restart builds a new status controller and a new reconciler, as a restart of the process does (no memory of the old ones), over the same cluster. c is the
// client the reconciler writes through (e.cl, or a wrapper that fails on purpose); ad is the tools adapter (e.ad when nil).
func (e *env) restart(c registrygw.KubeClient, ad *toolhive.Adapter) {
	e.t.Helper()
	e.stop()
	if ad == nil {
		ad = e.ad
	}
	lg := slog.New(slog.NewJSONHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctl, err := registryctl.New(registryctl.Config{Kube: e.cl, Policy: policy(), Log: lg, Backoff: 20 * time.Millisecond, GatewayGate: true})
	if err != nil {
		e.t.Fatal(err)
	}
	k, err := registrygw.NewKube(c, tools, ad.GatewayResources(), ad.GatewaySelector(), linkKube(e.link)...)
	if err != nil {
		e.t.Fatal(err)
	}
	e.ctl, e.ad = ctl, ad
	cfg := registrygw.Config{Reg: ctl, Tools: ad, Kube: k, Caps: e.caps, Log: lg, Backoff: 20 * time.Millisecond, MaxBackoff: testMaxBackoff, AllowedOrigins: policy().AllowedRemoteOrigins}
	linkCfg(&cfg, e.link)
	if e.tweak != nil {
		e.tweak(&cfg)
	}
	e.rec = registrygw.New(cfg)
}

func (e *env) start() {
	if !e.gateClosed {
		e.rec.NeedsKnown(true)
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel = cancel
	e.wg.Add(2)
	go func() { defer e.wg.Done(); _ = e.ctl.Run(ctx) }()
	go func() { defer e.wg.Done(); _ = e.rec.Run(ctx) }()
}

func (e *env) stop() {
	if e.cancel != nil {
		e.cancel()
		e.wg.Wait()
		e.cancel = nil
	}
}

func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// stays checks that f holds for the whole of d.
func stays(t *testing.T, what string, d time.Duration, f func() bool) {
	t.Helper()
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if !f() {
			t.Fatalf("did not stay: %s", what)
		}
	}
}

func meta(ns, name string) map[string]any { return map[string]any{"namespace": ns, "name": name} }

func (e *env) item(plural, ns, name string) {
	e.srv.Seed(plural, map[string]any{"apiVersion": api.APIVersion, "metadata": meta(ns, name), "spec": map[string]any{"description": "d", "owner": map[string]any{"team": "t"}}})
}

func hashOf(spec map[string]any) string {
	b, _ := json.Marshal(spec)
	h, err := contenthash.JSON(b)
	if err != nil {
		panic(err)
	}
	return h
}

// serverVersion publishes and approves a remote server version.
func (e *env) serverVersion(ns, item, ver, url string) (name, hash string) {
	spec := map[string]any{"toolServer": item, "version": ver, "publishedBy": "alice",
		"source": map[string]any{"remote": map[string]any{"url": url, "transport": "streamable-http"}},
		"tools":  []any{map[string]any{"name": "q", "effect": "read"}}}
	name = item + "." + ver
	e.srv.Seed("toolserverversions", map[string]any{"metadata": meta(ns, name), "spec": spec})
	hash = hashOf(spec)
	e.approve(ns, "ap-"+name, api.ToolServerVersionKind, name, hash, api.StateApproved)
	return name, hash
}

// profileVersion publishes (does not approve) a version of a profile that pins one server version.
func (e *env) profileVersion(ns, item, ver string, server, srvHash string) (name, hash string) {
	spec := map[string]any{"toolProfile": item, "version": ver, "publishedBy": "alice", "codeMode": false,
		"servers": []any{map[string]any{"toolServerVersion": map[string]any{"namespace": team, "name": server, "hash": srvHash}, "tools": []any{"q"}}}}
	name = item + "." + ver
	e.srv.Seed("toolprofileversions", map[string]any{"metadata": meta(ns, name), "spec": spec})
	return name, hashOf(spec)
}

func (e *env) approve(ns, name, kind, subject, hash, state string) {
	spec := map[string]any{"subject": map[string]any{"kind": kind, "name": subject}, "state": state, "approver": map[string]any{"user": "alice"}, "reason": "ok"}
	if state == api.StateApproved {
		spec["subject"].(map[string]any)["hash"] = hash
	}
	e.srv.Seed("registryapprovals", map[string]any{"metadata": meta(ns, name), "spec": spec})
}

func (e *env) status(plural, ns, name string) map[string]any {
	o, ok := e.srv.Get(plural, ns, name)
	if !ok {
		return nil
	}
	s, _ := o["status"].(map[string]any)
	return s
}

func cond(st map[string]any, typ string) map[string]any {
	l, _ := st["conditions"].([]any)
	for _, c := range l {
		m, _ := c.(map[string]any)
		if m["type"] == typ {
			return m
		}
	}
	return nil
}

func (e *env) ready(profile string) (status, reason, msg string) {
	c := cond(e.status("toolprofiles", team, profile), "Ready")
	if c == nil {
		return "", "", ""
	}
	s, _ := c["status"].(string)
	r, _ := c["reason"].(string)
	m, _ := c["message"].(string)
	return s, r, m
}

func (e *env) served(profile string) string {
	s, _ := e.status("toolprofiles", team, profile)["servedVersion"].(string)
	return s
}

// gateways lists the names of the gateways in the tools namespace, sorted.
func (e *env) gateways() []string {
	var out []string
	for _, o := range e.srv.List("virtualmcpservers", tools) {
		out = append(out, o["metadata"].(map[string]any)["name"].(string))
	}
	sort.Strings(out)
	return out
}

func (e *env) gateway(profile, version string) string {
	return e.ad.GatewayName(team, profile, version)
}

func (e *env) has(name string) bool { _, ok := e.srv.Get("virtualmcpservers", tools, name); return ok }

// report makes the gateway report itself ready (or not), the way the upstream controller does.
func (e *env) report(name string, ready bool) {
	// The gateway object is written first and its children after it (they need its uid), so under a slow run (-race) the entries may not be there yet:
	// wait for the first one, or the report would list no backend and the gateway could never be ready.
	var entries []string
	for i := 0; i < 200; i++ {
		entries = entries[:0]
		for _, c := range e.srv.List("mcpserverentries", tools) {
			if c["metadata"].(map[string]any)["labels"].(map[string]any)["openagentix.io/registry-gateway"] == name {
				entries = append(entries, c["metadata"].(map[string]any)["name"].(string))
			}
		}
		if len(entries) > 0 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	st, status := "True", "ready"
	if !ready {
		st, status = "False", "unavailable"
	}
	var backends []any
	for _, n := range entries {
		backends = append(backends, map[string]any{"name": n, "status": status})
	}
	e.srv.Modify("virtualmcpservers", tools, name, func(o kubetest.Object) {
		m := o["metadata"].(map[string]any)
		gen, _ := m["generation"].(float64)
		if gen == 0 {
			gen = 1
			m["generation"] = gen
		}
		o["status"] = map[string]any{"observedGeneration": gen, "phase": "Ready", "discoveredBackends": backends,
			"conditions": []any{map[string]any{"type": "Ready", "status": st, "reason": "x", "message": "upstream words"}}}
	})
}

func (e *env) writes(plural string) int {
	n := 0
	for _, r := range e.srv.Matching("PATCH", plural) {
		if strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			n++
		}
	}
	return n
}

var registryApprovals = kube.Resource{Group: api.Group, Version: api.Version, Plural: api.RegistryApprovalPlural, Kind: api.RegistryApprovalKind, Namespaced: true}

// quiet waits until the controller has sent no write to the tools namespace for a window, so that a baseline taken after it does not count the end of the
// controller's own first render as somebody else's write. It fails when the writes do not stop.
func (e *env) quiet(window time.Duration) {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	last := len(e.srv.Requests())
	at := time.Now()
	for time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
		n := 0
		for _, r := range e.srv.Requests()[last:] {
			if r.Method != "GET" && !r.DryRun() {
				n++
			}
		}
		last = len(e.srv.Requests())
		if n > 0 {
			at = time.Now()
		}
		if time.Since(at) >= window {
			return
		}
	}
	e.t.Fatalf("the writes to the cluster did not go quiet")
}
