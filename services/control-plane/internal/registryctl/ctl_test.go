package registryctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry/contenthash"
)

const (
	plat  = "plat"
	team  = "team"
	team2 = "team2"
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
	ctl    *Controller
	log    *safeBuf
	cancel context.CancelFunc
	done   chan struct{}

	mu     sync.Mutex
	traced []Key
}

func policy() *catalog.PolicyRegistry {
	return &catalog.PolicyRegistry{
		PlatformNamespace: plat, Namespaces: []string{plat, team, team2},
		Approval: catalog.PolicyRegistryApproval{DefaultMode: "self", Namespaces: map[string]catalog.PolicyRegistryNamespace{}},
		// the origins of the servers the tests publish (ADR 0033 Amendment 6, point 3)
		AllowedRemoteOrigins: []string{"https://mcp.vuln.example", "https://mcp.shared.example", "https://mcp.s1.example", "https://mcp.s2.example", "https://mcp.s3.example"},
	}
}

var (
	schemaOnce sync.Once
	schemas    map[string]map[string]any // plural -> status schema, read from the CRD files
	schemaErr  error
)

// statusSchemas reads the status schema of the five kinds from the CRD files, so the fake API server refuses a status the real one would refuse.
// Like the other CRD tests it reads the YAML through yq and skips when yq is missing (CI installs it).
func statusSchemas(t *testing.T) map[string]map[string]any {
	t.Helper()
	if _, err := exec.LookPath("yq"); err != nil {
		// Every test of this package reads the CRD status schemas with yq (the Python jq wrapper), and there is no YAML reader in this module. In CI a missing
		// yq must not turn the whole suite into skips.
		if os.Getenv("CI") != "" {
			t.Fatal("yq is not installed: the CRD status schemas cannot be read, and in CI that is a failure, not a skip (hack/ci/install-tools.sh yq)")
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
	// a copy for each test: a test that edits a schema must not change it for the tests after it (also when it fails half way)
	raw, _ := json.Marshal(schemas)
	cp := map[string]map[string]any{}
	if err := json.Unmarshal(raw, &cp); err != nil {
		t.Fatal(err)
	}
	return cp
}

func newEnv(t *testing.T, pol *catalog.PolicyRegistry, mutate ...func(*Config)) *env {
	t.Helper()
	srv := kubetest.New()
	t.Cleanup(srv.Close)
	for plural, sc := range statusSchemas(t) {
		srv.StatusSchema(plural, sc)
	}
	cl := kube.New(srv.URL, http.DefaultClient, func() (string, error) { return "", nil })
	e := &env{t: t, srv: srv, cl: cl, log: &safeBuf{}}
	for _, ns := range []string{plat, team, team2} {
		srv.SeedNamespace(ns, "Active") // the controller reads a Namespace only when a decision needs its phase; a namespace that is not there is a 404, which means terminating
	}
	cfg := Config{Kube: cl, Policy: pol, Log: slog.New(slog.NewJSONHandler(e.log, &slog.HandlerOptions{Level: slog.LevelDebug})),
		Backoff: 20 * time.Millisecond, Trace: func(k Key) { e.mu.Lock(); e.traced = append(e.traced, k); e.mu.Unlock() }}
	for _, m := range mutate {
		m(&cfg)
	}
	ctl, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	e.ctl = ctl
	t.Cleanup(func() {
		e.stop()
		// every reason the controller wrote is a documented one
		if strings.Contains(e.log.String(), "bad_reason") {
			t.Errorf("an undocumented reason was written:\n%s", e.log.String())
		}
	})
	return e
}

func (e *env) start() {
	ctx, cancel := context.WithCancel(context.Background())
	e.cancel, e.done = cancel, make(chan struct{})
	go func() { _ = e.ctl.Run(ctx); close(e.done) }()
}

func (e *env) stop() {
	if e.cancel != nil {
		e.cancel()
		<-e.done
		e.cancel = nil
	}
}

func (e *env) trace() []Key {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.traced)
}

func (e *env) resetTrace() { e.mu.Lock(); e.traced = nil; e.mu.Unlock() }

func (e *env) waitReady() {
	e.t.Helper()
	until(e.t, "the controller is ready", func() bool { return e.ctl.Ready() })
}

func until(t *testing.T, what string, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

// quiet waits until no evaluation and no patch happened for a while.
func (e *env) quiet() {
	e.t.Helper()
	last, lastP, since := -1, -1, time.Now()
	for time.Since(since) < 300*time.Millisecond {
		n, p := len(e.trace()), len(e.srv.Matching("PATCH", ""))
		if n != last || p != lastP {
			last, lastP, since = n, p, time.Now()
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (e *env) status(plural, ns, name string) map[string]any {
	o, ok := e.srv.Get(plural, ns, name)
	if !ok {
		return nil
	}
	s, _ := o["status"].(map[string]any)
	return s
}

func (e *env) waitStatus(plural, ns, name string, f func(map[string]any) bool) map[string]any {
	e.t.Helper()
	var got map[string]any
	until(e.t, plural+"/"+ns+"/"+name+" status", func() bool {
		got = e.status(plural, ns, name)
		return got != nil && f(got)
	})
	return got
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

func has(typ, status, reason string) func(map[string]any) bool {
	return func(st map[string]any) bool {
		c := cond(st, typ)
		return c != nil && c["status"] == status && (reason == "" || c["reason"] == reason)
	}
}

func stateIs(state string) func(map[string]any) bool {
	return func(st map[string]any) bool { return st["state"] == state }
}

// ---- object builders ----

func meta(ns, name string) map[string]any { return map[string]any{"namespace": ns, "name": name} }

func (e *env) item(plural, ns, name string) {
	e.srv.Seed(plural, map[string]any{"apiVersion": api.APIVersion, "metadata": meta(ns, name), "spec": map[string]any{"description": "d", "owner": map[string]any{"team": "t"}}})
}

func serverSpec(item, ver, by, url string) map[string]any {
	return map[string]any{"toolServer": item, "version": ver, "publishedBy": by,
		"source": map[string]any{"remote": map[string]any{"url": url, "transport": "streamable-http"}},
		"tools":  []any{map[string]any{"name": "q", "effect": "read"}}}
}

func hashOfSpec(spec map[string]any) string {
	b, _ := json.Marshal(spec)
	h, err := contenthash.JSON(b)
	if err != nil {
		panic(err)
	}
	return h
}

func (e *env) serverVersion(ns, item, ver, by string) (name, hash string) {
	spec := serverSpec(item, ver, by, "https://mcp."+item+".example/mcp")
	name = item + "." + ver
	e.srv.Seed("toolserverversions", map[string]any{"metadata": meta(ns, name), "spec": spec})
	return name, hashOfSpec(spec)
}

func (e *env) profileVersion(ns, item, ver, by string, pins ...[3]string) string {
	var servers []any
	for _, p := range pins {
		servers = append(servers, map[string]any{"toolServerVersion": map[string]any{"namespace": p[0], "name": p[1], "hash": p[2]}, "tools": []any{"q"}})
	}
	name := item + "." + ver
	e.srv.Seed("toolprofileversions", map[string]any{"metadata": meta(ns, name), "spec": map[string]any{"toolProfile": item, "version": ver, "publishedBy": by, "codeMode": false, "servers": servers}})
	return name
}

func (e *env) approve(ns, name, kind, subject, hash, state, user string) {
	spec := map[string]any{"subject": map[string]any{"kind": kind, "name": subject}, "state": state, "approver": map[string]any{"user": user}, "reason": "ok"}
	if state == api.StateApproved {
		spec["subject"].(map[string]any)["hash"] = hash
	}
	e.srv.Seed("registryapprovals", map[string]any{"metadata": meta(ns, name), "spec": spec})
}

func (e *env) deleteObj(kind, ns, name string) {
	e.t.Helper()
	if err := e.cl.Delete(context.Background(), resourceFor(kind), ns, name); err != nil {
		e.t.Fatal(err)
	}
}

func keysOf(ks []Key) []string {
	var out []string
	for _, k := range ks {
		out = append(out, k.NS+"/"+k.Kind+"/"+k.Name)
	}
	sort.Strings(out)
	return out
}

// ---- tests ----

// The status of a version for each state, and of the approvals and the item that go with it (self mode).
func TestStatusForEachState(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	draft, _ := e.serverVersion(team, "vuln", "1", "alice")
	appr, h2 := e.serverVersion(team, "vuln", "2", "alice")
	dep, h3 := e.serverVersion(team, "vuln", "3", "alice")
	ret, h4 := e.serverVersion(team, "vuln", "4", "alice")
	e.approve(team, "a2", api.ToolServerVersionKind, appr, h2, api.StateApproved, "alice") // self mode: the author may approve
	e.approve(team, "a3", api.ToolServerVersionKind, dep, h3, api.StateApproved, "alice")
	e.approve(team, "d3", api.ToolServerVersionKind, dep, "", api.StateDeprecated, "alice")
	e.approve(team, "a4", api.ToolServerVersionKind, ret, h4, api.StateApproved, "alice")
	e.approve(team, "r4", api.ToolServerVersionKind, ret, "", api.StateRetired, "alice")
	e.start()

	for _, c := range []struct{ name, state string }{{draft, "Draft"}, {appr, "Approved"}, {dep, "Deprecated"}, {ret, "Retired"}} {
		st := e.waitStatus("toolserverversions", team, c.name, stateIs(c.state))
		if cond(st, "Accepted")["status"] != "True" || cond(st, "Accepted")["reason"] != "Accepted" {
			t.Errorf("%s: Accepted: %v", c.name, cond(st, "Accepted"))
		}
		if st["reachable"] != "unknown" {
			t.Errorf("%s: reachable must be unknown (nothing asks a gateway): %v", c.name, st["reachable"])
		}
		if !strings.HasPrefix(st["hash"].(string), "sha256:") {
			t.Errorf("%s: hash %v", c.name, st["hash"])
		}
	}
	if st := e.status("toolserverversions", team, draft); st["approvals"] == nil || len(st["approvals"].([]any)) != 0 {
		t.Errorf("a draft has no approval that counts: %v", st["approvals"])
	}
	if got := e.status("toolserverversions", team, dep)["approvals"]; len(got.([]any)) != 2 {
		t.Errorf("a deprecated version shows both approvals that apply: %v", got)
	}
	// the item: counts, Ready with the served version, usedBy
	item := e.waitStatus("toolservers", team, "vuln", has("Ready", "True", "Ready"))
	v := item["versions"].(map[string]any)
	if v["approved"] != float64(1) || v["draft"] != float64(1) || v["deprecated"] != float64(1) || v["retired"] != float64(1) || v["lapsed"] != float64(0) {
		t.Errorf("counts: %v", v)
	}
	if u := item["usedBy"].(map[string]any); u["profiles"] != float64(0) || u["agents"] != float64(0) {
		t.Errorf("usedBy: %v", u)
	}
	// the approvals
	for _, a := range []string{"a2", "a3", "d3", "a4", "r4"} {
		st := e.waitStatus("registryapprovals", team, a, has("Accepted", "True", "Accepted"))
		if st["evaluatedMode"] != "self" {
			t.Errorf("%s: evaluatedMode %v", a, st["evaluatedMode"])
		}
	}
	// the private part says why, and the log names no user
	if p := e.status("toolserverversions", team, draft)["controller"].(map[string]any); p["stateCode"] != "AwaitingApproval" || !strings.Contains(p["stateMessage"].(string), api.RoleApprover) {
		t.Errorf("a draft says what to do: %v", p)
	}
	if strings.Contains(e.log.String(), "alice") {
		t.Errorf("the log names a user:\n%s", e.log.String())
	}
	// every status key is one of the contract
	for _, c := range []struct{ plural, kind, name string }{{"toolserverversions", api.ToolServerVersionKind, appr}, {"toolservers", api.ToolServerKind, "vuln"}, {"registryapprovals", api.RegistryApprovalKind, "a2"}} {
		for k := range e.status(c.plural, team, c.name) {
			if k != "controller" && !slices.Contains(api.RegistryPublicStatusFields[c.kind], k) {
				t.Errorf("%s: status.%s is not a public field of the kind", c.kind, k)
			}
		}
	}
}

// The deny list: a blocked version has the state its approvals give and is not accepted for use; the item is not Ready.
func TestBlockedByTheDenyList(t *testing.T) {
	pol := policy()
	pol.Blocked.Origins = []string{"https://mcp.vuln.example"}
	e := newEnv(t, pol)
	e.item("toolservers", team, "vuln")
	name, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "a1", api.ToolServerVersionKind, name, h, api.StateApproved, "alice")
	e.start()
	st := e.waitStatus("toolserverversions", team, name, has("Accepted", "False", "Blocked"))
	if st["state"] != "Approved" {
		t.Errorf("a blocked version keeps the state its approvals give: %v", st["state"])
	}
	e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "Blocked"))
}

// An origin the allow-list does not name: the version has the state its approvals give, is not accepted, says which value to set, and the item is not Ready.
func TestAnOriginThatIsNotListedIsNotAccepted(t *testing.T) {
	pol := policy()
	pol.AllowedRemoteOrigins = nil
	e := newEnv(t, pol)
	e.item("toolservers", team, "vuln")
	name, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "a1", api.ToolServerVersionKind, name, h, api.StateApproved, "alice")
	e.start()
	st := e.waitStatus("toolserverversions", team, name, has("Accepted", "False", "OriginNotAllowed"))
	if st["state"] != "Approved" {
		t.Errorf("the state is the one the approvals give: %v", st["state"])
	}
	if m, _ := cond(st, "Accepted")["message"].(string); !strings.Contains(m, "https://mcp.vuln.example") || !strings.Contains(m, "allowedRemoteOrigins") {
		t.Errorf("the message names the origin and the value to set: %q", m)
	}
	e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "Blocked"))
}

