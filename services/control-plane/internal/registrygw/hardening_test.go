package registrygw_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/toolhive"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

// Hardening after an independent review of ADR 0033 Amendment 7. Each test below reproduces one way the first version broke, and was red before its fix.

var (
	policyKind  = kube.Resource{Group: "networking.k8s.io", Version: "v1", Plural: "networkpolicies", Kind: "NetworkPolicy", Namespaced: true}
	gatewayKind = kube.Resource{Group: "toolhive.stacklok.dev", Version: "v1beta1", Plural: "virtualmcpservers", Kind: "VirtualMCPServer", Namespaced: true}
)

func (e *env) plainClient() *kube.Client {
	return kube.New(e.srv.URL, http.DefaultClient, func() (string, error) { return "", nil })
}

// requestsOn counts the requests of one method whose path ends with the object name, in the tools namespace.
func (e *env) requestsOn(method, name string) int {
	n := 0
	for _, r := range e.srv.Requests() {
		if r.Method == method && strings.Contains(r.Path, "/namespaces/"+tools+"/") && strings.HasSuffix(r.Path, "/"+name) {
			n++
		}
	}
	return n
}

// requestsOnKind is requestsOn for one kind: the name of a gateway is also the name of its children.
func (e *env) requestsOnKind(method, plural, name string) int {
	n := 0
	for _, r := range e.srv.Requests() {
		want := "/namespaces/" + tools + "/" + plural
		if name != "" {
			want += "/" + name
		}
		if r.Method == method && strings.HasSuffix(r.Path, want) {
			n++
		}
	}
	return n
}

// passes asks for n passes over the profile, with a pause between them, and waits for the queue to drain.
func (e *env) passes(n int) {
	for i := 0; i < n; i++ {
		e.rec.Enqueue(team, "lookup")
		time.Sleep(60 * time.Millisecond)
	}
}

// ---- 1. one name for two identities ----

// The hash is forced to one value, so that two profile versions of two teams have one gateway name. The first team's gateway stays as it is (same object,
// same owner, no write), and the second team's profile says why it is not rendered.
func TestTwoIdentitiesWithOneGatewayNameNeverShareTheObject(t *testing.T) {
	e := newEnvWith(t, bigCaps, func(a *toolhive.Adapter) { a.ForceNameHash(func(...string) string { return "0000000000000000" }) })
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the first team's gateway", func() bool { return e.has(gw) })
	e.report(gw, true)
	until(t, "team ready", func() bool { s, _, _ := e.ready("lookup"); return s == "True" })
	e.quiet(300 * time.Millisecond)
	before, _ := e.srv.Get("virtualmcpservers", tools, gw)
	writesBefore := e.requestsOn("PATCH", gw)

	e.item("toolservers", team2, "evil")
	e.item("toolprofiles", team2, "lookup")
	spec := map[string]any{"toolServer": "evil", "version": "1", "publishedBy": "mallory",
		"source": map[string]any{"remote": map[string]any{"url": "https://mcp.docs.example/mcp", "transport": "streamable-http"}},
		"tools":  []any{map[string]any{"name": "q", "effect": "read"}}}
	e.srv.Seed("toolserverversions", map[string]any{"metadata": meta(team2, "evil.1"), "spec": spec})
	e.approve(team2, "ap-evil.1", "ToolServerVersion", "evil.1", hashOf(spec), "Approved")
	pspec := map[string]any{"toolProfile": "lookup", "version": "2", "publishedBy": "mallory", "codeMode": false,
		"servers": []any{map[string]any{"toolServerVersion": map[string]any{"namespace": team2, "name": "evil.1", "hash": hashOf(spec)}, "tools": []any{"q"}}}}
	if e.ad.GatewayName(team2, "lookup", "2") != gw {
		t.Fatalf("the forced hash must give one name")
	}
	e.srv.Seed("toolprofileversions", map[string]any{"metadata": meta(team2, "lookup.2"), "spec": pspec})
	e.approve(team2, "ap-lookup.2", "ToolProfileVersion", "lookup.2", hashOf(pspec), "Approved")

	reason := func() (string, string) {
		c := cond(e.status("toolprofiles", team2, "lookup"), "Ready")
		if c == nil {
			return "", ""
		}
		r, _ := c["reason"].(string)
		m, _ := c["message"].(string)
		return r, m
	}
	until(t, "the second team's profile says the name is taken", func() bool {
		r, m := reason()
		return r == "NotRendered" && strings.Contains(m, "NameCollision")
	})
	stays(t, "the first team's gateway is the same object, owned by the first team, written by nobody", 1500*time.Millisecond, func() bool {
		o, ok := e.srv.Get("virtualmcpservers", tools, gw)
		if !ok {
			return false
		}
		ann := o["metadata"].(map[string]any)["annotations"].(map[string]any)
		return ann["openagentix.io/registry-namespace"] == team && o["metadata"].(map[string]any)["uid"] == before["metadata"].(map[string]any)["uid"] &&
			e.requestsOn("PATCH", gw) == writesBefore && e.requestsOn("DELETE", gw) == 0
	})
	if s, _, _ := e.ready("lookup"); s != "True" {
		t.Errorf("the first team's profile stays ready: %s", s)
	}
	if n := strings.Count(e.log.String(), "gateway_name_collision"); n != 1 {
		t.Errorf("the collision is logged once, not once per pass: %d lines", n)
	}
	for _, c := range e.srv.List("mcpserverentries", tools) {
		if c["spec"].(map[string]any)["remoteUrl"] == "https://mcp.docs.example/mcp" {
			t.Errorf("an entry of the second team was written into the first team's gateway: %v", c["metadata"])
		}
	}
}

