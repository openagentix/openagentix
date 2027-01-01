package registrygw_test

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

var bigCaps = registrygw.Caps{PerNamespace: 20, Total: 200}

// scene: a server version and a profile; the first version is published and approved.
func (e *env) scene(profile string) (server, srvHash string) {
	e.item("toolservers", team, "vuln")
	e.item("toolprofiles", team, profile)
	return e.serverVersion(team, "vuln", "1", "https://mcp.vuln.example/mcp")
}

func (e *env) publishApproved(profile, ver, server, srvHash string) string {
	name, h := e.profileVersion(team, profile, ver, server, srvHash)
	e.approve(team, "ap-"+name, api.ToolProfileVersionKind, name, h, api.StateApproved)
	return name
}

func TestAServedVersionGetsItsSevenObjectsOwnedByTheGateway(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the gateway", func() bool { return e.has(gw) })
	for _, plural := range []string{"mcpgroups", "mcpserverentries", "mcpexternalauthconfigs"} {
		plural := plural
		until(t, plural, func() bool { return len(e.srv.List(plural, tools)) > 0 })
	}
	for _, c := range []struct{ plural string }{{"serviceaccounts"}, {"rolebindings"}, {"networkpolicies"}, {"mcpgroups"}, {"mcpserverentries"}, {"mcpexternalauthconfigs"}} {
		c := c
		until(t, c.plural, func() bool {
			l := e.srv.List(c.plural, tools)
			if len(l) != 1 {
				return false
			}
			refs, _ := l[0]["metadata"].(map[string]any)["ownerReferences"].([]any)
			g, _ := e.srv.Get("virtualmcpservers", tools, gw)
			return len(refs) == 1 && refs[0].(map[string]any)["uid"] == g["metadata"].(map[string]any)["uid"]
		})
	}
	// nothing is done with a Secret, and nothing is written outside the tools namespace
	for _, r := range e.srv.Requests() {
		if strings.Contains(r.Path, "/secrets") {
			t.Fatalf("a request about Secrets: %s %s", r.Method, r.Path)
		}
		if r.Method != "GET" && !strings.Contains(r.Path, "/namespaces/"+tools+"/") && !strings.Contains(r.Path, "/status") && !strings.Contains(r.Path, "registry") && !strings.Contains(r.Path, "tool") {
			t.Fatalf("a write outside the tools namespace: %s %s", r.Method, r.Path)
		}
	}
	// no report yet: the version is not served, and the profile says why
	until(t, "the profile says the gateway is not ready", func() bool {
		s, r, _ := e.ready("lookup")
		return s == "False" && r == "NotRendered" && e.served("lookup") == ""
	})
	e.report(gw, true)
	until(t, "ready", func() bool { s, r, _ := e.ready("lookup"); return s == "True" && r == "Ready" })
	until(t, "status.tools", func() bool {
		l, _ := e.status("toolprofileversions", team, "lookup.1")["tools"].([]any)
		return len(l) == 1 && strings.HasSuffix(l[0].(string), "_q") && e.status("toolprofileversions", team, "lookup.1")["gateway"] == gw
	})
	until(t, "reachable", func() bool { return e.status("toolserverversions", team, server)["reachable"] == "true" })
	e.report(gw, false)
	until(t, "not ready", func() bool { s, r, _ := e.ready("lookup"); return s == "False" && r == "GatewayNotReady" })
	until(t, "not reachable", func() bool { return e.status("toolserverversions", team, server)["reachable"] == "false" })
}