// Both modes: in two-person the author's own approval is refused, another person's counts. The date of a mode entry grandfathers what was created before it.
func TestModesAndTheModeDate(t *testing.T) {
	pol := policy()
	pol.Approval.Namespaces[team] = catalog.PolicyRegistryNamespace{Mode: "two-person", ApproverContact: "payments platform team"}
	// team2 is two-person, but its date is in the future: what is created before it is judged under self
	pol.Approval.Namespaces[team2] = catalog.PolicyRegistryNamespace{Mode: "two-person", StrictFrom: time.Now().Add(24 * time.Hour).UTC().Format(time.RFC3339)}
	e := newEnv(t, pol)
	for _, ns := range []string{team, team2} {
		e.item("toolservers", ns, "vuln")
	}
	n1, h1 := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "self", api.ToolServerVersionKind, n1, h1, api.StateApproved, "alice")
	n2, h2 := e.serverVersion(team, "vuln", "2", "alice")
	e.approve(team, "other", api.ToolServerVersionKind, n2, h2, api.StateApproved, "bob")
	n3, h3 := e.serverVersion(team2, "vuln", "1", "alice")
	e.approve(team2, "grandfathered", api.ToolServerVersionKind, n3, h3, api.StateApproved, "alice")
	e.start()

	e.waitStatus("registryapprovals", team, "self", has("Accepted", "False", "SelfApproval"))
	if st := e.status("registryapprovals", team, "self"); st["evaluatedMode"] != nil {
		t.Errorf("a refused approval has no evaluated mode: %v", st["evaluatedMode"])
	}
	st := e.waitStatus("toolserverversions", team, n1, stateIs("Draft"))
	if !strings.Contains(st["controller"].(map[string]any)["stateMessage"].(string), "payments platform team") {
		t.Errorf("the draft names the approver contact: %v", st["controller"])
	}
	e.waitStatus("registryapprovals", team, "other", has("Accepted", "True", "Accepted"))
	e.waitStatus("toolserverversions", team, n2, stateIs("Approved"))
	if got := e.status("registryapprovals", team, "other")["evaluatedMode"]; got != "two-person" {
		t.Errorf("evaluatedMode %v", got)
	}
	// the date: created before it, so judged under self
	e.waitStatus("registryapprovals", team2, "grandfathered", has("Accepted", "True", "Accepted"))
	if got := e.status("registryapprovals", team2, "grandfathered")["evaluatedMode"]; got != "self" {
		t.Errorf("the date must give self to what was created before it, got %v", got)
	}
	e.waitStatus("toolserverversions", team2, n3, stateIs("Approved"))
}

// An approval that arrives after its version, and one that arrives before it.
func TestApprovalOrderDoesNotMatter(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	e.start()
	e.waitReady()
	// the version first, then the approval
	n1, h1 := e.serverVersion(team, "vuln", "1", "alice")
	e.waitStatus("toolserverversions", team, n1, stateIs("Draft"))
	e.approve(team, "late", api.ToolServerVersionKind, n1, h1, api.StateApproved, "alice")
	e.waitStatus("toolserverversions", team, n1, stateIs("Approved"))
	e.waitStatus("registryapprovals", team, "late", has("Accepted", "True", ""))
	// the approval first: it names a version that is not there
	spec := serverSpec("vuln", "2", "alice", "https://mcp.vuln.example/mcp")
	e.approve(team, "early", api.ToolServerVersionKind, "vuln.2", hashOfSpec(spec), api.StateApproved, "alice")
	e.waitStatus("registryapprovals", team, "early", has("Accepted", "False", "SubjectNotFound"))
	e.srv.Seed("toolserverversions", map[string]any{"metadata": meta(team, "vuln.2"), "spec": spec})
	e.waitStatus("toolserverversions", team, "vuln.2", stateIs("Approved"))
	e.waitStatus("registryapprovals", team, "early", has("Accepted", "True", ""))
	// an approval that names no version kind at all
	e.srv.Seed("registryapprovals", map[string]any{"metadata": meta(team, "stray"), "spec": map[string]any{"subject": map[string]any{"kind": "Pod", "name": "x"}, "state": "Retired", "approver": map[string]any{"user": "alice"}, "reason": "x"}})
	e.waitStatus("registryapprovals", team, "stray", has("Accepted", "False", "SubjectNotFound"))
}