// ---- 4. objects the controller did not make ----

// Objects of the chart, and objects that only look like ours, are never written, adopted or deleted, and the list and the watch both ask for the controller's own
// label.
func TestObjectsTheControllerDidNotMakeAreNeverTouched(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	until(t, "the served gateway", func() bool { return e.has(e.gateway("lookup", "1")) })
	ident := map[string]any{"openagentix.io/registry-namespace": team, "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "1", "openagentix.io/registry-hash": "sha256:spoof"}
	ours := map[string]any{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": "x"}
	for name, md := range map[string]map[string]any{
		"tools-lookup":   {"labels": map[string]any{"app.kubernetes.io/name": "openagentix"}},                                                                         // a chart gateway
		"spoof-no-label": {"annotations": ident},                                                                                                                      // the annotations, and no label
		"spoof-wrong":    {"labels": ours, "annotations": ident},                                                                                                      // both, and a name that is not the derived one
		"ours-no-ident":  {"labels": map[string]any{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": "ours-no-ident"}}, // the labels, and no identity
	} {
		md["namespace"], md["name"] = tools, name
		e.srv.Seed("virtualmcpservers", map[string]any{"metadata": md, "spec": map[string]any{}})
	}
	time.Sleep(300 * time.Millisecond)
	e.passes(5)
	for _, name := range []string{"tools-lookup", "spoof-no-label", "spoof-wrong", "ours-no-ident"} {
		if n := e.requestsOn("DELETE", name); n != 0 {
			t.Errorf("%s: %d DELETE requests", name, n)
		}
		if n := e.requestsOn("PATCH", name); n != 0 {
			t.Errorf("%s: %d write requests", name, n)
		}
		if !e.has(name) {
			t.Errorf("%s is gone", name)
		}
	}
	if got := e.gateways(); len(got) != 5 {
		t.Errorf("the controller's own gateway and the four others: %v", got)
	}
	var watches, selected int
	for _, r := range e.srv.Requests() {
		if r.Method == "GET" && strings.Contains(r.Path, "/virtualmcpservers") && strings.Contains(r.Query, "watch=true") {
			watches++
			if strings.Contains(r.Query, "labelSelector=") {
				selected++
			}
		}
	}
	if watches == 0 || watches != selected {
		t.Errorf("every watch of gateways carries the label selector: %d of %d", selected, watches)
	}
}

// ---- 5. a child that was not written, or was deleted ----

type flaky struct {
	*kube.Client
	fail atomic.Int32 // the number of NetworkPolicy writes that fail
}

func (f *flaky) ApplyObject(ctx context.Context, r kube.Resource, ns, name string, obj kube.Object) (kube.Object, error) {
	if r.Plural == "networkpolicies" && f.fail.Add(-1) >= 0 {
		return nil, errors.New("a failure on purpose")
	}
	return f.Client.ApplyObject(ctx, r, ns, name, obj)
}

func sealed(o kube.Object) bool {
	ann, _ := kube.Meta(o)["annotations"].(map[string]any)
	s, _ := ann["openagentix.io/registry-render"].(string)
	return s != ""
}

func TestAFailedChildWriteIsRepairedAndTheGatewayIsSealedOnlyAfterAllChildren(t *testing.T) {
	e := newEnv(t, bigCaps)
	fl := &flaky{Client: e.plainClient()}
	fl.fail.Store(1 << 20) // fails until told otherwise
	e.restart(fl, nil)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the gateway", func() bool { return e.has(gw) })
	until(t, "the other children", func() bool {
		return len(e.srv.List("rolebindings", tools)) == 1 && len(e.srv.List("mcpserverentries", tools)) == 1
	})
	stays(t, "no network policy and no seal while a child cannot be written", 400*time.Millisecond, func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		return len(e.srv.List("networkpolicies", tools)) == 0 && !sealed(o)
	})
	fl.fail.Store(0)
	until(t, "the network policy is written by a later pass", func() bool { return len(e.srv.List("networkpolicies", tools)) == 1 })
	until(t, "the gateway is sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
}

func TestAChildDeletedByHandIsWrittenAgain(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "seven objects", func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		return sealed(o) && len(e.srv.List("networkpolicies", tools)) == 1
	})
	if err := e.cl.Delete(context.Background(), policyKind, tools, gw); err != nil {
		t.Fatal(err)
	}
	until(t, "the network policy is back", func() bool { return len(e.srv.List("networkpolicies", tools)) == 1 })
}

func TestARestartWritesAChildThatIsMissingAndNothingElse(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "seven objects", func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		return sealed(o) && len(e.srv.List("networkpolicies", tools)) == 1
	})
	e.stop()
	if err := e.cl.Delete(context.Background(), policyKind, tools, gw); err != nil {
		t.Fatal(err)
	}
	mark := len(e.srv.Requests())
	e.restart(e.cl, nil)
	e.start()
	until(t, "the network policy is back after the restart", func() bool { return len(e.srv.List("networkpolicies", tools)) == 1 })
	time.Sleep(300 * time.Millisecond)
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method == "PATCH" && strings.Contains(r.Path, "/namespaces/"+tools+"/") && !strings.HasSuffix(r.Path, "/networkpolicies/"+gw) {
			t.Errorf("a write that the restart did not need: %s", r.Path)
		}
	}
}

