package guardtest

// ADR 0033 Amendment 10: the link of a registry tool gateway, the RemoteMCPServer the controller writes in the AGENTS namespace for each gateway. Two policies
// judge it, and both are executed here with the Kubernetes CEL code together with every other policy of the control plane:
//   openagentix-control-plane-guard-registry-link   the controller's own write: a closed key allowlist at every level, with pinned values
//   openagentix-registry-gateway-identity           the identity labels and annotations on it are the controller's alone
// Each refusal has a control (the same write with the right values is allowed).

import (
	"fmt"
	"strings"
	"testing"
)

const (
	linkPolicy = "openagentix-control-plane-guard-registry-link"
	linkNS     = "kagent"
	linkPort   = 4483
)

func linkObject(tns string) m {
	return m{"apiVersion": "api.kagent.dev/v1alpha3", "kind": "RemoteMCPServer",
		"metadata": m{"name": cgw, "namespace": linkNS,
			"labels":      m{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": cgw},
			"annotations": m{"openagentix.io/registry-namespace": "team-a", "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "3"}},
		"spec": m{"description": "a tool gateway of the governed registry", "url": fmt.Sprintf("http://vmcp-%s.%s.svc.cluster.local:%d/mcp", cgw, tns, linkPort),
			"protocol": "STREAMABLE_HTTP", "timeout": "60s", "actorJwt": m{"audiences": []any{cgw}, "expirationSeconds": int64(3600)}}}
}

func linkReq(user, op, ns string, obj, old m) request {
	return request{Name: "link", User: user, Op: op, Group: "api.kagent.dev", Resource: "remotemcpservers", Namespace: ns, ObjName: cgw, Object: obj, Old: old}
}

func TestTheGatewayLinkGuardAcceptsTheRightObjectAndRefusesEveryChange(t *testing.T) {
	e, tns := gwEngine(t)
	ok := func() m { return linkObject(tns) }
	if v := e.eval(linkReq(gwController, "CREATE", linkNS, ok(), nil)); !v.Allowed || !contains(v.Matched, linkPolicy) {
		t.Fatalf("the right link: allowed=%v matched=%v why=%v", v.Allowed, v.Matched, v.Why)
	}
	if v := e.eval(linkReq(gwController, "UPDATE", linkNS, ok(), ok())); !v.Allowed || !contains(v.Matched, linkPolicy) {
		t.Fatalf("the right link, an update: allowed=%v why=%v", v.Allowed, v.Why)
	}
	if v := e.eval(linkReq(gwController, "DELETE", linkNS, nil, ok())); !v.Allowed || !contains(v.Matched, linkPolicy) {
		t.Fatalf("the right link, a delete: allowed=%v why=%v", v.Allowed, v.Why)
	}
	// kagent's own finalizer and annotation (its domain) are on the object after the runtime wrote them: the controller's write of it again is allowed
	kg := ok()
	kg["metadata"].(m)["finalizers"] = []any{"kagent.dev/finalizer"}
	kg["metadata"].(m)["annotations"].(m)["kagent.dev/x"] = "y"
	kg["spec"].(m)["terminateOnClose"] = true
	// the runtime keeps the tools it found in the status of the object: an update is judged with it
	kg["status"] = m{"conditions": []any{m{"type": "Accepted", "status": "True"}}, "discoveredTools": []any{m{"name": "x"}}}
	if v := e.eval(linkReq(gwController, "UPDATE", linkNS, kg, kg)); !v.Allowed {
		t.Fatalf("the link with the runtime's own finalizer and annotation: %v", v.Why)
	}
	bad := map[string]func(o m){
		"name not derived": func(o m) {
			o["metadata"].(m)["name"] = "tools-vmcp"
			o["metadata"].(m)["labels"].(m)["openagentix.io/registry-gateway"] = "tools-vmcp"
		},
		"label names another": func(o m) {
			o["metadata"].(m)["labels"].(m)["openagentix.io/registry-gateway"] = "tp-other-0000000000000000"
		},
		"an extra label":      func(o m) { o["metadata"].(m)["labels"].(m)["team"] = "x" },
		"an extra annotation": func(o m) { o["metadata"].(m)["annotations"].(m)["x"] = "y" },
		"an owner reference": func(o m) {
			o["metadata"].(m)["ownerReferences"] = []any{m{"apiVersion": "v1", "kind": "X", "name": "x", "uid": "u"}}
		},
		"a finalizer":         func(o m) { o["metadata"].(m)["finalizers"] = []any{"x"} },
		"url to another host": func(o m) { o["spec"].(m)["url"] = "http://evil.example.invalid/mcp" },
		"url to another gateway": func(o m) {
			o["spec"].(m)["url"] = fmt.Sprintf("http://vmcp-tp-other-0000000000000000.%s.svc.cluster.local:%d/mcp", tns, linkPort)
		},
		"url in another namespace": func(o m) {
			o["spec"].(m)["url"] = fmt.Sprintf("http://vmcp-%s.kube-system.svc.cluster.local:%d/mcp", cgw, linkPort)
		},
		"url with another port": func(o m) { o["spec"].(m)["url"] = fmt.Sprintf("http://vmcp-%s.%s.svc.cluster.local:9/mcp", cgw, tns) },
		"another protocol":      func(o m) { o["spec"].(m)["protocol"] = "SSE" },
		"another timeout":       func(o m) { o["spec"].(m)["timeout"] = "1h" },
		"two audiences":         func(o m) { o["spec"].(m)["actorJwt"].(m)["audiences"] = []any{cgw, "openagentix-vmcp"} },
		"the shared audience":   func(o m) { o["spec"].(m)["actorJwt"].(m)["audiences"] = []any{"openagentix-vmcp"} },
		"another lifetime":      func(o m) { o["spec"].(m)["actorJwt"].(m)["expirationSeconds"] = int64(86400) },
		"headers": func(o m) {
			o["spec"].(m)["headersFrom"] = []any{m{"name": "Authorization", "valueFrom": m{"type": "Secret", "name": "x", "key": "y"}}}
		},
		"allowedNamespaces":      func(o m) { o["spec"].(m)["allowedNamespaces"] = m{"from": "All"} },
		"terminateOnClose false": func(o m) { o["spec"].(m)["terminateOnClose"] = false },
		"no spec url":            func(o m) { delete(o["spec"].(m), "url") },
		"no actorJwt":            func(o m) { delete(o["spec"].(m), "actorJwt") },
		"a status on a create":   func(o m) { o["status"] = m{"x": 1} },
		"an extra top key":       func(o m) { o["x"] = m{"x": 1} },
	}
	for name, f := range bad {
		name, f := name, f
		t.Run(name, func(t *testing.T) {
			o := ok()
			f(o)
			v := e.eval(linkReq(gwController, "CREATE", linkNS, o, nil))
			if v.Allowed || !v.Rule || !contains(v.Matched, linkPolicy) {
				t.Errorf("allowed=%v rule=%v matched=%v why=%v, want refused by the link policy", v.Allowed, v.Rule, v.Matched, v.Why)
			}
		})
	}
}

// One extra key at every map of a valid link is refused, generated by walking the object (a new nesting level cannot be forgotten).
func TestTheGatewayLinkGuardIsClosedAtEveryLevel(t *testing.T) {
	e, tns := gwEngine(t)
	var paths [][]string
	var walk func(v any, p []string)
	walk = func(v any, p []string) {
		if mm, isMap := v.(m); isMap {
			paths = append(paths, append([]string{}, p...))
			for k, c := range mm {
				walk(c, append(p, k))
			}
		}
	}
	walk(linkObject(tns), nil)
	if len(paths) < 6 {
		t.Fatalf("%d maps", len(paths))
	}
	for _, p := range paths {
		o := linkObject(tns)
		cur := o
		for _, k := range p {
			cur = cur[k].(m)
		}
		cur["unlistedKey"] = "x"
		v := e.eval(linkReq(gwController, "CREATE", linkNS, o, nil))
		if v.Allowed {
			t.Errorf("an extra key at /%s is allowed", strings.Join(p, "/"))
		}
	}
}

func TestTheGatewayLinkGuardJudgesOnlyTheControllerInTheAgentsNamespace(t *testing.T) {
	e, tns := gwEngine(t)
	// another account is not judged by this policy (the controller's guards are for the controller), and a link in another namespace is not its business
	if v := e.eval(linkReq("system:serviceaccount:team-a:builder", "CREATE", linkNS, linkObject(tns), nil)); contains(v.Matched, linkPolicy) {
		t.Errorf("another account is judged by the link policy")
	}
	if v := e.eval(linkReq(gwController, "CREATE", "default", linkObject(tns), nil)); v.Allowed || contains(v.Matched, linkPolicy) {
		t.Errorf("a link in another namespace: allowed=%v matched=%v, want refused by the other guard", v.Allowed, v.Matched)
	}
	// a RemoteMCPServer without the controller's labels is not released to the link policy: guard-other still refuses it
	o := linkObject(tns)
	o["metadata"].(m)["labels"] = m{"team": "x"}
	if v := e.eval(linkReq(gwController, "CREATE", linkNS, o, nil)); v.Allowed || contains(v.Matched, linkPolicy) {
		t.Errorf("an unlabelled RemoteMCPServer: allowed=%v matched=%v", v.Allowed, v.Matched)
	}
	// a same-named resource of another group is never released
	for _, g := range []string{"example.invalid", "kagent.dev", "toolhive.stacklok.dev"} {
		r := linkReq(gwController, "CREATE", linkNS, linkObject(tns), nil)
		r.Group = g
		if v := e.eval(r); v.Allowed || contains(v.Matched, linkPolicy) {
			t.Errorf("remotemcpservers of group %q: allowed=%v matched=%v", g, v.Allowed, v.Matched)
		}
	}
	// a subresource is not released either
	r := linkReq(gwController, "UPDATE", linkNS, linkObject(tns), linkObject(tns))
	r.Sub = "status"
	if v := e.eval(r); v.Allowed {
		t.Errorf("remotemcpservers/status by the controller is allowed")
	}
}

func TestTheIdentityOfAGatewayLinkBelongsToTheController(t *testing.T) {
	e, tns := gwEngine(t)
	builder := "system:serviceaccount:team-a:builder"
	own := linkObject(tns)
	plain := linkObject(tns)
	plain["metadata"].(m)["labels"] = m{"team": "x"}
	plain["metadata"].(m)["annotations"] = m{"x": "y"}
	refusedBy := func(what string, v verdict) {
		t.Helper()
		if !contains(v.Matched, gwIdentityPolicy) || v.Allowed || !v.Rule {
			t.Errorf("%s: matched=%v allowed=%v rule=%v", what, v.Matched, v.Allowed, v.Rule)
		}
	}
	refusedBy("a create that copies the identity", e.eval(linkReq(builder, "CREATE", linkNS, own, nil)))
	if v := e.eval(linkReq(builder, "CREATE", linkNS, plain, nil)); !v.Allowed || !contains(v.Matched, gwIdentityPolicy) {
		t.Errorf("control: a plain RemoteMCPServer: allowed=%v matched=%v why=%v", v.Allowed, v.Matched, v.Why)
	}
	next := linkObject(tns)
	next["metadata"].(m)["annotations"].(m)["openagentix.io/registry-version"] = "4"
	refusedBy("an update that changes the version annotation", e.eval(linkReq(builder, "UPDATE", linkNS, next, own)))
	refusedBy("an update that adds the identity to an object of somebody else", e.eval(linkReq(builder, "UPDATE", linkNS, own, plain)))
	// the same identity in another namespace is not the policy's business
	if v := e.eval(linkReq(builder, "CREATE", "default", own, nil)); contains(v.Matched, gwIdentityPolicy) {
		t.Errorf("the identity policy looked at a write in default")
	}
	// the tools namespace keeps its seven kinds and a RemoteMCPServer there is not a link
	if v := e.eval(linkReq(builder, "CREATE", tns, own, nil)); contains(v.Matched, gwIdentityPolicy) {
		t.Errorf("the identity policy looked at a RemoteMCPServer in the tools namespace")
	}
}

// costBoundLink is the runtime cost, in CEL units, that the link policy may spend on the largest link it admits. Measured: the log line shows it.
const costBoundLink = 2_000

// The largest link the policy admits: the longest profile name in the annotations (253 characters), the longest version (128), the longest derived name.
// Each of those limits is also tested on both sides: a value just inside is allowed, a value just outside is refused.
func TestTheGatewayLinkGuardLimitsAndCost(t *testing.T) {
	e, tns := gwEngine(t)
	gw := "tp-" + strings.Repeat("a", 20) + "-" + strings.Repeat("f", 16)
	mk := func(prof, ver string) m {
		o := linkObject(tns)
		md := o["metadata"].(m)
		md["name"] = gw
		md["labels"].(m)["openagentix.io/registry-gateway"] = gw
		md["annotations"].(m)["openagentix.io/registry-profile"] = prof
		md["annotations"].(m)["openagentix.io/registry-version"] = ver
		sp := o["spec"].(m)
		sp["url"] = fmt.Sprintf("http://vmcp-%s.%s.svc.cluster.local:%d/mcp", gw, tns, linkPort)
		sp["actorJwt"].(m)["audiences"] = []any{gw}
		return o
	}
	req := func(o m) request {
		r := linkReq(gwController, "CREATE", linkNS, o, nil)
		r.ObjName = gw
		return r
	}
	for _, c := range []struct {
		name      string
		prof, ver string
		allow     bool
	}{
		{"profile at 253", strings.Repeat("a", 253), "3", true},
		{"profile at 254", strings.Repeat("a", 254), "3", false},
		{"version at 128", "lookup", strings.Repeat("1", 128), true},
		{"version at 129", "lookup", strings.Repeat("1", 129), false},
		{"empty version", "lookup", "", false},
		{"profile with an upper case letter", "Lookup", "3", false},
	} {
		if v := e.eval(req(mk(c.prof, c.ver))); v.Allowed != c.allow || !contains(v.Matched, linkPolicy) {
			t.Errorf("%s: allowed=%v want %v matched=%v why=%v", c.name, v.Allowed, c.allow, v.Matched, v.Why)
		}
	}
	for _, op := range []string{"CREATE", "UPDATE"} {
		o := mk(strings.Repeat("a", 253), strings.Repeat("1", 128))
		r := req(o)
		r.Op = op
		if op == "UPDATE" {
			r.Old = deepCopyM(o)
		}
		saved := costBudget
		lo, hi := int64(0), int64(1_000_000)
		for lo < hi {
			mid := (lo + hi) / 2
			costBudget = mid
			if e.eval(r).Allowed {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		costBudget = saved
		t.Logf("link policy, %s of the largest link it admits: allowed with a cost budget of %d (the API server's is %d)", op, lo, saved)
		if lo > costBoundLink || lo == 0 {
			t.Errorf("%s: cost %d, bound %d", op, lo, costBoundLink)
		}
	}
}

// An AgentTemplate may point its tools at the link of a gateway (ADR 0033 Amendment 10) only with the registry on, and only at the derived name, with the tool
// names of the gateway's entries (ts-<server>-<16 hex>_<tool>), in one tool entry.
func TestTheAgentTemplateMayUseAGatewayLinkOnlyWithTheRegistryOn(t *testing.T) {
	H := fromGolden(t, "golden-assistant.json", "assistant", "helper", "gateway-claude-haiku")
	tool := "ts-osv-5e6f7a8b9c0d1e2f_query"
	mk := func(server string, tools ...any) m {
		tp := find(H, "AgentTemplate")
		put(tp, "spec/tools", []any{m{"mcp": m{"server": m{"kind": "RemoteMCPServer", "name": server}, "tools": tools}}})
		return tp
	}
	judge := func(e *engine, o m) verdict {
		return e.eval(request{Name: "tpl", User: gwController, Op: "CREATE", Group: "api.kagent.dev", Resource: "agenttemplates", Namespace: linkNS, ObjName: o["metadata"].(m)["name"].(string), Object: o})
	}
	e, _ := gwEngine(t)
	if v := judge(e, mk(cgw, tool)); !v.Allowed {
		t.Fatalf("registry on, the right template: %v", v.Why)
	}
	for name, o := range map[string]m{
		"a server that is not a gateway link":   mk("tools-vmcp", tool),
		"a gateway link with a plain tool name": mk(cgw, "query"),
		"a gateway link with a bad tool name":   mk(cgw, "ts-osv-ZZ_query"),
		"a link name with a short hash":         mk("tp-lookup-1a2b", tool),
		"a link name with no hash":              mk("tp-lookup", tool),
	} {
		if v := judge(e, o); v.Allowed {
			t.Errorf("registry on, %s: allowed", name)
		}
	}
	tp := mk(cgw, tool)
	tp["spec"].(m)["tools"] = append(tp["spec"].(m)["tools"].([]any), m{"mcp": m{"server": m{"kind": "RemoteMCPServer", "name": cgw}, "tools": []any{tool}}})
	if v := judge(e, tp); v.Allowed {
		t.Errorf("registry on, two tool entries: allowed")
	}
	// registry off: the same template is refused
	r := render(t)
	off, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	if v := judge(off, mk(cgw, tool)); v.Allowed {
		t.Errorf("registry off: a gateway link in an AgentTemplate is allowed")
	}
}

// Every size or length comparison of the link policy is named here, with the test that holds its two sides (ADR 0033 Amendment 10). A new comparison changes the
// count and turns this test red until it is named, like the gateway guard's limits file. The link holds no limit that a team sets: every value is pinned to the
// gateway it belongs to, and the lengths below are the ones of the identity annotations, which the gateway guard and the CRD schemas bound first.
var linkLimits = map[string]string{
	"{1,20}":        "the profile part of a derived name: cut by the renderer (the name pattern is the gateway guard's)",
	"{16}":          "the 16 hex of a derived name, made by the renderer",
	"size() <= 253": "the namespace and profile annotations (TestTheGatewayLinkGuardLimitsAndCost: 253 accepted, 254 refused)",
	"{1,128}":       "the version annotation (TestTheGatewayLinkGuardLimitsAndCost: 128 accepted, 129 refused, empty refused)",
	"size() == 2":   "structure: the two labels",
	"{1,200}":       "the part of a runtime finalizer or annotation name: it is the runtime's own, not a team field",
}

func TestTheLinkPolicyHoldsNoLimitThatIsNotNamed(t *testing.T) {
	r := render(t, registrySets...)
	var all string
	for _, p := range r.Policies {
		if p.Name != linkPolicy {
			continue
		}
		for _, v := range p.Spec.Validations {
			all += v.Expression + "\n"
		}
	}
	if all == "" {
		t.Fatal("the link policy was not found")
	}
	found := limitToken.FindAllString(all, -1)
	for _, tok := range found {
		if _, ok := linkLimits[tok]; !ok {
			t.Errorf("the link policy enforces %q and no test names it", tok)
		}
	}
	if len(found) != 7 {
		t.Errorf("the link policy holds %d size or length comparisons, the table names 7: %v", len(found), found)
	}
}

// An update by the controller may not move a link to another profile version: the registry namespace, profile and version annotations are as they were.
// Each value is valid on its own (a create with it is allowed), so only the rule about updates refuses it.
func TestTheGatewayLinkGuardRefusesAnUpdateThatChangesTheIdentity(t *testing.T) {
	e, tns := gwEngine(t)
	for name, f := range map[string]func(o m){
		"another version":   func(o m) { o["metadata"].(m)["annotations"].(m)["openagentix.io/registry-version"] = "4" },
		"another profile":   func(o m) { o["metadata"].(m)["annotations"].(m)["openagentix.io/registry-profile"] = "docs" },
		"another namespace": func(o m) { o["metadata"].(m)["annotations"].(m)["openagentix.io/registry-namespace"] = "team-b" },
	} {
		name, f := name, f
		t.Run(name, func(t *testing.T) {
			next := linkObject(tns)
			f(next)
			if v := e.eval(linkReq(gwController, "CREATE", linkNS, next, nil)); !v.Allowed {
				t.Fatalf("control: a create with this value is allowed: %v", v.Why)
			}
			v := e.eval(linkReq(gwController, "UPDATE", linkNS, next, linkObject(tns)))
			if v.Allowed || !v.Rule || !contains(v.Matched, linkPolicy) {
				t.Fatalf("allowed=%v rule=%v matched=%v why=%v, want refused by the link policy", v.Allowed, v.Rule, v.Matched, v.Why)
			}
		})
	}
}