// An approval that is deleted (a break-glass identity did it) makes the version Lapsed, not Draft.
func TestADeletedApprovalLapsesTheVersion(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.deleteObj(api.RegistryApprovalKind, team, "ok")
	st := e.waitStatus("toolserverversions", team, n, stateIs("Lapsed"))
	if st["controller"].(map[string]any)["stateCode"] != "Lapsed" {
		t.Errorf("%v", st["controller"])
	}
	e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "AwaitingApproval"))
}

// A retirement of a server version re-evaluates the profiles that pin it and no other item.
func TestAServerVersionChangeEvaluatesOnlyTheProfilesThatPinIt(t *testing.T) {
	e := newEnv(t, policy())
	for _, n := range []string{"s1", "s2", "s3"} {
		e.item("toolservers", team, n)
	}
	for _, n := range []string{"p1", "p2", "p3", "p4"} {
		e.item("toolprofiles", team, n)
	}
	s1, h1 := e.serverVersion(team, "s1", "1", "alice")
	s2, h2 := e.serverVersion(team, "s2", "1", "alice")
	s3, h3 := e.serverVersion(team, "s3", "1", "alice") // a server nobody pins
	for _, x := range [][3]string{{"a1", s1, h1}, {"a2", s2, h2}, {"a3", s3, h3}} {
		e.approve(team, x[0], api.ToolServerVersionKind, x[1], x[2], api.StateApproved, "alice")
	}
	// p1 and p2 pin s1.1 (p2 also s2.1), p3 pins s2.1 only, p4 pins the platform namespace's server
	ps, hs := e.serverVersion(plat, "shared", "1", "root")
	e.item("toolservers", plat, "shared")
	e.approve(plat, "ash", api.ToolServerVersionKind, ps, hs, api.StateApproved, "root")
	pv := map[string]string{
		"p1": e.profileVersion(team, "p1", "1", "alice", [3]string{team, s1, h1}),
		"p2": e.profileVersion(team, "p2", "1", "alice", [3]string{team, s1, h1}, [3]string{team, s2, h2}),
		"p3": e.profileVersion(team, "p3", "1", "alice", [3]string{team, s2, h2}),
		"p4": e.profileVersion(team, "p4", "1", "alice", [3]string{plat, ps, hs}),
	}
	for p, name := range pv {
		h := "sha256:" + strings.Repeat("0", 64)
		_ = h
		e.approve(team, "ap-"+p, api.ToolProfileVersionKind, name, profileHash(e, team, name), api.StateApproved, "alice")
	}
	e.start()
	e.waitStatus("toolprofiles", team, "p1", has("Ready", "Unknown", "GatewayUnknown"))
	for _, p := range []string{"p2", "p3", "p4"} {
		e.waitStatus("toolprofiles", team, p, has("Ready", "Unknown", "GatewayUnknown"))
	}
	if got := e.status("toolprofiles", team, "p1")["servedVersion"]; got != "1" {
		t.Errorf("servedVersion %v", got)
	}
	e.quiet()
	if u := e.status("toolservers", team, "s1")["usedBy"].(map[string]any); u["profiles"] != float64(2) {
		t.Errorf("s1 is pinned by two profiles: %v", u)
	}
	if u := e.status("toolservers", team, "s3")["usedBy"].(map[string]any); u["profiles"] != float64(0) {
		t.Errorf("s3 is pinned by none: %v", u)
	}
	e.resetTrace()

	e.approve(team, "ret-s1", api.ToolServerVersionKind, s1, "", api.StateRetired, "alice")
	e.waitStatus("toolprofiles", team, "p1", has("Ready", "False", "ServerRetired"))
	e.waitStatus("toolprofiles", team, "p2", has("Ready", "False", "ServerRetired"))
	e.quiet()
	want := []string{team + "/ToolProfile/p1", team + "/ToolProfile/p2", team + "/ToolServer/s1"}
	if got := keysOf(e.trace()); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("evaluated %v, want exactly %v (each once)", got, want)
	}
	if st := e.status("toolprofiles", team, "p3"); !has("Ready", "Unknown", "GatewayUnknown")(st) {
		t.Errorf("p3 does not pin s1 and must not change: %v", st)
	}
	e.resetTrace()

	// a retirement in the platform namespace reaches the profile that pins it, in the team namespace
	e.approve(plat, "ret-shared", api.ToolServerVersionKind, ps, "", api.StateRetired, "root")
	e.waitStatus("toolprofiles", team, "p4", has("Ready", "False", "ServerRetired"))
	e.quiet()
	want = []string{team + "/ToolProfile/p4", plat + "/ToolServer/shared"}
	sort.Strings(want)
	if got := keysOf(e.trace()); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("evaluated %v, want exactly %v", got, want)
	}
}

func profileHash(e *env, ns, name string) string {
	o, _ := e.srv.Get("toolprofileversions", ns, name)
	return hashOfSpec(o["spec"].(map[string]any))
}

// No evaluation runs before the caches of the approvals and of the platform namespace are in sync.
func TestNothingIsEvaluatedBeforeTheCachesAreInSync(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	// hold back the list of the approvals of the platform namespace
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) }) // a failed test must not leave the held list request blocking the shutdown
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+plat+"/registryapprovals") && !strings.Contains(r.Query, "watch=true") {
			<-release
		}
		return 0, nil, false
	}
	e.start()
	time.Sleep(400 * time.Millisecond)
	if len(e.trace()) != 0 {
		t.Fatalf("an evaluation ran before the platform namespace was in sync: %v", e.trace())
	}
	if len(e.srv.Matching("PATCH", "")) != 0 {
		t.Fatal("a status was written before the platform namespace was in sync")
	}
	if got := e.ctl.Lookup(plat, api.ToolServerVersionKind, "shared.1"); got != NotLoaded {
		t.Errorf("a namespace whose caches are not in sync is NotLoaded, not Absent: %v", got)
	}
	once.Do(func() { close(release) })
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
}

// The watch can deliver the event of the controller's own status write before the patch call returns. That event must not be taken for somebody
// else's edit: the item is evaluated once, not twice. The fake answers the patch late, after the event has gone out.
func TestTheEventOfTheControllersOwnWriteStartsNoSecondPass(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	var unknown atomic.Int32
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method != "PATCH" || !strings.HasSuffix(r.Path, "/toolservers/vuln/status") {
			return 0, nil, false
		}
		// at the moment the patch reaches the API server, the controller must already know what it is writing
		e.ctl.mu.Lock()
		_, known := e.ctl.desired[okey{team, api.ToolServerKind, "vuln"}]
		e.ctl.mu.Unlock()
		if !known {
			unknown.Add(1)
		}
		var body struct{ Status map[string]any }
		if err := json.Unmarshal(r.Body, &body); err != nil {
			return 500, map[string]any{"message": err.Error()}, true
		}
		e.srv.Modify("toolservers", team, "vuln", func(o kubetest.Object) { mergeInto(o, "status", body.Status) })
		time.Sleep(250 * time.Millisecond) // the event is already on its way to the controller
		o, _ := e.srv.Get("toolservers", team, "vuln")
		return 200, o, true
	}
	e.start()
	e.waitReady()
	e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "AwaitingApproval"))
	e.quiet()
	// the second write of the same item: an approval changes its status while the hash of the first write is still on record
	e.resetTrace()
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.waitStatus("toolservers", team, "vuln", has("Ready", "True", "Ready"))
	e.quiet()
	count := 0
	for _, k := range e.trace() {
		if k == (Key{team, api.ToolServerKind, "vuln"}) {
			count++
		}
	}
	if unknown.Load() != 0 {
		t.Fatalf("%d status patches reached the API server before the controller had recorded the status it was writing", unknown.Load())
	}
	if count != 1 {
		t.Fatalf("the item was evaluated %d times: the event of the controller's own write was taken for a foreign edit", count)
	}
}

// "Gone" and "not loaded" are different answers.
func TestAbsentIsNotTheSameAsNotLoaded(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	e.start()
	e.waitReady()
	until(t, "team in sync", func() bool { return e.ctl.Lookup(team, api.ToolServerKind, "vuln") == Present })
	if got := e.ctl.Lookup(team, api.ToolServerVersionKind, "vuln.9"); got != Absent {
		t.Errorf("an object missing from a loaded namespace is Absent, got %v", got)
	}
	if got := e.ctl.Lookup("not-served", api.ToolServerVersionKind, "vuln.1"); got != NotLoaded {
		t.Errorf("a namespace that is not served is NotLoaded, got %v", got)
	}
	n, _ := e.serverVersion(team, "vuln", "1", "alice")
	until(t, "version present", func() bool { return e.ctl.Lookup(team, api.ToolServerVersionKind, n) == Present })
	e.deleteObj(api.ToolServerVersionKind, team, n)
	until(t, "version gone", func() bool { return e.ctl.Lookup(team, api.ToolServerVersionKind, n) == Absent })
}