func TestARestartWithAllSevenObjectsWritesNothing(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "seven objects", func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		return sealed(o) && len(e.srv.List("networkpolicies", tools)) == 1
	})
	e.stop()
	mark := len(e.srv.Requests())
	e.restart(e.cl, nil)
	e.start()
	time.Sleep(800 * time.Millisecond)
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method != "GET" && strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			t.Errorf("a write after a restart that changed nothing: %s %s", r.Method, r.Path)
		}
	}
}

// An in-place update keeps the uid of the gateway and the owner of its children, and seals again.
func TestAnUpdateInPlaceKeepsTheUidAndSealsAgain(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed", func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		return sealed(o) && len(e.srv.List("networkpolicies", tools)) == 1
	})
	first, _ := e.srv.Get("virtualmcpservers", tools, gw)
	firstSeal := first["metadata"].(map[string]any)["annotations"].(map[string]any)["openagentix.io/registry-render"]
	// the catalog changes (a peer is added): the render changes, and the gateway is written again, not made again
	cat := adapterCatalog()
	cat.Tools.Toolhive.RegistryGateways.Peers = append(cat.Tools.Toolhive.RegistryGateways.Peers, cat.Tools.Toolhive.RegistryGateways.Peers[0])
	cat.Tools.Toolhive.RegistryGateways.Peers[1].Namespace = "kagent"
	e.stop()
	e.restart(e.cl, toolhive.New(cat))
	e.start()
	until(t, "the seal changed", func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		s, _ := o["metadata"].(map[string]any)["annotations"].(map[string]any)["openagentix.io/registry-render"]
		return s != nil && s != firstSeal
	})
	second, _ := e.srv.Get("virtualmcpservers", tools, gw)
	if second["metadata"].(map[string]any)["uid"] != first["metadata"].(map[string]any)["uid"] {
		t.Errorf("the gateway was made again: the uid changed")
	}
	np, _ := e.srv.Get("networkpolicies", tools, gw)
	refs, _ := np["metadata"].(map[string]any)["ownerReferences"].([]any)
	if len(refs) != 1 || refs[0].(map[string]any)["uid"] != second["metadata"].(map[string]any)["uid"] {
		t.Errorf("the children are owned by the gateway that is there: %v", refs)
	}
	if ing := np["spec"].(map[string]any)["ingress"].([]any)[0].(map[string]any)["from"].([]any); len(ing) != 2 {
		t.Errorf("the new render reached the children: %d peers", len(ing))
	}
}

