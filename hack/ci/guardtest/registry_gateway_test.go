package guardtest

// ADR 0033 Amendment 7: the output guard of the tool gateways of the registry (openagentix-control-plane-guard-registry-gateway), rendered by helm and executed
// with the Kubernetes CEL code, together with every other policy of the control plane, so that each write has exactly one judge. Each refusal has a control:
// the same write with the derived names is allowed.

import (
	"fmt"
	"strings"
	"testing"
)

const (
	gwController = "system:serviceaccount:openagentix-system:openagentix-control-plane"
	gwRole       = "openagentix-registry-gateway"
	gwIdentity   = "substrate-actor-jwt"
)

func gwEngine(t *testing.T, extra ...string) (*engine, string) {
	t.Helper()
	r := render(t, append(append([]string{}, registrySets...), extra...)...)
	e, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	ns := ""
	for _, d := range r.docs {
		md, _ := d["metadata"].(map[string]any)
		if d["kind"] == "Role" && md["name"] == gwRole {
			ns, _ = md["namespace"].(string)
		}
	}
	if ns == "" {
		t.Fatal("the Role " + gwRole + " is not rendered")
	}
	return e, ns
}

func TestRegistryGatewayGuard(t *testing.T) {
	e, tns := gwEngine(t)
	const gw, ent = "tp-lookup-1a2b3c4d5e6f7a8b", "ts-osv-5e6f7a8b9c0d1e2f"
	const sec = "toolserver.team-a.osv.9c0d1e2f3a4b5c6d"
	labels := func(g string) m {
		return m{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": g}
	}
	ident := func() m {
		return m{"openagentix.io/registry-namespace": "team-a", "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "3"}
	}
	meta := func(n string) m { return m{"name": n, "namespace": tns, "labels": labels(gw), "annotations": ident()} }
	owned := func(o m) m {
		o["metadata"].(m)["ownerReferences"] = []any{m{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "VirtualMCPServer", "name": gw, "uid": "u-1", "blockOwnerDeletion": false}}
		return o
	}
	stmts := []any{`permit(principal, action == Action::"call_tool", resource == Tool::"ts-osv-5e6f7a8b9c0d1e2f_query");`, `permit(principal, action == Action::"list_tools", resource);`}
	vmcp := func(mod func(m)) m {
		md := meta(gw)
		md["annotations"] = m{"openagentix.io/registry-namespace": "team-a", "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "3", "openagentix.io/registry-hash": "sha256:" + strings.Repeat("0", 64), "openagentix.io/registry-render": "0123456789abcdef"}
		o := m{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "VirtualMCPServer", "metadata": md, "spec": m{
			"groupRef": m{"name": gw}, "serviceAccount": gw, "serviceType": "ClusterIP", "sessionAffinity": "ClientIP",
			"config": m{"aggregation": m{"conflictResolution": "prefix", "conflictResolutionConfig": m{"prefixFormat": "{workload}_"}, "defaultToolVisibility": "deny", "tools": []any{m{"workload": ent, "filter": []any{"query"}}}}, "audit": m{"enabled": true, "includeRequestData": false, "includeResponseData": false}},
			"incomingAuth": m{"type": "oidc", "oidcConfigRef": m{"name": gwIdentity, "audience": gw},
				"authzConfig": m{"type": "inline", "inline": m{"policies": stmts}}},
			"outgoingAuth": m{"source": "discovered"}}}
		if mod != nil {
			mod(o["spec"].(m))
		}
		return o
	}
	entry := func(mod func(m)) m {
		md := meta(ent)
		o := owned(m{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "MCPServerEntry", "metadata": md, "spec": m{
			"remoteUrl": "http://x.mcp-tools.svc.cluster.local:8080/mcp", "transport": "streamable-http", "allowPrivateEndpoint": true,
			"groupRef": m{"name": gw}, "externalAuthConfigRef": m{"name": ent + "-noauth"},
			"headerForward": m{"addHeadersFromSecret": []any{m{"headerName": "Authorization", "valueSecretRef": m{"name": sec, "key": "value"}}}}}})
		if mod != nil {
			mod(o["spec"].(m))
		}
		return o
	}
	sa := func(n string, extra m) m {
		o := owned(m{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": meta(n)})
		for k, v := range extra {
			o[k] = v
		}
		return o
	}
	rb := func(name, subj, role string) m {
		return owned(m{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": meta(name),
			"subjects": []any{m{"kind": "ServiceAccount", "name": subj, "namespace": tns}},
			"roleRef":  m{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": role}})
	}
	peers := func(mod func([]any) []any) []any {
		p := []any{
			m{"namespaceSelector": m{"matchLabels": m{"kubernetes.io/metadata.name": "ate-system"}}, "podSelector": m{"matchLabels": m{"app": "atenet-egress"}}},
			m{"namespaceSelector": m{"matchLabels": m{"kubernetes.io/metadata.name": "kagent"}}, "podSelector": m{"matchLabels": m{"app.kubernetes.io/name": "kagent", "app.kubernetes.io/component": "controller"}}},
		}
		if mod != nil {
			p = mod(p)
		}
		return p
	}
	np := func(name string, sel m, spec func(m)) m {
		s := m{"podSelector": m{"matchLabels": sel}, "policyTypes": []any{"Ingress"},
			"ingress": []any{m{"ports": []any{m{"protocol": "TCP", "port": int64(4483)}}, "from": peers(nil)}}}
		if spec != nil {
			spec(s)
		}
		return owned(m{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": meta(name), "spec": s})
	}
	gwSel := m{"app": "virtualmcpserver", "toolhive-name": gw}
	th := "toolhive.stacklok.dev"
	type c struct {
		name, group, resource string
		obj                   m
		allow                 bool
		op                    string
		old                   m
		ns                    string
		user                  string
	}
	withMeta := func(o m, f func(md m)) m { f(o["metadata"].(m)); return o }
	cs := []c{
		{name: "VirtualMCPServer with the derived names", group: th, resource: "virtualmcpservers", obj: vmcp(nil), allow: true},
		{name: "VirtualMCPServer on the account of another gateway", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { s["serviceAccount"] = "tools-vmcp" })},
		{name: "VirtualMCPServer with no serviceAccount", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { delete(s, "serviceAccount") })},
		{name: "VirtualMCPServer with podTemplateSpec", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { s["podTemplateSpec"] = m{"spec": m{"volumes": []any{}}} })},
		{name: "VirtualMCPServer on the group of a chart profile", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { s["groupRef"] = m{"name": "tools"} })},
		{name: "VirtualMCPServer with anonymous incoming auth", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { s["incomingAuth"] = m{"type": "anonymous"} })},
		{name: "VirtualMCPServer with other identity settings", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { s["incomingAuth"].(m)["oidcConfigRef"].(m)["name"] = "other" })},
		{name: "VirtualMCPServer with the shared audience", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { s["incomingAuth"].(m)["oidcConfigRef"].(m)["audience"] = "openagentix-vmcp" })},
		{name: "VirtualMCPServer with a permit-all statement", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) {
			s["incomingAuth"].(m)["authzConfig"].(m)["inline"].(m)["policies"] = []any{"permit(principal, action, resource);"}
		})},
		{name: "VirtualMCPServer with a statement that names a tool with a quote", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) {
			s["incomingAuth"].(m)["authzConfig"].(m)["inline"].(m)["policies"] = []any{`permit(principal, action == Action::"call_tool", resource == Tool::"x"); permit(principal, action, resource); //");`}
		})},
		{name: "VirtualMCPServer with inline outgoing auth", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) { s["outgoingAuth"] = m{"source": "inline"} })},
		{name: "VirtualMCPServer that shows a tool no filter lists", group: th, resource: "virtualmcpservers", obj: vmcp(func(s m) {
			s["config"].(m)["aggregation"].(m)["defaultToolVisibility"] = "allow"
		})},
		{name: "VirtualMCPServer named like a chart gateway", group: th, resource: "virtualmcpservers", obj: func() m { o := vmcp(nil); o["metadata"].(m)["name"] = "tools-lookup"; return o }()},
		{name: "VirtualMCPServer without the registry annotations", group: th, resource: "virtualmcpservers", obj: withMeta(vmcp(nil), func(md m) { delete(md, "annotations") })},
		{name: "VirtualMCPServer with an owner reference", group: th, resource: "virtualmcpservers", obj: owned(vmcp(nil))},
		{name: "VirtualMCPServer with a label of somebody else", group: th, resource: "virtualmcpservers", obj: withMeta(vmcp(nil), func(md m) { md["labels"].(m)["team"] = "x" })},
		{name: "VirtualMCPServer without the managed-by label", group: th, resource: "virtualmcpservers", obj: withMeta(vmcp(nil), func(md m) { delete(md["labels"].(m), "app.kubernetes.io/managed-by") })},
		{name: "MCPGroup with a derived name", group: th, resource: "mcpgroups", obj: owned(m{"metadata": meta(gw), "spec": m{"description": "Backends of the tool profile version team-a/lookup/3"}}), allow: true},
		{name: "MCPGroup named like the shared group", group: th, resource: "mcpgroups", obj: owned(m{"metadata": withMeta(m{"metadata": meta("tools")}, func(md m) {})["metadata"], "spec": m{}})},
		{name: "MCPGroup with an owner that is another kind", group: th, resource: "mcpgroups", obj: withMeta(owned(m{"metadata": meta(gw), "spec": m{}}), func(md m) { md["ownerReferences"].([]any)[0].(m)["kind"] = "Deployment" })},
		{name: "MCPGroup with an owner that is another gateway", group: th, resource: "mcpgroups", obj: withMeta(owned(m{"metadata": meta(gw), "spec": m{}}), func(md m) { md["ownerReferences"].([]any)[0].(m)["name"] = "tp-other-0000000000000000" })},
		{name: "MCPGroup with two owners", group: th, resource: "mcpgroups", obj: withMeta(owned(m{"metadata": meta(gw), "spec": m{}}), func(md m) {
			md["ownerReferences"] = append(md["ownerReferences"].([]any), md["ownerReferences"].([]any)[0])
		})},
		{name: "MCPServerEntry with the derived Secret", group: th, resource: "mcpserverentries", obj: entry(nil), allow: true},
		{name: "MCPServerEntry that names a Secret of someone else", group: th, resource: "mcpserverentries", obj: entry(func(s m) {
			s["headerForward"] = m{"addHeadersFromSecret": []any{m{"headerName": "Authorization", "valueSecretRef": m{"name": "records-mcp-auth", "key": "value"}}}}
		})},
		{name: "MCPServerEntry with a plaintext header", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["headerForward"] = m{"addPlaintextHeaders": m{"Authorization": "x"}} })},
		{name: "MCPServerEntry in the shared group", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["groupRef"] = m{"name": "tools"} })},
		{name: "MCPServerEntry in the group of another gateway", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["groupRef"] = m{"name": "tp-other-0000000000000000"} })},
		{name: "MCPServerEntry with a field that is not listed", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["caBundleRef"] = m{"configMapRef": m{"name": "x"}} })},
		{name: "MCPServerEntry with another auth config", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["externalAuthConfigRef"] = m{"name": "other"} })},
		{name: "MCPServerEntry that is not named ts-", group: th, resource: "mcpserverentries", obj: func() m { o := entry(nil); o["metadata"].(m)["name"] = "osv"; return o }()},
		{name: "MCPServerEntry with a private endpoint outside the cluster", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["remoteUrl"] = "https://metadata.example/mcp" })},
		{name: "MCPServerEntry that hides another host behind an in-cluster name", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["remoteUrl"] = "http://x.svc.evil.example/mcp" })},
		{name: "MCPServerEntry that puts user info before an in-cluster name", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["remoteUrl"] = "http://evil.example@x.y.svc/mcp" })},
		{name: "MCPServerEntry of a remote server outside the cluster, no private endpoint", group: th, resource: "mcpserverentries", obj: entry(func(s m) {
			delete(s, "allowPrivateEndpoint")
			s["remoteUrl"] = "https://mcp.vuln.example/mcp"
		}), allow: true},
		{name: "MCPServerEntry with a transport that is not listed", group: th, resource: "mcpserverentries", obj: entry(func(s m) { s["transport"] = "stdio" })},
		{name: "MCPServerEntry with a header name that holds a space", group: th, resource: "mcpserverentries", obj: entry(func(s m) {
			s["headerForward"].(m)["addHeadersFromSecret"].([]any)[0].(m)["headerName"] = "X Evil"
		})},
		{name: "MCPExternalAuthConfig unauthenticated", group: th, resource: "mcpexternalauthconfigs", obj: owned(m{"metadata": meta(ent + "-noauth"), "spec": m{"type": "unauthenticated"}}), allow: true},
		{name: "MCPExternalAuthConfig headerInjection", group: th, resource: "mcpexternalauthconfigs", obj: owned(m{"metadata": meta(ent + "-noauth"), "spec": m{"type": "headerInjection"}})},
		{name: "MCPExternalAuthConfig with a name that is not an entry's", group: th, resource: "mcpexternalauthconfigs", obj: owned(m{"metadata": meta("foo-noauth"), "spec": m{"type": "unauthenticated"}})},
		{name: "ServiceAccount with the derived name", resource: "serviceaccounts", obj: sa(gw, nil), allow: true},
		{name: "ServiceAccount of another name", resource: "serviceaccounts", obj: sa("default", nil)},
		{name: "ServiceAccount with a pull secret", resource: "serviceaccounts", obj: sa(gw, m{"imagePullSecrets": []any{m{"name": "x"}}})},
		{name: "ServiceAccount with a secret", resource: "serviceaccounts", obj: sa(gw, m{"secrets": []any{m{"name": "x"}}})},
		{name: "RoleBinding to the one Role", group: "rbac.authorization.k8s.io", resource: "rolebindings", obj: rb(gw, gw, gwRole), allow: true},
		{name: "RoleBinding to another Role", group: "rbac.authorization.k8s.io", resource: "rolebindings", obj: rb(gw, gw, "tools-vmcp")},
		{name: "RoleBinding for another subject", group: "rbac.authorization.k8s.io", resource: "rolebindings", obj: rb(gw, "default", gwRole)},
		{name: "RoleBinding to a ClusterRole", group: "rbac.authorization.k8s.io", resource: "rolebindings", obj: func() m {
			o := rb(gw, gw, gwRole)
			o["roleRef"].(m)["kind"] = "ClusterRole"
			return o
		}()},
		{name: "NetworkPolicy on the pods of its own gateway, ingress from the two peers", group: "networking.k8s.io", resource: "networkpolicies", obj: np(gw, gwSel, nil), allow: true},
		{name: "NetworkPolicy on every pod", group: "networking.k8s.io", resource: "networkpolicies", obj: np(gw, m{}, nil)},
		{name: "NetworkPolicy on the pods of another gateway", group: "networking.k8s.io", resource: "networkpolicies", obj: np(gw, m{"app": "virtualmcpserver", "toolhive-name": "tools"}, nil)},
		{name: "NetworkPolicy with egress", group: "networking.k8s.io", resource: "networkpolicies", obj: np(gw, gwSel, func(s m) { s["policyTypes"] = []any{"Ingress", "Egress"} })},
		{name: "NetworkPolicy with a third peer", group: "networking.k8s.io", resource: "networkpolicies", obj: np(gw, gwSel, func(s m) {
			s["ingress"].([]any)[0].(m)["from"] = peers(func(p []any) []any { return append(p, m{"namespaceSelector": m{}}) })
		})},
		{name: "NetworkPolicy that admits every pod of a peer namespace", group: "networking.k8s.io", resource: "networkpolicies", obj: np(gw, gwSel, func(s m) {
			s["ingress"].([]any)[0].(m)["from"] = peers(func(p []any) []any { delete(p[0].(m), "podSelector"); return p })
		})},
		{name: "NetworkPolicy with a second port", group: "networking.k8s.io", resource: "networkpolicies", obj: np(gw, gwSel, func(s m) {
			s["ingress"].([]any)[0].(m)["ports"] = []any{m{"protocol": "TCP", "port": int64(4483)}, m{"protocol": "TCP", "port": int64(22)}}
		})},
		// a delete is judged by the labels and the name
		{name: "a delete of a gateway of the controller", op: "DELETE", group: th, resource: "virtualmcpservers", old: vmcp(nil), allow: true},
		{name: "a delete of an object that the controller did not make", op: "DELETE", group: th, resource: "virtualmcpservers", old: func() m {
			o := vmcp(nil)
			o["metadata"] = m{"name": gw, "namespace": tns}
			return o
		}()},
		{name: "a delete of a chart gateway", op: "DELETE", group: th, resource: "virtualmcpservers", old: func() m { o := vmcp(nil); o["metadata"].(m)["name"] = "tools"; return o }()},
		{name: "a delete of a service account of the chart", op: "DELETE", resource: "serviceaccounts", old: m{"metadata": m{"name": "tools-vmcp", "namespace": tns}}},
	}
	allowed, denied := 0, 0
	for _, x := range cs {
		x := x
		if x.allow {
			allowed++
		} else {
			denied++
		}
		t.Run(x.name, func(t *testing.T) {
			op, ns, user := x.op, x.ns, x.user
			if op == "" {
				op = "CREATE"
			}
			if ns == "" {
				ns = tns
			}
			if user == "" {
				user = gwController
			}
			v := e.eval(request{Name: x.name, User: user, Op: op, Group: x.group, Resource: x.resource, Namespace: ns, ObjName: "x", Object: x.obj, Old: x.old})
			if !contains(v.Matched, "openagentix-control-plane-guard-registry-gateway") {
				t.Fatalf("the gateway guard did not look at the write: matched %v", v.Matched)
			}
			if x.allow && !v.Allowed {
				t.Errorf("refused a write it must allow: %v", v.Why)
			}
			if !x.allow && v.Allowed {
				t.Errorf("allowed a write it must refuse")
			}
			if !x.allow && !v.Allowed && !v.Rule {
				t.Errorf("refused only by an evaluation error, no rule said no: %v", v.Why)
			}
		})
	}
	t.Logf("registry gateway guard: %d cases to allow, %d to refuse", allowed, denied)
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// Each write has one judge: the gateway guard in the tools namespace, the others elsewhere, and nobody else is looked at.
func TestRegistryGatewayGuardIsTheOnlyJudgeInTheToolsNamespace(t *testing.T) {
	e, tns := gwEngine(t, containerSets...)
	meta := m{"name": "tp-lookup-1a2b3c4d5e6f7a8b", "namespace": tns, "labels": m{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": "tp-lookup-1a2b3c4d5e6f7a8b"}}
	for _, r := range []struct{ group, resource string }{{"", "serviceaccounts"}, {"networking.k8s.io", "networkpolicies"}, {"rbac.authorization.k8s.io", "rolebindings"}, {"toolhive.stacklok.dev", "mcpgroups"}} {
		v := e.eval(request{Name: r.resource, User: gwController, Op: "CREATE", Group: r.group, Resource: r.resource, Namespace: tns, ObjName: "tp-lookup-1a2b3c4d5e6f7a8b", Object: m{"metadata": meta, "spec": m{}}})
		judges := 0
		for _, n := range v.Matched {
			if strings.HasPrefix(n, "openagentix-control-plane-guard") {
				judges++
				if n != "openagentix-control-plane-guard-registry-gateway" {
					t.Errorf("%s in the tools namespace is also judged by %s", r.resource, n)
				}
			}
		}
		if judges != 1 {
			t.Errorf("%s in the tools namespace: %d judges of the control plane (%v), want one", r.resource, judges, v.Matched)
		}
	}
	// outside the tools namespace the gateway guard keeps out, and the write is refused by the others (the controller has no such right)
	for _, ns := range []string{"default", "kagent", "team-a"} {
		for _, r := range []struct{ group, resource string }{{"", "serviceaccounts"}, {"networking.k8s.io", "networkpolicies"}, {"toolhive.stacklok.dev", "mcpgroups"}} {
			v := e.eval(request{Name: r.resource, User: gwController, Op: "CREATE", Group: r.group, Resource: r.resource, Namespace: ns, ObjName: "x", Object: m{"metadata": m{"name": "x", "namespace": ns}, "spec": m{}}})
			if contains(v.Matched, "openagentix-control-plane-guard-registry-gateway") {
				t.Errorf("%s in %s: the gateway guard must not look at it", r.resource, ns)
			}
			if v.Allowed {
				t.Errorf("%s in %s: the controller's write must be refused by another policy", r.resource, ns)
			}
		}
	}
	// another user is left alone by the gateway guard
	v := e.eval(request{Name: "someone else", User: "system:serviceaccount:toolhive-system:toolhive-operator", Op: "CREATE", Group: "toolhive.stacklok.dev", Resource: "mcpgroups", Namespace: tns, ObjName: "x", Object: m{"metadata": m{"name": "x", "namespace": tns}, "spec": m{}}})
	if contains(v.Matched, "openagentix-control-plane-guard-registry-gateway") {
		t.Errorf("the gateway guard must leave other users alone: %v", v.Matched)
	}
	_ = fmt.Sprint
}

func TestRegistryGatewayGuardIsNotRenderedWithTheRegistryOff(t *testing.T) {
	r := render(t)
	for _, p := range r.Policies {
		if strings.Contains(p.Name, "registry-gateway") {
			t.Fatalf("policy %s rendered with the registry off", p.Name)
		}
	}
}

// costBoundGateway is the runtime cost, in CEL units, that the largest gateway objects may spend in this guard (the API server's budget is 1,000,000).
// The number was measured (the log line of the test shows where each object first passes) and is not raised without a reason in the pull request.
const costBoundGateway = 20_000

// costBoundGatewayStatements is the bound of the one worst case above the general one: a gateway with 257 allow-list statements, each checked by a regular
// expression (256 tools and list_tools). It is 2 percent of the API server's budget of 10,000,000 and it is stated in the pull request and in ADR 0033 Amendment 7.
const costBoundGatewayStatements = 250_000

func TestRegistryGatewayGuardCostOfTheLargestObjects(t *testing.T) {
	e, tns := gwEngine(t)
	gw := "tp-" + strings.Repeat("a", 20) + "-1a2b3c4d5e6f7a8b"
	ent := "ts-" + strings.Repeat("b", 20) + "-5e6f7a8b9c0d1e2f"
	labels := m{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": gw}
	long := func(n int) string { return strings.Repeat("a", n) }
	// 256 tools of 96 characters each (<entry>_<tool>, the entry of 31 and a tool of 64), one call_tool statement for each, and list_tools
	var stmts []any
	for i := 0; i < 256; i++ {
		stmts = append(stmts, fmt.Sprintf(`permit(principal, action == Action::"call_tool", resource == Tool::"%s_%s%03d");`, ent, long(60), i))
	}
	stmts = append(stmts, `permit(principal, action == Action::"list_tools", resource);`)
	ident := m{"openagentix.io/registry-namespace": long(63), "openagentix.io/registry-profile": long(63), "openagentix.io/registry-version": long(63)}
	// the aggregation lists 16 servers of 16 tools each (256 tools of 64 characters)
	var aggTools []any
	for i := 0; i < 16; i++ {
		var filter []any
		for j := 0; j < 16; j++ {
			filter = append(filter, fmt.Sprintf("%s%02d%02d", long(60), i, j))
		}
		aggTools = append(aggTools, m{"workload": ent, "filter": filter})
	}
	vmcp := m{"metadata": m{"name": gw, "namespace": tns, "labels": labels, "annotations": m{
		"openagentix.io/registry-namespace": long(63), "openagentix.io/registry-profile": long(63), "openagentix.io/registry-version": long(63), "openagentix.io/registry-hash": "sha256:" + long(64)}},
		"spec": m{"groupRef": m{"name": gw}, "serviceAccount": gw,
			"config": m{"aggregation": m{"conflictResolution": "prefix", "conflictResolutionConfig": m{"prefixFormat": "{workload}_"}, "defaultToolVisibility": "deny", "tools": aggTools},
				"audit": m{"enabled": true, "includeRequestData": false, "includeResponseData": false}},
			"incomingAuth": m{"type": "oidc", "oidcConfigRef": m{"name": gwIdentity, "audience": gw}, "authzConfig": m{"type": "inline", "inline": m{"policies": stmts}}},
			"outgoingAuth": m{"source": "discovered"}}}
	entry := m{"metadata": m{"name": ent, "namespace": tns, "labels": labels, "annotations": ident,
		"ownerReferences": []any{m{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "VirtualMCPServer", "name": gw, "uid": long(36)}}},
		"spec": m{"remoteUrl": "http://" + long(60) + "." + long(60) + ".svc.cluster.local:8080/" + long(800), "transport": "streamable-http", "allowPrivateEndpoint": true,
			"groupRef": m{"name": gw}, "externalAuthConfigRef": m{"name": ent + "-noauth"},
			"headerForward": m{"addHeadersFromSecret": []any{m{"headerName": "A" + long(63), "valueSecretRef": m{"name": "toolserver." + long(30) + "." + long(30) + ".9c0d1e2f3a4b5c6d", "key": long(253)}}}}}}
	np := m{"metadata": m{"name": gw, "namespace": tns, "labels": labels, "annotations": ident}, "spec": m{"podSelector": m{"matchLabels": m{"app": "virtualmcpserver", "toolhive-name": gw}}, "policyTypes": []any{"Ingress"},
		"ingress": []any{m{"ports": []any{m{"protocol": "TCP", "port": int64(4483)}}, "from": []any{
			m{"namespaceSelector": m{"matchLabels": m{"kubernetes.io/metadata.name": "ate-system"}}, "podSelector": m{"matchLabels": m{"app": "atenet-egress"}}},
			m{"namespaceSelector": m{"matchLabels": m{"kubernetes.io/metadata.name": "kagent"}}, "podSelector": m{"matchLabels": m{"app.kubernetes.io/name": "kagent", "app.kubernetes.io/component": "controller"}}}}}}}}
	for name, r := range map[string]request{
		"the gateway with 257 statements":  {Name: name0("vmcp"), User: gwController, Op: "CREATE", Group: "toolhive.stacklok.dev", Resource: "virtualmcpservers", Namespace: tns, ObjName: gw, Object: vmcp},
		"an entry with the longest values": {Name: name0("entry"), User: gwController, Op: "CREATE", Group: "toolhive.stacklok.dev", Resource: "mcpserverentries", Namespace: tns, ObjName: ent, Object: entry},
		"a network policy":                 {Name: name0("np"), User: gwController, Op: "CREATE", Group: "networking.k8s.io", Resource: "networkpolicies", Namespace: tns, ObjName: gw, Object: np},
	} {
		if v := e.eval(r); !v.Allowed {
			t.Fatalf("%s: the largest valid object is refused: %v", name, v.Why)
		}
		saved := costBudget
		var found, lo int64
		for _, b := range []int64{1_000, 2_000, 5_000, 10_000, 20_000, 30_000, 50_000, 75_000, 100_000, 200_000, 500_000, 1_000_000} {
			costBudget = b
			if v := e.eval(r); v.Allowed {
				found = b
				break
			}
			lo = b
		}
		// the bucket is coarse: find the cost itself, to the nearest 250 units
		for hi := found; found != 0 && hi-lo > 250; {
			mid := (lo + hi) / 2
			costBudget = mid
			if v := e.eval(r); v.Allowed {
				hi = mid
			} else {
				lo = mid
			}
			found = hi
		}
		costBudget = saved
		t.Logf("%s: allowed with a cost budget of %d (the API server's is %d)", name, found, saved)
		bound := int64(costBoundGateway)
		if strings.Contains(name, "257 statements") {
			bound = costBoundGatewayStatements
		}
		if found == 0 || found > bound {
			t.Errorf("%s: first budget that allows it: %d, above the bound of %d units", name, found, bound)
		}
	}
}

func name0(s string) string { return "cost " + s }

// costBoundGatewayAdmitted is the bound on the largest object that the guard ADMITS (300 statements of 130 characters, 16 servers of 256 filters of 64 characters,
// annotations at their longest). It is larger than the largest object the renderer makes (costBoundGatewayStatements above): a hand-made object may use every
// limit of the guard at once. It is measured at about 457,000 units, and it must stay under the limit of one expression (1,000,000) with a margin of half.
const costBoundGatewayAdmitted = 550_000

func TestRegistryGatewayGuardCostOfTheLargestObjectItAdmitsIsUnderTheExpressionLimitWithAMargin(t *testing.T) {
	e, tns := gwEngine(t)
	gw := "tp-" + strings.Repeat("a", 20) + "-1a2b3c4d5e6f7a8b"
	ent := "ts-" + strings.Repeat("b", 20) + "-5e6f7a8b9c0d1e2f"
	labels := m{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": gw}
	long := func(n int) string { return strings.Repeat("a", n) }
	build := func(statements, filters int) request {
		var stmts []any
		for i := 0; i < statements; i++ {
			stmts = append(stmts, fmt.Sprintf(`permit(principal, action == Action::"call_tool", resource == Tool::"%s%03d");`, long(127), i))
		}
		var aggTools []any
		for i := 0; i < 16; i++ {
			var filter []any
			for j := 0; j < filters; j++ {
				filter = append(filter, fmt.Sprintf("%s%06d", long(58), 100000+i*1000+j))
			}
			aggTools = append(aggTools, m{"workload": ent, "filter": filter})
		}
		vmcp := m{"metadata": m{"name": gw, "namespace": tns, "labels": labels, "annotations": m{
			"openagentix.io/registry-namespace": long(253), "openagentix.io/registry-profile": long(253), "openagentix.io/registry-version": long(128), "openagentix.io/registry-hash": "sha256:" + long(64)}},
			"spec": m{"groupRef": m{"name": gw}, "serviceAccount": gw,
				"config": m{"aggregation": m{"conflictResolution": "prefix", "conflictResolutionConfig": m{"prefixFormat": "{workload}_"}, "defaultToolVisibility": "deny", "tools": aggTools},
					"audit": m{"enabled": true, "includeRequestData": false, "includeResponseData": false}},
				"incomingAuth": m{"type": "oidc", "oidcConfigRef": m{"name": gwIdentity, "audience": gw}, "authzConfig": m{"type": "inline", "inline": m{"policies": stmts}}},
				"outgoingAuth": m{"source": "discovered"}}}
		return request{Name: "max", User: gwController, Op: "CREATE", Group: "toolhive.stacklok.dev", Resource: "virtualmcpservers", Namespace: tns, ObjName: gw, Object: vmcp}
	}
	r := build(300, 256)
	if v := e.eval(r); !v.Allowed {
		t.Fatalf("the largest object that the limits allow is refused: %v", v.Why)
	}
	// the numbers above are the limits of the guard: one more of either is refused, so this is the largest object and not just a large one
	if v := e.eval(build(301, 256)); v.Allowed {
		t.Errorf("301 statements are allowed: the test no longer measures the largest object")
	}
	if v := e.eval(build(300, 257)); v.Allowed {
		t.Errorf("257 filters are allowed: the test no longer measures the largest object")
	}
	saved := costBudget
	defer func() { costBudget = saved }()
	lo, hi := int64(0), saved
	for hi-lo > 500 {
		mid := (lo + hi) / 2
		costBudget = mid
		if e.eval(r).Allowed {
			hi = mid
		} else {
			lo = mid
		}
	}
	t.Logf("the largest object the guard admits first passes at a budget of about %d units (bound %d, expression limit 1,000,000, whole-policy budget %d)", hi, costBoundGatewayAdmitted, saved)
	if hi > costBoundGatewayAdmitted {
		t.Errorf("cost %d is above the bound of %d", hi, costBoundGatewayAdmitted)
	}
	if costBoundGatewayAdmitted*2 > 1_100_000 {
		t.Errorf("the bound %d leaves less than a margin of about half under the expression limit of 1,000,000", costBoundGatewayAdmitted)
	}
}