// A status that is already right is not written again, and the controller's own write does not start another pass.
func TestStatusIsNotRewrittenWhenUnchanged(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	patches := len(e.srv.Matching("PATCH", ""))
	passes := len(e.trace())
	time.Sleep(300 * time.Millisecond)
	if got := len(e.srv.Matching("PATCH", "")); got != patches {
		t.Errorf("patches grew from %d to %d with nothing changed", patches, got)
	}
	if got := len(e.trace()); got != passes {
		t.Errorf("evaluations grew from %d to %d: the controller's own status write started a pass", passes, got)
	}
	// a second controller on the same cluster finds every status right and writes nothing
	e.stop()
	e2 := &env{t: t, srv: e.srv, cl: e.cl, log: e.log}
	ctl, err := New(Config{Kube: e.cl, Policy: policy(), Log: slog.New(slog.DiscardHandler), Backoff: 20 * time.Millisecond, Trace: func(k Key) { e2.mu.Lock(); e2.traced = append(e2.traced, k); e2.mu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	e2.ctl = ctl
	before := len(e.srv.Matching("PATCH", ""))
	e2.start()
	t.Cleanup(e2.stop)
	e2.waitReady()
	e2.quiet()
	if len(e2.trace()) == 0 {
		t.Fatal("the second controller evaluated nothing")
	}
	if got := len(e.srv.Matching("PATCH", "")); got != before {
		t.Errorf("a restart rewrote %d statuses that were already right", got-before)
	}
}

// A found status is never trusted: a wrong value is recomputed, a key that is not ours is removed, at start and while running.
func TestAFoundStatusThatIsWrongIsRecomputed(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	spec := serverSpec("vuln", "1", "alice", "https://mcp.vuln.example/mcp")
	// found at start: a version that claims to be Approved, with an approval that does not exist, and a key of the tools adapter that is not set in this release
	e.srv.Seed("toolserverversions", map[string]any{"metadata": meta(team, "vuln.1"), "spec": spec, "status": map[string]any{
		"state": "Approved", "approvals": []any{"ghost"}, "hash": "sha256:" + strings.Repeat("a", 64), "credentialSecret": "toolserver.x", "reachable": "true",
		"conditions": []any{map[string]any{"type": "Accepted", "status": "True", "reason": "Accepted", "lastTransitionTime": "2020-01-01T00:00:00Z"}}}})
	e.start()
	st := e.waitStatus("toolserverversions", team, "vuln.1", stateIs("Draft"))
	if st["credentialSecret"] != nil || st["reachable"] != "unknown" || len(st["approvals"].([]any)) != 0 || st["hash"] == "sha256:"+strings.Repeat("a", 64) {
		t.Errorf("the found status was trusted: %v", st)
	}
	if c := cond(st, "Accepted"); c["lastTransitionTime"] != "2020-01-01T00:00:00Z" {
		t.Errorf("the time of the last change is kept while the status value is the same: %v", c)
	}
	// while running: somebody writes a status (the guard forbids it, but the controller must not rely on that)
	e.quiet()
	e.srv.Modify("toolserverversions", team, "vuln.1", func(o kubetest.Object) { o["status"].(map[string]any)["state"] = "Retired" })
	e.waitStatus("toolserverversions", team, "vuln.1", stateIs("Draft"))
}

// If the logic reports a policy problem at run time the policy was refused at load, so it is a bug: log it and write no status.
func TestAPolicyProblemAtRunTimeWritesNoStatus(t *testing.T) {
	e := newEnv(t, policy())
	e.ctl.pol.DenyOrigins = []string{"https://*.evil.example"} // behind the loader's back
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.start()
	e.waitReady()
	until(t, "a bug is logged", func() bool { return strings.Contains(e.log.String(), "policy_problem") })
	e.quiet()
	if got := e.srv.Matching("PATCH", ""); len(got) != 0 {
		t.Errorf("a status was written although the policy has an invalid entry: %d patches", len(got))
	}
}

// An invalid deny list entry refuses the controller itself, naming the list and the entry.
func TestAnInvalidDenyEntryRefusesTheController(t *testing.T) {
	pol := policy()
	pol.Blocked.Origins = []string{"https://ok.example", "https://*.evil.example"}
	_, err := New(Config{Kube: nil, Policy: pol})
	if err == nil || !strings.Contains(err.Error(), `registry.blocked.origins entry "https://*.evil.example"`) {
		t.Fatalf("want a refusal that names the list and the entry, got %v", err)
	}
	pol = policy()
	pol.Blocked.Digests = []string{"nope"}
	if _, err := New(Config{Policy: pol}); err == nil || !strings.Contains(err.Error(), `registry.blocked.digests entry "nope"`) {
		t.Fatalf("got %v", err)
	}
	if _, err := New(Config{}); err == nil {
		t.Fatal("no policy must be refused")
	}
}

// A list that fails is tried again, and a watch that is gone is listed again.
func TestListsAgainWhenTheWatchIsGone(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	e.srv.GoneNextWatch("toolserverversions", team, "http")
	e.srv.GoneNextWatch("registryapprovals", team, "event")
	e.start()
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.waitStatus("toolserverversions", team, n, stateIs("Draft"))
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
}

func TestStatusWritesArePaced(t *testing.T) {
	c, err := New(Config{Policy: policy(), StatusRate: 50})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	for i := 0; i < 6; i++ {
		if err := c.pace(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if d := time.Since(start); d < 90*time.Millisecond { // 5 gaps of 20 ms
		t.Errorf("six writes took %v, want at least 100ms at 50 per second", d)
	}
	c2, _ := New(Config{Policy: policy()})
	start = time.Now()
	for i := 0; i < 100; i++ {
		_ = c2.pace(context.Background())
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Error("rate 0 must not wait")
	}
}

// The status of each kind as the controller writes it, kept as files. The admission guard test (hack/ci/guardtest) reads the same files, so the guard
// is tried with what the controller really sends and not with a copy that could drift. Run with UPDATE_GOLDEN=1 to write them again. The scene
// "approved" is in testdata/, the others in testdata/scenes/<name>/.
func TestStatusAsWrittenMatchesTheFilesTheGuardTestReads(t *testing.T) {
	scenes := []struct {
		name   string
		mutate func(*catalog.PolicyRegistry)
		// build seeds the objects of the scene and returns the names to keep: the server version, the profile version and one approval.
		build func(e *env, sv, sh string) (pv, approval string)
		want  func(e *env, sv, pv string)
	}{
		{"approved", nil, func(e *env, sv, sh string) (string, string) {
			pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{team, sv, sh})
			e.approve(team, "a1", api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice")
			e.approve(team, "a2", api.ToolProfileVersionKind, pv, profileHash(e, team, pv), api.StateApproved, "alice")
			return pv, "a1"
		}, func(e *env, sv, pv string) {
			e.waitStatus("toolprofileversions", team, pv, stateIs("Approved"))
			e.waitStatus("toolprofiles", team, "lookup", has("Ready", "Unknown", "GatewayUnknown"))
			e.waitStatus("toolservers", team, "vuln", has("Ready", "True", "Ready"))
		}},
		{"retired", nil, func(e *env, sv, sh string) (string, string) {
			pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{team, sv, sh})
			e.approve(team, "a1", api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice")
			e.approve(team, "a2", api.ToolProfileVersionKind, pv, profileHash(e, team, pv), api.StateApproved, "alice")
			e.approve(team, "stop", api.ToolServerVersionKind, sv, "", api.StateRetired, "alice")
			return pv, "stop"
		}, func(e *env, sv, pv string) {
			e.waitStatus("toolserverversions", team, sv, stateIs("Retired"))
			e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "AllRetired"))
			e.waitStatus("toolprofiles", team, "lookup", has("Ready", "False", ""))
		}},
		{"blocked", func(p *catalog.PolicyRegistry) { p.Blocked.Origins = []string{"https://mcp.vuln.example"} }, func(e *env, sv, sh string) (string, string) {
			pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{team, sv, sh})
			e.approve(team, "a1", api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice")
			e.approve(team, "a2", api.ToolProfileVersionKind, pv, profileHash(e, team, pv), api.StateApproved, "alice")
			return pv, "a1"
		}, func(e *env, sv, pv string) {
			e.waitStatus("toolserverversions", team, sv, has("Accepted", "False", "Blocked"))
			e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "Blocked"))
			e.waitStatus("toolprofiles", team, "lookup", has("Ready", "False", ""))
		}},
		{"capped", nil, func(e *env, sv, sh string) (string, string) {
			pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{team, sv, sh})
			for i := 0; i < 64; i++ {
				// one fixed creation time for all: the list that is cut must not depend on the second the test ran in
				e.approveAt(team, fmt.Sprintf("ok-%02d", i), api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice", time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
			}
			e.approveAt(team, "stop", api.ToolServerVersionKind, sv, "", api.StateRetired, "alice", time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC))
			return pv, "stop"
		}, func(e *env, sv, pv string) {
			e.waitStatus("toolserverversions", team, sv, func(m map[string]any) bool {
				c, _ := m["controller"].(map[string]any)
				return m["state"] == "Retired" && c["approvalsLeftOut"] == float64(1)
			})
		}},
	}
	fixed := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	for _, sc := range scenes {
		t.Run(sc.name, func(t *testing.T) {
			pol := policy()
			if sc.mutate != nil {
				sc.mutate(pol)
			}
			e := newEnv(t, pol, func(c *Config) { c.Now = func() time.Time { return fixed } })
			e.item("toolservers", team, "vuln")
			e.item("toolprofiles", team, "lookup")
			sv, sh := e.serverVersion(team, "vuln", "1", "alice")
			pv, approval := sc.build(e, sv, sh)
			e.start()
			sc.want(e, sv, pv)
			e.waitStatus("registryapprovals", team, approval, has("Accepted", "True", ""))
			e.quiet()
			dir := "testdata"
			if sc.name != "approved" {
				dir = "testdata/scenes/" + sc.name
			}
			for _, g := range []struct{ plural, name string }{{"toolservers", "vuln"}, {"toolserverversions", sv}, {"toolprofiles", "lookup"}, {"toolprofileversions", pv}, {"registryapprovals", approval}} {
				got, _ := json.MarshalIndent(e.status(g.plural, team, g.name), "", "  ")
				got = append(got, '\n')
				file := dir + "/status-" + g.plural + ".json"
				if os.Getenv("UPDATE_GOLDEN") != "" {
					_ = os.MkdirAll(dir, 0o755)
					if err := os.WriteFile(file, got, 0o644); err != nil {
						t.Fatal(err)
					}
					continue
				}
				want, err := os.ReadFile(file)
				if err != nil {
					t.Fatal(err)
				}
				if string(want) != string(got) {
					t.Errorf("%s differs from what the controller writes (UPDATE_GOLDEN=1 writes it again):\nwant %s\ngot  %s", file, want, got)
				}
			}
		})
	}
}