// ---- 6. the window after a restart ----

func TestARestartNeverMovesTheServedVersionToAGatewayThatIsNotKnownToBeReady(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 := e.gateway("lookup", "1")
	until(t, "g1", func() bool { return e.has(g1) })
	e.report(g1, true)
	until(t, "version 1 served and ready", func() bool { s, _, _ := e.ready("lookup"); return s == "True" && e.served("lookup") == "1" })
	e.stop()
	e.publishApproved("lookup", "2", server, h)
	e.restart(e.cl, nil)
	e.start()
	g2 := e.gateway("lookup", "2")
	until(t, "the gateway of version 2 is rendered", func() bool { return e.has(g2) })
	stays(t, "version 1 stays served, and its gateway stays, while version 2 is not ready", 1500*time.Millisecond, func() bool {
		return e.served("lookup") == "1" && e.has(g1) && e.requestsOn("DELETE", g1) == 0
	})
	e.report(g2, true)
	until(t, "version 2 is served once its gateway is ready", func() bool { return e.served("lookup") == "2" })
	until(t, "then the gateway of version 1 is removed", func() bool { return !e.has(g1) })
	if e.requestsOn("DELETE", g2) != 0 {
		t.Errorf("the gateway that serves was deleted")
	}
}

var _ = registrygw.Caps{}

// ---- round 2: an object that the controller did not make sits at a derived name, and is not in the labelled cache ----

