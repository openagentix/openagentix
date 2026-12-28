package registryctl

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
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
	}
}

func newEnv(t *testing.T, pol *catalog.PolicyRegistry, mutate ...func(*Config)) *env {
	t.Helper()
	srv := kubetest.New()
	t.Cleanup(srv.Close)
	cl := kube.New(srv.URL, http.DefaultClient, func() (string, error) { return "", nil })
	e := &env{t: t, srv: srv, cl: cl, log: &safeBuf{}}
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

// The status of each kind as the controller writes it, kept as a file. The admission guard test (hack/ci/guardtest) reads the same files, so the
// guard is tried with what the controller really sends and not with a copy that could drift. Run with UPDATE_GOLDEN=1 to write them again.
func TestStatusAsWrittenMatchesTheFilesTheGuardTestReads(t *testing.T) {
	fixed := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	e := newEnv(t, policy(), func(c *Config) { c.Now = func() time.Time { return fixed } })
	e.item("toolservers", team, "vuln")
	e.item("toolprofiles", team, "lookup")
	sv, sh := e.serverVersion(team, "vuln", "1", "alice")
	pv := e.profileVersion(team, "lookup", "1", "alice", [3]string{team, sv, sh})
	e.approve(team, "a1", api.ToolServerVersionKind, sv, sh, api.StateApproved, "alice")
	e.approve(team, "a2", api.ToolProfileVersionKind, pv, profileHash(e, team, pv), api.StateApproved, "alice")
	e.start()
	e.waitStatus("toolprofileversions", team, pv, stateIs("Approved"))
	e.waitStatus("toolprofiles", team, "lookup", has("Ready", "Unknown", "GatewayUnknown"))
	e.waitStatus("toolservers", team, "vuln", has("Ready", "True", "Ready"))
	e.waitStatus("registryapprovals", team, "a2", has("Accepted", "True", ""))
	e.quiet()
	for _, g := range []struct{ plural, name string }{{"toolservers", "vuln"}, {"toolserverversions", sv}, {"toolprofiles", "lookup"}, {"toolprofileversions", pv}, {"registryapprovals", "a1"}} {
		got, _ := json.MarshalIndent(e.status(g.plural, team, g.name), "", "  ")
		got = append(got, '\n')
		file := "testdata/status-" + g.plural + ".json"
		if os.Getenv("UPDATE_GOLDEN") != "" {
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