// mergeInto applies a JSON merge patch (null deletes a key, a map merges, anything else replaces) to o[key].
func mergeInto(o map[string]any, key string, patch map[string]any) {
	cur, _ := o[key].(map[string]any)
	if cur == nil {
		cur = map[string]any{}
		o[key] = cur
	}
	for k, v := range patch {
		switch x := v.(type) {
		case nil:
			delete(cur, k)
		case map[string]any:
			mergeInto(cur, k, x)
		default:
			cur[k] = v
		}
	}
}

// 64 Approved approvals and a Retired one are 65 counting approvals; the schema allows 64 in status.approvals. That must not stop the status from being written: the API server would refuse the
// whole patch, and a later retirement would never show. Stop decisions come first in the list, and the status says how many were left out.
func TestMoreCountingApprovalsThanTheSchemaAllowsStillShowARetirement(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	for i := 0; i < 70; i++ {
		e.approve(team, fmt.Sprintf("ok-%02d", i), api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	}
	e.start()
	st := e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	if l := st["approvals"].([]any); len(l) != 64 {
		t.Fatalf("the list holds %d names, want the 64 the schema allows", len(l))
	}
	if c := st["controller"].(map[string]any); c["approvalsLeftOut"] != nil {
		t.Fatalf("nothing is left out yet: %v", c)
	}
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	st = e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	l := st["approvals"].([]any)
	if len(l) != 64 || !slices.Contains(l, any("stop")) {
		t.Fatalf("the retirement must be in the list of 64: %v", l)
	}
	if c := st["controller"].(map[string]any); c["approvalsLeftOut"] != float64(1) {
		t.Fatalf("the status must say how many were left out: %v", c)
	}
	// a second Retired and a Deprecated decision: the list stays at 64, and no stop is dropped for an Approved one
	e.approve(team, "stop2", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.approve(team, "dep", api.ToolServerVersionKind, n, "", api.StateDeprecated, "alice")
	st = e.waitStatus("toolserverversions", team, n, func(m map[string]any) bool {
		c, _ := m["controller"].(map[string]any)
		return c["approvalsLeftOut"] == float64(3)
	})
	l = st["approvals"].([]any)
	for _, must := range []any{"stop", "stop2", "dep"} {
		if len(l) != 64 || !slices.Contains(l, must) {
			t.Fatalf("%v must stay in the list of 64, stop decisions first: %v", must, l)
		}
	}
	e.waitStatus("toolservers", team, "vuln", has("Ready", "False", "AllRetired"))
	if strings.Contains(e.log.String(), "status_failed") {
		t.Errorf("a write was refused:\n%s", e.log.String())
	}
}

// When the API server refuses a status as invalid anyway, the controller does not send the same body again and again. It writes the smallest valid
// status that says the state cannot be reported (no accepted, approved or served value), logs once with the object name, and tries the full status again
// when the object changes.
func TestAStatusTheAPIServerRefusesIsNotResentAndTheObjectSaysItCannotBeReported(t *testing.T) {
	e := newEnv(t, policy())
	// the fake refuses reachable: unknown, as if a schema did not allow it; the smallest status has no such field
	reachableEnum := func(v ...any) {
		e.srv.EditStatusSchema("toolserverversions", func(sc kubetest.Object) {
			sc["properties"].(map[string]any)["reachable"].(map[string]any)["enum"] = v
		})
	}
	reachableEnum("true", "false")
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.start()
	st := e.waitStatus("toolserverversions", team, n, has("Accepted", "Unknown", "Unknown"))
	for _, k := range []string{"state", "hash", "approvals", "reachable"} {
		if _, ok := st[k]; ok {
			t.Errorf("the smallest status must not carry %s: %v", k, st)
		}
	}
	e.quiet()
	sent := len(e.srv.Matching("PATCH", "/toolserverversions/"+n+"/status"))
	time.Sleep(300 * time.Millisecond)
	if after := len(e.srv.Matching("PATCH", "/toolserverversions/"+n+"/status")); after != sent {
		t.Fatalf("the refused status was sent %d times, then %d: it must not be resent", sent, after)
	}
	if n := strings.Count(e.log.String(), "status_refused"); n != 1 {
		t.Errorf("the refusal is logged once, got %d", n)
	}
	if strings.Contains(e.log.String(), "sha256:") {
		t.Errorf("the log must not carry the content of the status")
	}
	// the cause goes away and the object changes: the full status is written
	reachableEnum("true", "false", "unknown")
	e.approve(team, "ok2", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
}

// A failed write is tried again, once per object and with a backoff, not on every pass and not with a timer for every failure.
func TestAFailedStatusWriteIsRetriedWithOnePendingRetryPerObject(t *testing.T) {
	var mu sync.Mutex
	pending, peak := map[int]bool{}, 0
	next := 0
	e := newEnv(t, policy(), func(c *Config) {
		c.AfterFunc = func(d time.Duration, f func()) func() {
			mu.Lock()
			id := next
			next++
			pending[id] = true
			if len(pending) > peak {
				peak = len(pending)
			}
			mu.Unlock()
			tm := time.AfterFunc(d, func() { mu.Lock(); delete(pending, id); mu.Unlock(); f() })
			return func() { mu.Lock(); delete(pending, id); mu.Unlock(); tm.Stop() }
		}
	})
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var fails atomic.Int32
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && strings.HasSuffix(r.Path, "/status") && fails.Add(1) <= 40 {
			return 500, map[string]any{"kind": "Status", "code": 500, "reason": "InternalError"}, true
		}
		return 0, nil, false
	}
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.waitStatus("toolservers", team, "vuln", has("Ready", "True", "Ready"))
	e.quiet()
	mu.Lock()
	defer mu.Unlock()
	// four objects write (item, version, approval), so at most that many retries wait at the same time
	if peak > 3 {
		t.Errorf("%d retry timers were pending at once: it is one per object, and an object that is retried has one", peak)
	}
	if len(pending) != 0 {
		t.Errorf("%d timers are still pending after every write succeeded", len(pending))
	}
}

func TestAConditionMessageIsNeverLongerThanTheSchemaAllows(t *testing.T) {
	long := strings.Repeat("é", 2000)
	if got := limitText(long, 1024); len([]rune(got)) != 1024 || !strings.HasSuffix(got, "...") {
		t.Fatalf("%d characters: %q", len([]rune(got)), got[len(got)-5:])
	}
	if got := limitText("short", 1024); got != "short" {
		t.Fatal(got)
	}
}

// ---- a cache that cannot be refilled is not in sync ----

// failApprovalLists makes every list (not watch) of the approvals of ns answer 500 while on is true.
func failApprovalLists(e *env, ns string, on *atomic.Bool) {
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if on.Load() && r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+ns+"/registryapprovals") && !strings.Contains(r.Query, "watch=true") {
			return 500, map[string]any{"kind": "Status", "code": 500, "reason": "InternalError"}, true
		}
		return 0, nil, false
	}
}