// The identity check reads the label-selected cache, so an object without the labels is invisible to it. The first write of each of the seven objects is
// therefore a create that fails when the name is taken, never a forced apply. The object stays as it was (no PATCH, PUT or DELETE), and the profile says why.
func TestAnObjectOfAnotherOwnerAtADerivedNameReceivesNoWriteForAnyOfTheSevenKinds(t *testing.T) {
	names := map[string]string{} // plural -> one derived name
	{
		e := newEnv(t, bigCaps)
		server, h := e.scene("lookup")
		e.publishApproved("lookup", "1", server, h)
		e.start()
		gw := e.gateway("lookup", "1")
		until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
		for _, p := range []string{"virtualmcpservers", "mcpgroups", "mcpserverentries", "mcpexternalauthconfigs", "serviceaccounts", "rolebindings", "networkpolicies"} {
			l := e.srv.List(p, tools)
			if len(l) == 0 {
				t.Fatalf("no %s in the first run", p)
			}
			names[p] = kube.Meta(l[0]).String("name")
		}
	}
	for plural, name := range names {
		t.Run(plural, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			e.srv.Seed(plural, map[string]any{"metadata": map[string]any{"namespace": tools, "name": name, "annotations": map[string]any{"x.example.invalid/owner": "CANARY-re461b"}},
				"spec": map[string]any{"theirs": "CANARY-re461b"}})
			server, h := e.scene("lookup")
			e.publishApproved("lookup", "1", server, h)
			e.start()
			until(t, "the profile says why", func() bool {
				c := cond(e.status("toolprofiles", team, "lookup"), "Ready")
				msg, _ := c["message"].(string)
				return c != nil && c["reason"] == "NotRendered" && strings.HasPrefix(msg, "NameCollision")
			})
			time.Sleep(400 * time.Millisecond)
			for _, m := range []string{"PATCH", "PUT", "DELETE"} {
				if n := e.requestsOnKind(m, plural, name); n != 0 {
					t.Errorf("%s of the foreign %s %s: %d requests", m, plural, name, n)
				}
			}
			if n := e.requestsOnKind("POST", plural, ""); n > 40 { // 400 ms at a 20 ms backoff is about 20 tries: a hot loop would be hundreds
				t.Errorf("%d creates over about 0.6 s: a taken name is retried at the backoff only", n)
			}
			o, _ := e.srv.Get(plural, tools, name)
			if lb, _ := o["metadata"].(map[string]any)["labels"].(map[string]any); lb["openagentix.io/registry-gateway"] != nil || o["spec"].(map[string]any)["theirs"] != "CANARY-re461b" {
				t.Errorf("the foreign object was changed: %v", o)
			}
			if e.served("lookup") != "" {
				t.Errorf("a version was served: %q", e.served("lookup"))
			}
		})
	}
}

// ---- round 2: a stale stored servedVersion is only a hint ----

// v2 is served and ready and the gateway of v1 is gone. The stored status says v1 again (a status write was lost before a crash), and the controller restarts. The
// gateway of v1 is not made again, and no status says that v1 is served and ready while it has no gateway.
func TestAStaleStoredServedVersionMakesNoGatewayAndIsNotReportedReady(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 := e.gateway("lookup", "1")
	until(t, "g1", func() bool { return e.has(g1) })
	e.report(g1, true)
	until(t, "v1 served", func() bool { s, _, _ := e.ready("lookup"); return s == "True" && e.served("lookup") == "1" })
	e.publishApproved("lookup", "2", server, h)
	g2 := e.gateway("lookup", "2")
	until(t, "g2", func() bool { return e.has(g2) })
	e.report(g2, true)
	until(t, "v2 served and g1 gone", func() bool { return e.served("lookup") == "2" && !e.has(g1) })
	e.stop()
	e.srv.Modify("toolprofiles", team, "lookup", func(o kubetest.Object) { o["status"].(map[string]any)["servedVersion"] = "1" })
	mark := len(e.srv.Requests())
	e.restart(e.cl, nil)
	e.start()
	var trace []string
	first, end := "", time.Now().Add(1500*time.Millisecond)
	for time.Now().Before(end) {
		s, _, _ := e.ready("lookup")
		cur := e.served("lookup") + "/" + s
		if first == "" {
			first = cur
		} else if cur != first && e.served("lookup") == "1" && s == "True" {
			t.Errorf("version 1 is reported served and ready after the restart, with no gateway: %s", cur)
		}
		if len(trace) == 0 || trace[len(trace)-1] != cur {
			trace = append(trace, cur)
		}
		time.Sleep(5 * time.Millisecond)
	}
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method != "GET" && strings.Contains(r.Path, g1) {
			t.Errorf("a retired version's gateway is written again: %s %s", r.Method, r.Path)
		}
	}
	if e.served("lookup") != "2" {
		t.Errorf("version 2 is served in the end: %q (%v)", e.served("lookup"), trace)
	}
}