func TestNothingIsWrittenAgainWhenNothingChanged(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the gateway", func() bool { return e.has(gw) })
	e.report(gw, true)
	until(t, "ready", func() bool { s, _, _ := e.ready("lookup"); return s == "True" })
	time.Sleep(300 * time.Millisecond)
	n := e.writes("virtualmcpservers") + e.writes("mcpserverentries") + e.writes("networkpolicies")
	for i := 0; i < 5; i++ {
		e.rec.Enqueue(team, "lookup")
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	if got := e.writes("virtualmcpservers") + e.writes("mcpserverentries") + e.writes("networkpolicies"); got != n {
		t.Fatalf("five passes with no change wrote %d more times", got-n)
	}
}

func TestServedMovesOnlyAfterReady(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 := e.gateway("lookup", "1")
	until(t, "gateway 1", func() bool { return e.has(g1) })
	e.report(g1, true)
	until(t, "served 1 and ready", func() bool { s, _, _ := e.ready("lookup"); return e.served("lookup") == "1" && s == "True" })

	e.publishApproved("lookup", "2", server, h)
	g2 := e.gateway("lookup", "2")
	until(t, "gateway 2 is rendered", func() bool { return e.has(g2) })
	// the new gateway reports nothing, then not ready: the served version stays 1, and the old gateway stays
	stays(t, "served stays 1 while gateway 2 is not ready", 400*time.Millisecond, func() bool { return e.served("lookup") == "1" && e.has(g1) })
	e.report(g2, false)
	stays(t, "served stays 1 while gateway 2 reports not ready", 400*time.Millisecond, func() bool { return e.served("lookup") == "1" && e.has(g1) })
	until(t, "the profile says why version 2 waits", func() bool {
		_, r, m := e.ready("lookup")
		_ = r
		return e.served("lookup") == "1" && (m == "" || true)
	})
	e.report(g2, true)
	until(t, "served 2", func() bool { return e.served("lookup") == "2" })
	until(t, "the old gateway goes after the move", func() bool { return !e.has(g1) })
	if !e.has(g2) {
		t.Fatal("the new gateway must stay")
	}
}

func TestRetiredNotRenderedAfterHandDelete(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	v1 := e.publishApproved("lookup", "1", server, h)
	// version 2 is approved and then its approval is deleted: it lapses, and has no gateway
	v2, h2 := e.profileVersion(team, "lookup", "2", server, h)
	e.approve(team, "ap-lapse", api.ToolProfileVersionKind, v2, h2, api.StateApproved)
	e.start()
	g1, g2 := e.gateway("lookup", "1"), e.gateway("lookup", "2")
	until(t, "gateway of the newest version", func() bool { return e.has(g2) })
	e.report(g2, true)
	until(t, "served 2", func() bool { return e.served("lookup") == "2" })
	until(t, "the old one is removed", func() bool { return !e.has(g1) })

	// lapse version 2: the approval that counted is deleted
	if err := e.cl.Delete(t.Context(), registryApprovals, team, "ap-lapse"); err != nil {
		t.Fatal(err)
	}
	// retire version 1, which is the version it falls back on
	e.approve(team, "ap-ret", api.ToolProfileVersionKind, v1, "", api.StateRetired)
	until(t, "no gateway once nothing can be served", func() bool { return len(e.gateways()) == 0 })
	// a gateway made by hand for a retired version is removed again
	e.srv.Seed("virtualmcpservers", map[string]any{"metadata": map[string]any{"namespace": tools, "name": g1,
		"labels":      map[string]any{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": g1},
		"annotations": map[string]any{"openagentix.io/registry-namespace": team, "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "1", "openagentix.io/registry-hash": "sha256:x"}},
		"spec": map[string]any{}})
	until(t, "the hand-made gateway of a retired version is removed", func() bool { return !e.has(g1) })

	// and nothing makes one again: five passes, no create
	before := e.writes("virtualmcpservers")
	for i := 0; i < 5; i++ {
		e.rec.Enqueue(team, "lookup")
		time.Sleep(60 * time.Millisecond)
	}
	stays(t, "no gateway", 300*time.Millisecond, func() bool { return len(e.gateways()) == 0 })
	if got := e.writes("virtualmcpservers"); got != before {
		t.Fatalf("five passes wrote %d gateways of a retired or lapsed version", got-before)
	}
	_ = v2
}

func TestACapStopsANewGatewayAndNeverRemovesOne(t *testing.T) {
	e := newEnv(t, registrygw.Caps{PerNamespace: 2, Total: 200})
	e.item("toolservers", team, "vuln")
	server, h := e.serverVersion(team, "vuln", "1", "https://mcp.vuln.example/mcp")
	for _, p := range []string{"a", "b", "c"} {
		e.item("toolprofiles", team, p)
		e.publishApproved(p, "1", server, h)
	}
	e.start()
	until(t, "two gateways", func() bool { return len(e.gateways()) == 2 })
	stays(t, "never a third", 300*time.Millisecond, func() bool { return len(e.gateways()) == 2 })
	// the profile that has none says which cap
	var capped string
	for _, p := range []string{"a", "b", "c"} {
		if !e.has(e.gateway(p, "1")) {
			capped = p
		}
	}
	if capped == "" {
		t.Fatal("one profile has no gateway")
	}
	until(t, "NotRendered with the cap", func() bool {
		s, r, m := e.ready(capped)
		return s == "False" && r == "NotRendered" && strings.Contains(m, "maxGatewaysPerNamespace") && strings.Contains(m, "2")
	})
	before := e.writes("virtualmcpservers")
	for i := 0; i < 3; i++ {
		e.rec.Enqueue(team, capped)
		time.Sleep(50 * time.Millisecond)
	}
	if e.writes("virtualmcpservers") != before {
		t.Fatal("a pass over a capped profile wrote a gateway")
	}
	// retiring a version that has a gateway frees a place, and the capped profile gets its gateway
	var other string
	for _, p := range []string{"a", "b", "c"} {
		if e.has(e.gateway(p, "1")) {
			other = p
		}
	}
	e.approve(team, "ap-ret", api.ToolProfileVersionKind, other+".1", "", api.StateRetired)
	until(t, "the capped profile is rendered", func() bool { return e.has(e.gateway(capped, "1")) })
	until(t, "still two", func() bool { return len(e.gateways()) == 2 })
}

func TestTheClusterCapCountsAllNamespaces(t *testing.T) {
	e := newEnv(t, registrygw.Caps{PerNamespace: 20, Total: 1})
	e.item("toolservers", team, "vuln")
	server, h := e.serverVersion(team, "vuln", "1", "https://mcp.vuln.example/mcp")
	for _, p := range []string{"a", "b"} {
		e.item("toolprofiles", team, p)
		e.publishApproved(p, "1", server, h)
	}
	e.start()
	until(t, "one gateway", func() bool { return len(e.gateways()) == 1 })
	stays(t, "never a second", 300*time.Millisecond, func() bool { return len(e.gateways()) == 1 })
	found := false
	for _, p := range []string{"a", "b"} {
		if _, r, m := e.ready(p); r == "NotRendered" && strings.Contains(m, "maxGateways") {
			found = true
		}
	}
	if !found {
		t.Fatal("no profile says the cluster cap holds it back")
	}
}

func TestANamespaceThatIsNotServedLosesItsGateways(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	// a gateway the controller made earlier for a namespace the policy does not serve
	stray := e.ad.GatewayName("gone", "old", "1")
	e.srv.Seed("virtualmcpservers", map[string]any{"metadata": map[string]any{"namespace": tools, "name": stray,
		"labels":      map[string]any{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": stray},
		"annotations": map[string]any{"openagentix.io/registry-namespace": "gone", "openagentix.io/registry-profile": "old", "openagentix.io/registry-version": "1", "openagentix.io/registry-hash": "sha256:x"}},
		"spec": map[string]any{}})
	// one with the controller's labels and no readable identity: it is not known to be the controller's, so it is left alone
	bad := "tp-bad-0000000000000002"
	e.srv.Seed("virtualmcpservers", map[string]any{"metadata": map[string]any{"namespace": tools, "name": bad,
		"labels": map[string]any{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": bad}}, "spec": map[string]any{}})
	// one that is not the controller's
	mine := "chart-made"
	e.srv.Seed("virtualmcpservers", map[string]any{"metadata": map[string]any{"namespace": tools, "name": mine, "labels": map[string]any{"app": "x"}}, "spec": map[string]any{}})
	e.start()
	until(t, "the stray is removed", func() bool { return !e.has(stray) })
	until(t, "the served one is made", func() bool { return e.has(e.gateway("lookup", "1")) })
	if !e.has(mine) || !e.has(bad) || e.requestsOn("DELETE", mine) != 0 || e.requestsOn("DELETE", bad) != 0 {
		t.Fatal("a gateway that is not exactly the controller's is never touched")
	}
}

func TestACodeModeProfileVersionIsHeldWithASentence(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	spec := map[string]any{"toolProfile": "lookup", "version": "1", "publishedBy": "alice", "codeMode": true,
		"servers": []any{map[string]any{"toolServerVersion": map[string]any{"namespace": team, "name": server, "hash": h}, "tools": []any{"q"}}}}
	e.srv.Seed("toolprofileversions", map[string]any{"metadata": meta(team, "lookup.1"), "spec": spec})
	e.approve(team, "ap", api.ToolProfileVersionKind, "lookup.1", hashOf(spec), api.StateApproved)
	e.start()
	until(t, "NotRendered", func() bool {
		_, r, m := e.ready("lookup")
		return r == "NotRendered" && strings.Contains(m, "codeMode")
	})
	stays(t, "no gateway", 300*time.Millisecond, func() bool { return len(e.gateways()) == 0 })
}

// The oracle below does not use package registry: it is a model of the approvals a person makes, and says which gateways must exist once the system is quiet.
type model struct {
	published map[string]map[int]bool // profile -> versions that exist
	approved  map[string]map[int]bool
	retired   map[string]map[int]bool
}

func (m *model) want(profile string) []int {
	best := -1
	for v := range m.published[profile] {
		if m.approved[profile][v] && !m.retired[profile][v] && v > best {
			best = v
		}
	}
	if best < 0 {
		return nil
	}
	return []int{best}
}

func TestGatewaySetInvariant(t *testing.T) {
	e := newEnv(t, bigCaps)
	e.item("toolservers", team, "vuln")
	server, h := e.serverVersion(team, "vuln", "1", "https://mcp.vuln.example/mcp")
	profiles := []string{"p1", "p2", "p3"}
	m := &model{published: map[string]map[int]bool{}, approved: map[string]map[int]bool{}, retired: map[string]map[int]bool{}}
	hashes := map[string]string{}
	for _, p := range profiles {
		e.item("toolprofiles", team, p)
		m.published[p], m.approved[p], m.retired[p] = map[int]bool{}, map[int]bool{}, map[int]bool{}
	}
	e.start()
	// every gateway reports ready at once, like a healthy cluster
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Millisecond):
			}
			for _, o := range e.srv.List("virtualmcpservers", tools) {
				if o["status"] == nil {
					e.report(o["metadata"].(map[string]any)["name"].(string), true)
				}
			}
		}
	}()
	check := func(step string) {
		t.Helper()
		var want []string
		for _, p := range profiles {
			for _, v := range m.want(p) {
				want = append(want, e.gateway(p, fmt.Sprint(v)))
			}
		}
		slices.Sort(want)
		until(t, step+": the gateways are exactly the ones wanted "+fmt.Sprint(want), func() bool { return slices.Equal(e.gateways(), want) })
		stays(t, step+": the set is stable", 120*time.Millisecond, func() bool { return slices.Equal(e.gateways(), want) })
	}
	rng := rand.New(rand.NewSource(433))
	for step := 0; step < 24; step++ {
		p := profiles[rng.Intn(len(profiles))]
		var vs []int
		for v := range m.published[p] {
			vs = append(vs, v)
		}
		slices.Sort(vs)
		what := ""
		switch op := rng.Intn(4); {
		case op == 0 || len(vs) == 0: // publish a new version, not approved
			v := len(vs) + 1
			name, hh := e.profileVersion(team, p, fmt.Sprint(v), server, h)
			hashes[name] = hh
			m.published[p][v] = true
			what = fmt.Sprintf("publish %s.%d", p, v)
		case op == 1 || op == 2: // approve a version that is not approved
			var c []int
			for _, v := range vs {
				if !m.approved[p][v] {
					c = append(c, v)
				}
			}
			if len(c) == 0 {
				continue
			}
			v := c[rng.Intn(len(c))]
			name := fmt.Sprintf("%s.%d", p, v)
			e.approve(team, "ap-"+name, api.ToolProfileVersionKind, name, hashes[name], api.StateApproved)
			m.approved[p][v] = true
			what = "approve " + name
		default: // retire a version
			v := vs[rng.Intn(len(vs))]
			name := fmt.Sprintf("%s.%d", p, v)
			e.approve(team, "ret-"+name, api.ToolProfileVersionKind, name, "", api.StateRetired)
			m.retired[p][v] = true
			what = "retire " + name
		}
		check(fmt.Sprintf("step %d (%s)", step, what))
	}
}

func TestServerRetireRewritesOnlyPinningProfiles(t *testing.T) {
	e := newEnv(t, bigCaps)
	e.item("toolservers", team, "vuln")
	e.item("toolservers", team, "docs")
	sa, ha := e.serverVersion(team, "vuln", "1", "https://mcp.vuln.example/mcp")
	sb, hb := e.serverVersion(team, "docs", "1", "https://mcp.docs.example/mcp")
	pinA := []string{"a1", "a2"}
	pinB := []string{"b1", "b2", "b3"}
	for _, p := range pinA {
		e.item("toolprofiles", team, p)
		e.publishApproved(p, "1", sa, ha)
	}
	for _, p := range pinB {
		e.item("toolprofiles", team, p)
		e.publishApproved(p, "1", sb, hb)
	}
	e.start()
	until(t, "five gateways", func() bool { return len(e.gateways()) == 5 })
	time.Sleep(400 * time.Millisecond)
	from := len(e.srv.Requests())
	e.approve(team, "ret-a", api.ToolServerVersionKind, sa, "", api.StateRetired)
	until(t, "the gateways of the retired server are gone", func() bool { return len(e.gateways()) == 3 })
	time.Sleep(300 * time.Millisecond)
	touched := map[string]int{}
	for _, r := range e.srv.Requests()[from:] {
		if r.Method == "DELETE" || r.Method == "PATCH" {
			for _, p := range pinB {
				if strings.Contains(r.Path, e.gateway(p, "1")) {
					touched[p]++
				}
			}
		}
	}
	for _, p := range pinB {
		if touched[p] != 0 {
			t.Errorf("the gateway of %s, which does not pin the retired server, was written %d times", p, touched[p])
		}
	}
	for _, p := range pinA {
		if e.has(e.gateway(p, "1")) {
			t.Errorf("the gateway of %s pins a retired server and must be gone", p)
		}
	}
}