func notInSync(e *env, ns string) (SyncState, bool) {
	for _, s := range e.ctl.NotInSync() {
		if s.Namespace == ns {
			return s, true
		}
	}
	return SyncState{}, false
}

func TestAFailedRelistMarksTheNamespaceNotInSyncAndASuccessfulOneResumes(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var fail atomic.Bool
	failApprovalLists(e, team, &fail)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	if len(e.ctl.NotInSync()) != 0 {
		t.Fatalf("everything is in sync: %v", e.ctl.NotInSync())
	}
	// the watch ends, the list that follows fails, and a retirement arrives meanwhile
	fail.Store(true)
	e.srv.DropWatches("registryapprovals", team, "http")
	until(t, "the namespace is reported not in sync", func() bool { s, ok := notInSync(e, team); return ok && s.Failing })
	e.resetTrace()
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.item("toolservers", team, "other") // an event of another kind of the same namespace must not start an evaluation either
	time.Sleep(300 * time.Millisecond)
	for _, k := range e.trace() {
		if k.NS == team {
			t.Fatalf("%v was evaluated while the namespace was not in sync", k)
		}
	}
	if got := e.ctl.Lookup(team, api.ToolServerVersionKind, n); got != NotLoaded {
		t.Errorf("a namespace not in sync is NotLoaded, got %v", got)
	}
	if n := strings.Count(e.log.String(), "registry cache not in sync"); n != 1 {
		t.Errorf("the change of state is logged once, not for every retry: %d lines", n)
	}
	fail.Store(false)
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	until(t, "the namespace is in sync again", func() bool { _, ok := notInSync(e, team); return !ok })
	if !strings.Contains(e.log.String(), "registry cache in sync again") {
		t.Errorf("the return to sync is logged")
	}
}

// A re-list drops the objects that were deleted while the watch was down: a deleted approval must not go on counting.
func TestAReListDropsObjectsDeletedWhileTheWatchWasDown(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var fail atomic.Bool
	failApprovalLists(e, team, &fail)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	fail.Store(true)
	e.srv.DropWatches("registryapprovals", team, "http")
	until(t, "not in sync", func() bool { s, ok := notInSync(e, team); return ok && s.Failing })
	e.deleteObj(api.RegistryApprovalKind, team, "ok")
	fail.Store(false)
	e.waitStatus("toolserverversions", team, n, stateIs("Lapsed"))
}

// With the platform namespace not in sync no namespace is evaluated: a retirement there could be missing. The platform gate of the first pass holds again.
func TestAPlatformNamespaceThatIsNotInSyncStopsEveryNamespace(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var fail atomic.Bool
	failApprovalLists(e, plat, &fail)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	fail.Store(true)
	e.srv.DropWatches("registryapprovals", plat, "http")
	until(t, "the platform namespace is reported", func() bool { s, ok := notInSync(e, plat); return ok && s.Failing })
	e.resetTrace()
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	time.Sleep(300 * time.Millisecond)
	if len(e.trace()) != 0 {
		t.Fatalf("evaluated with the platform namespace not in sync: %v", e.trace())
	}
	if !e.ctl.Ready() {
		t.Error("the controller stays Ready: one namespace that cannot be listed does not take the whole controller out")
	}
	fail.Store(false)
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
}

// A list is read in pages of 500 (ADR 0033 section 7) and bounded by the quota of the kind, not by the 10,000 of the shared helper. A namespace over the
// bound is not in sync, which is visible, and the cache never claims to be in sync with part of a list.
func TestListsUsePagesOf500AndTheBoundOfTheQuota(t *testing.T) {
	pol := policy()
	pol.Quota.ToolServers = 1 // the bound is the quota plus a margin of 10 percent and 100
	e := newEnv(t, pol)
	for i := 0; i < 110; i++ {
		e.item("toolservers", team, fmt.Sprintf("s%03d", i))
	}
	e.start()
	until(t, "the namespace is reported not in sync", func() bool {
		s, ok := notInSync(e, team)
		return ok && s.Failing && slices.Contains(s.Kinds, api.ToolServerKind)
	})
	for _, r := range e.srv.Matching("GET", "/namespaces/"+team+"/toolservers") {
		if !strings.Contains(r.Query, "limit=500") {
			t.Fatalf("a registry list is read in pages of 500: %q", r.Query)
		}
	}
	for _, k := range e.trace() {
		if k.NS == team {
			t.Fatalf("%v was evaluated from a list that failed", k)
		}
	}
}

func TestTheListBoundIsTheQuotaPlusAMargin(t *testing.T) {
	if got := listBound(1); got != 101 {
		t.Errorf("1 -> %d", got)
	}
	if got := listBound(50000); got != 55100 {
		t.Errorf("50000 -> %d", got)
	}
}

// A platform namespace with no registry object at all (a fresh install) must still make the controller Ready: nothing is queued, so the controller has to
// notice by itself that the first pass is done.
func TestAnEmptyPlatformNamespaceIsReady(t *testing.T) {
	e := newEnv(t, policy())
	e.start()
	e.waitReady()
}

// What gitOpsIdentities does in mode two-person (ADR 0033 section 3 "GitOps" and Amendment 5). The controller says what the
// decision logic says, and this test records it for the three cases.
func TestGitOpsIdentitiesInTwoPersonMode(t *testing.T) {
	const a, b, person = "system:serviceaccount:argocd:applier-a", "system:serviceaccount:argocd:applier-b", "carol"
	cases := []struct{ name, publisher, approver, wantState, wantCode, wantVia string }{
		{"the same listed identity publishes and approves", a, a, "Approved", "Accepted", "GitOps"},
		{"two different listed identities", a, b, "Approved", "Accepted", "GitOps"},
		{"one listed identity and one that is not", a, person, "Draft", "SharedIdentity", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			pol := policy()
			pol.GitOpsIdentities = []string{a, b}
			pol.Approval.Namespaces[team] = catalog.PolicyRegistryNamespace{Mode: "two-person"}
			e := newEnv(t, pol)
			e.item("toolservers", team, "vuln")
			n, h := e.serverVersion(team, "vuln", "1", c.publisher)
			e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, c.approver)
			e.start()
			e.waitStatus("toolserverversions", team, n, stateIs(c.wantState))
			st := e.waitStatus("registryapprovals", team, "ok", func(m map[string]any) bool { return cond(m, "Accepted") != nil })
			ac := cond(st, "Accepted")
			gotCode, _ := ac["reason"].(string)
			via, _ := st["approvedVia"].(string)
			if gotCode != c.wantCode || via != c.wantVia {
				t.Errorf("approval: reason %q approvedVia %q, want %q and %q", gotCode, via, c.wantCode, c.wantVia)
			}
			t.Logf("publisher %s, approver %s: version %s, approval %s, approvedVia %q", c.publisher, c.approver, c.wantState, gotCode, via)
		})
	}
}

// A profile version that is added queues the server items it pins, and one that is deleted queues the ones it no longer pins: usedBy.profiles follows.
func TestAPinChangeQueuesTheServerItemsItPinsAndNoLongerPins(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "s1")
	e.item("toolservers", team, "s2")
	e.item("toolprofiles", team, "p")
	s1, h1 := e.serverVersion(team, "s1", "1", "alice")
	s2, h2 := e.serverVersion(team, "s2", "1", "alice")
	e.start()
	e.waitReady()
	usedBy := func(item string) func(map[string]any) bool {
		return func(m map[string]any) bool {
			u, _ := m["usedBy"].(map[string]any)
			return u != nil && u["profiles"] == float64(0)
		}
	}
	e.waitStatus("toolservers", team, "s1", usedBy("s1"))
	e.profileVersion(team, "p", "1", "alice", [3]string{team, s1, h1})
	e.waitStatus("toolservers", team, "s1", func(m map[string]any) bool { u, _ := m["usedBy"].(map[string]any); return u["profiles"] == float64(1) })
	e.profileVersion(team, "p", "2", "alice", [3]string{team, s2, h2})
	e.waitStatus("toolservers", team, "s2", func(m map[string]any) bool { u, _ := m["usedBy"].(map[string]any); return u["profiles"] == float64(1) })
	e.deleteObj(api.ToolProfileVersionKind, team, "p.1")
	e.waitStatus("toolservers", team, "s1", usedBy("s1"))
}

// A reason that the reference page does not document is never written as it is: the kind's catch-all reason is written and the bug is logged.
func TestAReasonThatIsNotDocumentedIsNeverWrittenAsIs(t *testing.T) {
	buf := &safeBuf{}
	c, err := New(Config{Policy: policy(), Log: slog.New(slog.NewJSONHandler(buf, nil))})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []struct{ kind, typ, wantStatus string }{
		{api.ToolServerVersionKind, "Accepted", "False"}, {api.RegistryApprovalKind, "Accepted", "False"},
		{api.ToolServerKind, "Ready", "Unknown"}, {api.ToolProfileKind, "Ready", "Unknown"},
	} {
		got := c.conditions(k.kind, &obj{Gen: 1}, "2026-12-28T00:00:00Z", api.Condition{Type: k.typ, Status: "True", Reason: "MadeUp"})
		if len(got) != 1 || !api.ValidRegistryReason(k.kind, k.typ, got[0].Reason) || got[0].Reason == "MadeUp" || got[0].Status != k.wantStatus {
			t.Errorf("%s %s: %+v", k.kind, k.typ, got)
		}
	}
	if !strings.Contains(buf.String(), "bad_reason") {
		t.Error("the bug is logged")
	}
}