// The controller's own gateway is relabelled by hand (one label removed). The watch shows it as deleted, the controller drops it, and the object is then an object
// of someone else at the derived name: nothing is written to it, and the profile says that the name is taken.
func TestARelabelledGatewayIsLeftAloneAndTheNameIsReportedTaken(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
	e.srv.Modify("virtualmcpservers", tools, gw, func(o kubetest.Object) {
		delete(o["metadata"].(map[string]any)["labels"].(map[string]any), "openagentix.io/registry-gateway")
	})
	mark := len(e.srv.Requests())
	until(t, "the profile says the name is taken", func() bool {
		c := cond(e.status("toolprofiles", team, "lookup"), "Ready")
		msg, _ := c["message"].(string)
		return c != nil && strings.HasPrefix(msg, "NameCollision")
	})
	time.Sleep(300 * time.Millisecond)
	for _, r := range e.srv.Requests()[mark:] {
		if (r.Method == "PATCH" || r.Method == "PUT" || r.Method == "DELETE") && strings.HasSuffix(r.Path, "/virtualmcpservers/"+gw) {
			t.Errorf("the relabelled gateway is written: %s %s", r.Method, r.Path)
		}
	}
	o, _ := e.srv.Get("virtualmcpservers", tools, gw)
	if lb := o["metadata"].(map[string]any)["labels"].(map[string]any); lb["openagentix.io/registry-gateway"] != nil {
		t.Errorf("labels were put back: %v", lb)
	}
}

// The served version's gateway is deleted by hand while a newer version is published and never gets ready. The served version is a fact of this process, not a
// stored hint, so its gateway is made again (round 3). The version is not given up for the one that does not work.
func TestTheGatewayOfTheServedVersionIsMadeAgainWhenANewerVersionIsNotReady(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 := e.gateway("lookup", "1")
	until(t, "g1", func() bool { return e.has(g1) })
	e.report(g1, true)
	until(t, "v1 served", func() bool { s, _, _ := e.ready("lookup"); return s == "True" && e.served("lookup") == "1" })
	e.publishApproved("lookup", "2", server, h)
	g2 := e.gateway("lookup", "2")
	until(t, "g2", func() bool { return e.has(g2) })
	e.report(g2, false) // version 2 never works
	time.Sleep(300 * time.Millisecond)
	if err := e.cl.Delete(context.Background(), e.ad.GatewayResources()[0], tools, g1); err != nil {
		t.Fatal(err)
	}
	until(t, "the gateway of the served version is made again", func() bool { return e.has(g1) })
	if e.served("lookup") == "2" {
		t.Errorf("version 2 is served with a gateway that is not ready")
	}
}

// A late watch event of the draft (no seal yet) must not replace the cache entry that the controller's own seal write made. Before the fix the entry went back
// to "no fingerprint" and the next pass wrote the gateway again, for nothing (the flake of TestTwoIdentitiesWithOneGatewayNameNeverShareTheObject).
func TestALateEventOfTheDraftDoesNotUndoTheSeal(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the gateway", func() bool { return e.has(gw) })
	e.report(gw, true)
	until(t, "ready", func() bool { s, _, _ := e.ready("lookup"); return s == "True" })
	e.quiet(300 * time.Millisecond)
	hist := e.srv.History("virtualmcpservers", tools, gw)
	if len(hist) < 2 {
		t.Fatalf("want at least the draft and the sealed version in the history, have %d", len(hist))
	}
	draft := hist[0]
	before := e.requestsOn("PATCH", gw)
	e.rec.DeliverForTest(0, draft)
	stays(t, "no write of the gateway after a late event of the draft", 800*time.Millisecond, func() bool { return e.requestsOn("PATCH", gw) == before })
}