// There is at most one pending retry for each object, and it is gone when it has fired.
func TestOneRetryIsPendingForEachObject(t *testing.T) {
	var started, stopped int
	var fire []func()
	c, err := New(Config{Policy: policy(), Backoff: time.Hour, AfterFunc: func(d time.Duration, f func()) func() {
		started++
		fire = append(fire, f)
		return func() { stopped++ }
	}})
	if err != nil {
		t.Fatal(err)
	}
	k := Key{team, api.ToolServerKind, "vuln"}
	for i := 0; i < 5; i++ {
		c.retryLater(k)
	}
	if started != 1 {
		t.Fatalf("%d timers for one object", started)
	}
	c.retryLater(Key{team, api.ToolServerKind, "other"})
	if started != 2 {
		t.Fatalf("a second object has its own retry: %d", started)
	}
	fire[0]() // the first has fired
	c.retryLater(k)
	if started != 3 {
		t.Fatalf("after a retry has fired the object may have another: %d", started)
	}
}

// A key that was queued before its namespace lost sync is not evaluated when it is popped: the guard in evaluate, besides the queue that drops new keys.
func TestAKeyQueuedBeforeTheNamespaceLostSyncIsNotEvaluated(t *testing.T) {
	var n int
	c, err := New(Config{Policy: policy(), Trace: func(Key) { n++ }})
	if err != nil {
		t.Fatal(err)
	}
	k := Key{team, api.ToolServerKind, "vuln"}
	c.evaluate(context.Background(), k)
	if n != 0 {
		t.Fatal("evaluated a namespace that was never ready")
	}
	c.ready[team] = true
	c.phases[team] = &phaseEntry{at: time.Now()} // the phase was read: not terminating
	c.evaluate(context.Background(), k)
	if n != 1 {
		t.Fatalf("a ready namespace is evaluated: %d", n)
	}
	c.ready[team] = false
	c.evaluate(context.Background(), k)
	if n != 1 {
		t.Fatal("evaluated after the namespace lost sync")
	}
}

// ---- a watch that does not deliver is not in sync (one state machine for each store) ----

// failWatches makes every watch of the registry kind plural in ns answer 500 while on is true; list counts the lists of it.
func failWatches(e *env, plural, ns string, on *atomic.Bool, lists *atomic.Int32) {
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if !strings.Contains(r.Path, "/namespaces/"+ns+"/"+plural) || r.Method != "GET" {
			return 0, nil, false
		}
		if strings.Contains(r.Query, "watch=true") {
			if on.Load() {
				return 500, map[string]any{"kind": "Status", "code": 500, "reason": "InternalError"}, true
			}
		} else if lists != nil {
			lists.Add(1)
		}
		return 0, nil, false
	}
}

func (e *env) noEvaluationFrom(ns string, d time.Duration) {
	e.t.Helper()
	time.Sleep(d)
	for _, k := range e.trace() {
		if k.NS == ns {
			e.t.Fatalf("%v was evaluated while the namespace was not in sync", k)
		}
	}
}

// A watch that keeps failing (it never says 410) leaves the cache without events: the namespace is not in sync, nothing is evaluated from it, and a
// retirement that arrived meanwhile shows when the watch works again. The state change is logged once, not once for each attempt.
func TestAWatchThatKeepsFailingMakesTheNamespaceNotInSync(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.Backoff = 20 * time.Millisecond })
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var fail atomic.Bool
	failWatches(e, "registryapprovals", team, &fail, nil)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	fail.Store(true)
	e.srv.EndWatches("registryapprovals", team)
	until(t, "the namespace is reported not in sync", func() bool {
		s, ok := notInSync(e, team)
		return ok && s.Failing && slices.Contains(s.Kinds, api.RegistryApprovalKind)
	})
	e.resetTrace()
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.item("toolservers", team, "other")
	e.noEvaluationFrom(team, 400*time.Millisecond) // many attempts at 20 ms
	if _, ok := notInSync(e, team); !ok {
		t.Fatal("the namespace went back to in sync while its watch still fails")
	}
	if got := e.ctl.Lookup(team, api.ToolServerVersionKind, n); got != NotLoaded {
		t.Errorf("a namespace not in sync is NotLoaded, got %v", got)
	}
	if n := strings.Count(e.log.String(), "registry cache not in sync"); n != 1 {
		t.Errorf("the change of state is logged once, got %d lines", n)
	}
	fail.Store(false)
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	until(t, "in sync again", func() bool { _, ok := notInSync(e, team); return !ok })
}

// After a 410 the cache is known to be incomplete: it is not in sync while the list that follows is still running. The same holds for a watch that opens
// and then fails: a 410 sent as an event, another error event, or a stream that is cut in the middle of an event.
func TestAGoneWatchMakesTheNamespaceNotInSyncWhileTheListRuns(t *testing.T) {
	for _, mode := range []string{"http", "event", "error", "cut"} {
		t.Run(mode, func(t *testing.T) { aWatchThatFailsIsNotInSyncWhileTheListRuns(t, mode) })
	}
}

func aWatchThatFailsIsNotInSyncWhileTheListRuns(t *testing.T, mode string) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var hold atomic.Bool
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if hold.Load() && r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+team+"/registryapprovals") && !strings.Contains(r.Query, "watch=true") {
			<-release
		}
		return 0, nil, false
	}
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	hold.Store(true)
	e.srv.DropWatches("registryapprovals", team, mode)
	until(t, "the namespace is reported not in sync while the list is held", func() bool { _, ok := notInSync(e, team); return ok })
	e.resetTrace()
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.item("toolservers", team, "other")
	e.noEvaluationFrom(team, 300*time.Millisecond)
	hold.Store(false)
	once.Do(func() { close(release) })
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	until(t, "in sync again", func() bool { _, ok := notInSync(e, team); return !ok })
}

// A watch that ends cleanly (the server's timeout) is not a failure: the namespace stays in sync, the watch starts again from the last version, and the
// cache is not listed again.
func TestACleanWatchEndKeepsTheNamespaceInSyncAndListsNothingAgain(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var off atomic.Bool
	var lists atomic.Int32
	failWatches(e, "registryapprovals", team, &off, &lists)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	before := lists.Load()
	for i := 0; i < 3; i++ {
		e.srv.EndWatches("registryapprovals", team)
		time.Sleep(1200 * time.Millisecond) // the watch starts again after a second
		if len(e.ctl.NotInSync()) != 0 {
			t.Fatalf("a clean end of the watch is not a failure: %v", e.ctl.NotInSync())
		}
	}
	if got := lists.Load(); got != before {
		t.Errorf("%d lists after the clean ends, want none", got-before)
	}
	// events still arrive on the new watch
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
}

// The platform namespace is read by every decision: a watch of it that fails stops every namespace, and all resume when a list works again.
func TestAPlatformWatchThatFailsStopsEveryNamespaceAndAllResume(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.Backoff = 20 * time.Millisecond })
	e.item("toolservers", team, "vuln")
	e.item("toolservers", team2, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var fail atomic.Bool
	failWatches(e, "registryapprovals", plat, &fail, nil)
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	fail.Store(true)
	e.srv.EndWatches("registryapprovals", plat)
	until(t, "the platform namespace is reported", func() bool { s, ok := notInSync(e, plat); return ok && s.Failing })
	e.resetTrace()
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.item("toolservers", team2, "other")
	e.noEvaluationFrom(team, 300*time.Millisecond)
	e.noEvaluationFrom(team2, 0)
	if n := strings.Count(e.log.String(), "registry cache not in sync"); n != 1 {
		t.Errorf("the change of state is logged once, got %d lines", n)
	}
	fail.Store(false)
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	e.waitStatus("toolservers", team2, "other", func(m map[string]any) bool { return m["conditions"] != nil })
}

// During a slow first sync (the first list has not returned) a namespace is reported not in sync, so that an operator sees which one holds the start back.
func TestANamespaceWhoseFirstListIsSlowIsReportedNotInSync(t *testing.T) {
	e := newEnv(t, policy())
	release := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(release) }) })
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+team+"/toolservers") && !strings.Contains(r.Query, "watch=true") {
			<-release
		}
		return 0, nil, false
	}
	e.start()
	until(t, "the slow namespace is reported", func() bool {
		s, ok := notInSync(e, team)
		return ok && slices.Contains(s.Kinds, api.ToolServerKind)
	})
	once.Do(func() { close(release) })
	until(t, "in sync", func() bool { return len(e.ctl.NotInSync()) == 0 })
}

// ---- gaps found by the mutation pass ----

func (e *env) approveAt(ns, name, kind, subject, hash, state, user string, created time.Time) {
	spec := map[string]any{"subject": map[string]any{"kind": kind, "name": subject}, "state": state, "approver": map[string]any{"user": user}, "reason": "ok"}
	if state == api.StateApproved {
		spec["subject"].(map[string]any)["hash"] = hash
	}
	m := meta(ns, name)
	m["creationTimestamp"] = created.UTC().Format(time.RFC3339)
	e.srv.Seed("registryapprovals", map[string]any{"metadata": m, "spec": spec})
}

// Old stop decisions are kept in the capped list, even when 70 newer Approved ones exist (the order is the kind of decision first, the age second).
func TestOldStopDecisionsStayInTheCappedListBeneathNewerApprovals(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	t0 := time.Now().Add(-48 * time.Hour)
	e.approveAt(team, "stop-a", api.ToolServerVersionKind, n, "", api.StateRetired, "alice", t0)
	e.approveAt(team, "stop-b", api.ToolServerVersionKind, n, "", api.StateRetired, "bob", t0.Add(time.Minute))
	e.approveAt(team, "dep", api.ToolServerVersionKind, n, "", api.StateDeprecated, "alice", t0.Add(2*time.Minute))
	for i := 0; i < 70; i++ {
		e.approveAt(team, fmt.Sprintf("ok-%02d", i), api.ToolServerVersionKind, n, h, api.StateApproved, "alice", t0.Add(time.Hour+time.Duration(i)*time.Minute))
	}
	e.start()
	st := e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
	l := st["approvals"].([]any)
	if len(l) != 64 {
		t.Fatalf("%d names", len(l))
	}
	for _, must := range []any{"stop-a", "stop-b", "dep"} {
		if !slices.Contains(l, must) {
			t.Errorf("%v is older than the Approved ones and still belongs in the list: %v", must, l)
		}
	}
}

// Among Approved approvals the newest are kept, not the oldest. The logic judges at most 64 Approved ones; with three stop decisions on top, three
// Approved ones leave the list, and they are the oldest.
func TestTheCappedListKeepsTheNewestApprovedOnes(t *testing.T) {
	e := newEnv(t, policy())
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	t0 := time.Now().Add(-48 * time.Hour)
	for i := 0; i < 64; i++ {
		e.approveAt(team, fmt.Sprintf("ok-%02d", i), api.ToolServerVersionKind, n, h, api.StateApproved, "alice", t0.Add(time.Duration(i)*time.Minute))
	}
	for i := 0; i < 3; i++ {
		e.approveAt(team, fmt.Sprintf("dep-%d", i), api.ToolServerVersionKind, n, "", api.StateDeprecated, "alice", t0.Add(time.Duration(i)*time.Minute))
	}
	e.start()
	st := e.waitStatus("toolserverversions", team, n, func(m map[string]any) bool {
		c, _ := m["controller"].(map[string]any)
		return c["approvalsLeftOut"] == float64(3)
	})
	l := st["approvals"].([]any)
	if len(l) != 64 || !slices.Contains(l, any("ok-63")) || !slices.Contains(l, any("ok-03")) || slices.Contains(l, any("ok-00")) || slices.Contains(l, any("ok-02")) {
		t.Fatalf("the three oldest Approved ones (ok-00 to ok-02) are the ones left out: %v", l)
	}
}

// The cut of a long message is part of conditions(): a message from any path is cut, not only the one a test happens to use.
func TestConditionsCutALongMessageFromAnyPath(t *testing.T) {
	c, err := New(Config{Policy: policy()})
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("é", 3000)
	for _, k := range []struct{ kind, typ, reason string }{
		{api.ToolServerVersionKind, "Accepted", "Accepted"}, {api.ToolProfileVersionKind, "Accepted", "Accepted"},
		{api.RegistryApprovalKind, "Accepted", "Accepted"}, {api.ToolServerKind, "Ready", "Ready"}, {api.ToolProfileKind, "Ready", "Unknown"},
	} {
		got := c.conditions(k.kind, &obj{Gen: 1}, "2026-12-28T00:00:00Z", api.Condition{Type: k.typ, Status: "True", Reason: k.reason, Message: long})
		if len(got) != 1 || len([]rune(got[0].Message)) != 1024 {
			t.Errorf("%s: %d characters in the message", k.kind, len([]rune(got[0].Message)))
		}
	}
}

// The wait before the next list after a failed watch grows with each failure in a row and has a bound.
func TestTheWaitAfterAFailedWatchGrowsAndIsBounded(t *testing.T) {
	b := 10 * time.Second
	for fails, want := range []time.Duration{b, 2 * b, 3 * b, 3 * b, 3 * b} {
		if got := watchBackoff(b, fails); got != want {
			t.Errorf("after %d failures in a row: %v, want %v", fails, got, want)
		}
	}
	if got := watchBackoff(b, 1<<20); got != 3*b {
		t.Errorf("a large count: %v, want %v", got, 3*b)
	}
}

// A server that answers 410 to every watch right after every list (or opens the watch and sends the 410 as an event) must not make the controller list
// without a wait, write a log line for each attempt, or evaluate the namespace over and over. When the watch works again, a stop made meanwhile shows.
func TestAGoneAnswerAfterEveryListDoesNotSpin(t *testing.T) {
	for _, mode := range []string{"http", "event"} {
		t.Run(mode, func(t *testing.T) {
			e := newEnv(t, policy())
			e.item("toolservers", team, "vuln")
			n, h := e.serverVersion(team, "vuln", "1", "alice")
			e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
			var armed atomic.Bool
			var lists atomic.Int64
			e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
				if armed.Load() && r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+team+"/registryapprovals") && !strings.Contains(r.Query, "watch=true") {
					lists.Add(1)
					e.srv.GoneNextWatch("registryapprovals", team, mode)
				}
				return 0, nil, false
			}
			e.start()
			e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
			e.quiet()
			armed.Store(true)
			e.srv.DropWatches("registryapprovals", team, mode)
			until(t, "the first list after the 410", func() bool { return lists.Load() > 0 })
			e.resetTrace()
			lines := strings.Count(e.log.String(), "\n")
			lists.Store(0)
			time.Sleep(600 * time.Millisecond) // the backoff of the test is 20 ms, so at most 60 ms between two lists
			gotLists, gotLines, gotEvals := lists.Load(), strings.Count(e.log.String(), "\n")-lines, len(e.trace())
			if gotLists > 40 {
				t.Errorf("%d lists in 600 ms: the 410 path lists without a wait", gotLists)
			}
			if gotLists < 3 {
				t.Errorf("%d lists in 600 ms: the controller stopped trying", gotLists)
			}
			if gotLines > 200 {
				t.Errorf("%d log lines in 600 ms", gotLines)
			}
			if gotEvals > 200 {
				t.Errorf("%d evaluations in 600 ms", gotEvals)
			}
			e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
			armed.Store(false)
			e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
			until(t, "in sync again", func() bool { _, ok := notInSync(e, team); return !ok })
		})
	}
}

// A watch is not left open for ever: after WatchMax the controller closes it and opens it again from the last version. A stream that stays open but sends
// nothing (a proxy that holds a dead connection) is then bounded by that time. It is not a failure: no list, the namespace stays in sync.
func TestAnOpenWatchIsOpenedAgainAfterTheLongestTime(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.WatchMax = 60 * time.Millisecond })
	e.item("toolservers", team, "vuln")
	n, h := e.serverVersion(team, "vuln", "1", "alice")
	e.approve(team, "ok", api.ToolServerVersionKind, n, h, api.StateApproved, "alice")
	var lists, watches atomic.Int64
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/namespaces/"+team+"/registryapprovals") {
			if strings.Contains(r.Query, "watch=true") {
				watches.Add(1)
			} else {
				lists.Add(1)
			}
		}
		return 0, nil, false
	}
	e.start()
	e.waitStatus("toolserverversions", team, n, stateIs("Approved"))
	e.quiet()
	l0, w0 := lists.Load(), watches.Load()
	deadline := time.Now().Add(700 * time.Millisecond)
	for time.Now().Before(deadline) {
		if len(e.ctl.NotInSync()) != 0 {
			t.Fatalf("opening a watch again is not a failure: %v", e.ctl.NotInSync())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if got := watches.Load() - w0; got < 3 {
		t.Errorf("%d watches opened in 700 ms with a longest time of 60 ms, want at least 3", got)
	}
	if got := lists.Load() - l0; got != 0 {
		t.Errorf("%d lists, want none", got)
	}
	if strings.Contains(e.log.String(), "registry cache not in sync") {
		t.Error("a planned end of a watch was logged as a failure")
	}
	e.approve(team, "stop", api.ToolServerVersionKind, n, "", api.StateRetired, "alice")
	e.waitStatus("toolserverversions", team, n, stateIs("Retired"))
}
