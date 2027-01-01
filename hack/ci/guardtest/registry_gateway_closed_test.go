package guardtest

// Hardening after review (ADR 0033 Amendment 7): the gateway guard is closed at every depth, pins the values that could do harm, refuses to change the identity of
// an object, and the other guards step aside for exact resources that carry the controller's labels and for nothing else.

import (
	"fmt"
	"sort"
	"strings"
	"testing"
)

const (
	cgw  = "tp-lookup-1a2b3c4d5e6f7a8b"
	cent = "ts-osv-5e6f7a8b9c0d1e2f"
	csec = "toolserver.team-a.osv.9c0d1e2f3a4b5c6d"
)

// gwSet is one valid gateway: the seven objects, keyed by the plural of their kind.
func gwSet(tns string) map[string]m {
	labels := func() m {
		return m{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": cgw}
	}
	ident := func() m {
		return m{"openagentix.io/registry-namespace": "team-a", "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "3"}
	}
	meta := func(n string) m { return m{"name": n, "namespace": tns, "labels": labels(), "annotations": ident()} }
	owner := func() []any {
		return []any{m{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "VirtualMCPServer", "name": cgw, "uid": "u-1", "blockOwnerDeletion": false}}
	}
	ownedMeta := func(n string) m { md := meta(n); md["ownerReferences"] = owner(); return md }
	pmd := meta(cgw)
	pmd["annotations"] = m{"openagentix.io/registry-namespace": "team-a", "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "3", "openagentix.io/registry-hash": "sha256:0000000000000000000000000000000000000000000000000000000000000000", "openagentix.io/registry-render": "0123456789abcdef"}
	th := "toolhive.stacklok.dev/v1beta1"
	return map[string]m{
		"virtualmcpservers": {"apiVersion": th, "kind": "VirtualMCPServer", "metadata": pmd, "spec": m{
			"groupRef": m{"name": cgw}, "serviceAccount": cgw, "serviceType": "ClusterIP", "sessionAffinity": "ClientIP",
			"config": m{"aggregation": m{"conflictResolution": "prefix", "conflictResolutionConfig": m{"prefixFormat": "{workload}_"}, "defaultToolVisibility": "deny",
				"tools": []any{m{"workload": cent, "filter": []any{"query", "list"}}}},
				"audit": m{"enabled": true, "includeRequestData": false, "includeResponseData": false}},
			"incomingAuth": m{"type": "oidc", "oidcConfigRef": m{"name": gwIdentity, "audience": cgw},
				"authzConfig": m{"type": "inline", "inline": m{"policies": []any{`permit(principal, action == Action::"call_tool", resource == Tool::"ts-osv-5e6f7a8b9c0d1e2f_query");`, `permit(principal, action == Action::"list_tools", resource);`}}}},
			"outgoingAuth": m{"source": "discovered"}}},
		"mcpgroups": {"apiVersion": th, "kind": "MCPGroup", "metadata": ownedMeta(cgw), "spec": m{"description": "Backends of the tool profile version team-a/lookup/3"}},
		"mcpserverentries": {"apiVersion": th, "kind": "MCPServerEntry", "metadata": ownedMeta(cent), "spec": m{
			"remoteUrl": "http://x.mcp-tools.svc.cluster.local:8080/mcp", "transport": "streamable-http", "allowPrivateEndpoint": true,
			"groupRef": m{"name": cgw}, "externalAuthConfigRef": m{"name": cent + "-noauth"},
			"headerForward": m{"addHeadersFromSecret": []any{m{"headerName": "Authorization", "valueSecretRef": m{"name": csec, "key": "value"}}}}}},
		"mcpexternalauthconfigs": {"apiVersion": th, "kind": "MCPExternalAuthConfig", "metadata": ownedMeta(cent + "-noauth"), "spec": m{"type": "unauthenticated"}},
		"serviceaccounts":        {"apiVersion": "v1", "kind": "ServiceAccount", "metadata": ownedMeta(cgw)},
		"rolebindings": {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": ownedMeta(cgw),
			"subjects": []any{m{"kind": "ServiceAccount", "name": cgw, "namespace": tns}}, "roleRef": m{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": gwRole}},
		"networkpolicies": {"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": ownedMeta(cgw), "spec": m{
			"podSelector": m{"matchLabels": m{"app": "virtualmcpserver", "toolhive-name": cgw}}, "policyTypes": []any{"Ingress"},
			"ingress": []any{m{"ports": []any{m{"protocol": "TCP", "port": int64(4483)}}, "from": []any{
				m{"namespaceSelector": m{"matchLabels": m{"kubernetes.io/metadata.name": "ate-system"}}, "podSelector": m{"matchLabels": m{"app": "atenet-egress"}}},
				m{"namespaceSelector": m{"matchLabels": m{"kubernetes.io/metadata.name": "kagent"}}, "podSelector": m{"matchLabels": m{"app.kubernetes.io/name": "kagent", "app.kubernetes.io/component": "controller"}}}}}}}},
	}
}

func groupOf(resource string) string {
	switch resource {
	case "serviceaccounts":
		return ""
	case "rolebindings":
		return "rbac.authorization.k8s.io"
	case "networkpolicies":
		return "networking.k8s.io"
	}
	return "toolhive.stacklok.dev"
}

func judge(e *engine, tns, resource, op string, obj, old m) verdict {
	name := ""
	if md, ok := obj["metadata"].(m); ok {
		name, _ = md["name"].(string)
	}
	return e.eval(request{Name: resource, User: gwController, Op: op, Group: groupOf(resource), Resource: resource, Namespace: tns, ObjName: name, Object: obj, Old: old})
}

func TestTheValidGatewaySetIsAllowedOnCreateAndUpdate(t *testing.T) {
	e, tns := gwEngine(t)
	for res, o := range gwSet(tns) {
		if v := judge(e, tns, res, "CREATE", o, nil); !v.Allowed || !contains(v.Matched, "openagentix-control-plane-guard-registry-gateway") {
			t.Errorf("%s CREATE: allowed=%v matched=%v %v", res, v.Allowed, v.Matched, v.Why)
		}
		if v := judge(e, tns, res, "UPDATE", o, gwSet(tns)[res]); !v.Allowed {
			t.Errorf("%s UPDATE: %v", res, v.Why)
		}
	}
}

// Every case is refused by a rule of the gateway guard, each has the control above, and none is allowed by the first version of the guard.
func TestRegistryGatewayGuardIsClosedBelowTheTopLevel(t *testing.T) {
	e, tns := gwEngine(t)
	at := func(o m, path ...string) m {
		cur := o
		for _, p := range path {
			cur = cur[p].(m)
		}
		return cur
	}
	type c struct {
		name, res string
		mod       func(o m)
	}
	cs := []c{
		{"config.audit copies request and response data", "virtualmcpservers", func(o m) {
			at(o, "spec", "config")["audit"] = m{"enabled": true, "includeRequestData": true, "includeResponseData": true}
		}},
		{"config.audit copies only the response data", "virtualmcpservers", func(o m) { at(o, "spec", "config", "audit")["includeResponseData"] = true }},
		{"config.compositeTools", "virtualmcpservers", func(o m) { at(o, "spec", "config")["compositeTools"] = []any{m{"name": "x"}} }},
		{"config.codeMode", "virtualmcpservers", func(o m) { at(o, "spec", "config")["codeMode"] = m{"enabled": true} }},
		{"config.incomingAuth anonymous (a duplicate of the real one)", "virtualmcpservers", func(o m) { at(o, "spec", "config")["incomingAuth"] = m{"type": "anonymous"} }},
		{"config.aggregation with a key that is not listed", "virtualmcpservers", func(o m) { at(o, "spec", "config", "aggregation")["excludeAllTools"] = false }},
		{"config.aggregation.conflictResolution that is not prefix", "virtualmcpservers", func(o m) { at(o, "spec", "config", "aggregation")["conflictResolution"] = "priority" }},
		{"config.aggregation.tools item with a key that is not listed", "virtualmcpservers", func(o m) {
			o["spec"].(m)["config"].(m)["aggregation"].(m)["tools"].([]any)[0].(m)["overrides"] = m{}
		}},
		{"config.aggregation.tools filter with a name that is not plain", "virtualmcpservers", func(o m) {
			o["spec"].(m)["config"].(m)["aggregation"].(m)["tools"].([]any)[0].(m)["filter"] = []any{"a b"}
		}},
		{"outgoingAuth.backends to a chart auth config", "virtualmcpservers", func(o m) {
			at(o, "spec")["outgoingAuth"] = m{"source": "discovered", "backends": m{cent: m{"type": "externalAuthConfigRef", "externalAuthConfigRef": m{"name": "records-token-exchange"}}}}
		}},
		{"outgoingAuth.default to a chart auth config", "virtualmcpservers", func(o m) {
			at(o, "spec")["outgoingAuth"] = m{"source": "discovered", "default": m{"type": "externalAuthConfigRef", "externalAuthConfigRef": m{"name": "records-token-exchange"}}}
		}},
		{"serviceType LoadBalancer", "virtualmcpservers", func(o m) { at(o, "spec")["serviceType"] = "LoadBalancer" }},
		{"serviceType NodePort", "virtualmcpservers", func(o m) { at(o, "spec")["serviceType"] = "NodePort" }},
		{"telemetryConfigRef", "virtualmcpservers", func(o m) { at(o, "spec")["telemetryConfigRef"] = m{"name": "someone-elses-exporter"} }},
		{"incomingAuth.oidcConfigRef with another key", "virtualmcpservers", func(o m) { at(o, "spec", "incomingAuth", "oidcConfigRef")["resourceUrl"] = "https://x.example.invalid" }},
		{"incomingAuth.authzConfig with a configMap", "virtualmcpservers", func(o m) { at(o, "spec", "incomingAuth", "authzConfig")["configMap"] = m{"name": "permit-all"} }},
		{"incomingAuth.authzConfig.inline with another key", "virtualmcpservers", func(o m) { at(o, "spec", "incomingAuth", "authzConfig", "inline")["entities"] = []any{} }},
		{"groupRef with a namespace", "virtualmcpservers", func(o m) { at(o, "spec", "groupRef")["namespace"] = "elsewhere" }},
		{"entry groupRef with a namespace", "mcpserverentries", func(o m) { at(o, "spec", "groupRef")["namespace"] = "elsewhere" }},
		{"entry externalAuthConfigRef with a namespace", "mcpserverentries", func(o m) { at(o, "spec", "externalAuthConfigRef")["namespace"] = "elsewhere" }},
		{"entry with a finalizer of somebody else", "mcpserverentries", func(o m) { at(o, "metadata")["finalizers"] = []any{"example.invalid/hold"} }},
		{"service account with a finalizer", "serviceaccounts", func(o m) { at(o, "metadata")["finalizers"] = []any{"toolhive.stacklok.dev/x"} }},
		{"entry annotated with the identity of another team and a key that is not listed", "mcpserverentries", func(o m) {
			at(o, "metadata", "annotations")["example.invalid/note"] = "x"
		}},
		{"entry without the identity annotations", "mcpserverentries", func(o m) { delete(at(o, "metadata"), "annotations") }},
		{"entry with an annotation that is the render seal", "mcpserverentries", func(o m) { at(o, "metadata", "annotations")["openagentix.io/registry-render"] = "0123456789abcdef" }},
		{"gateway with a render seal that is not 16 hex", "virtualmcpservers", func(o m) { at(o, "metadata", "annotations")["openagentix.io/registry-render"] = "seal" }},
		{"service account with a field of its own", "serviceaccounts", func(o m) { o["automountServiceAccountToken"] = true }},
		{"role binding with a subject key that is not listed", "rolebindings", func(o m) { o["subjects"].([]any)[0].(m)["extra"] = "x" }},
		{"role binding with a roleRef key that is not listed", "rolebindings", func(o m) { at(o, "roleRef")["extra"] = "x" }},
		{"a top-level key that is not listed", "mcpgroups", func(o m) { o["data"] = m{} }},
	}
	for _, x := range cs {
		t.Run(x.name, func(t *testing.T) {
			o := gwSet(tns)[x.res]
			x.mod(o)
			v := judge(e, tns, x.res, "CREATE", o, nil)
			if !contains(v.Matched, "openagentix-control-plane-guard-registry-gateway") {
				t.Fatalf("the gateway guard did not look at it: %v", v.Matched)
			}
			if v.Allowed {
				t.Errorf("allowed")
			} else if !v.Rule {
				t.Errorf("refused only by an evaluation error: %v", v.Why)
			}
		})
	}
	// the finalizer of the upstream itself is allowed on its own kinds: the operator adds it, and the controller's next write must not be refused
	o := gwSet(tns)["mcpserverentries"]
	o["metadata"].(m)["finalizers"] = []any{"mcpserverentry.toolhive.stacklok.dev/finalizer"}
	o["metadata"].(m)["annotations"].(m)["toolhive.stacklok.dev/observed"] = "x"
	if v := judge(e, tns, "mcpserverentries", "UPDATE", o, gwSet(tns)["mcpserverentries"]); !v.Allowed {
		t.Errorf("the upstream's own finalizer and annotation are allowed: %v", v.Why)
	}
}

// walkMaps calls f with the path of every map of o (the object itself included), and of every map in a list.
func walkMaps(o any, path []any, f func(path []any)) {
	switch x := o.(type) {
	case m:
		f(path)
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walkMaps(x[k], append(append([]any{}, path...), k), f)
		}
	case []any:
		for i, v := range x {
			walkMaps(v, append(append([]any{}, path...), i), f)
		}
	}
}

func at(o any, path []any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			o = o.(m)[k]
		case int:
			o = o.([]any)[k]
		}
	}
	return o
}

// The generated check: a key that is not listed is refused at every map of every object of a valid gateway, so a level that is added later cannot be left open.
func TestEveryMapOfAValidGatewayRefusesAKeyThatIsNotListed(t *testing.T) {
	e, tns := gwEngine(t)
	n := 0
	for res, valid := range gwSet(tns) {
		var paths [][]any
		walkMaps(valid, nil, func(p []any) { paths = append(paths, p) })
		for _, p := range paths {
			o := gwSet(tns)[res]
			at(o, p).(m)["unlistedKeyForTest"] = "x"
			name := fmt.Sprintf("%s at %v", res, p)
			v := judge(e, tns, res, "CREATE", o, nil)
			n++
			if v.Allowed {
				t.Errorf("%s: a key that is not listed was allowed", name)
			} else if !v.Rule {
				t.Errorf("%s: refused only by an evaluation error: %v", name, v.Why)
			}
		}
	}
	if n < 50 {
		t.Errorf("the walk reached only %d maps: it must reach every level", n)
	}
	t.Logf("a key that is not listed was refused at %d maps", n)
}

// An update may not change the identity of an object or take an object that does not carry the labels already.
func TestAnUpdateCannotChangeTheIdentityOrAdoptAnObject(t *testing.T) {
	e, tns := gwEngine(t)
	for res := range gwSet(tns) {
		res := res
		t.Run(res, func(t *testing.T) {
			old := gwSet(tns)[res]
			for _, mod := range []struct {
				name string
				f    func(o m)
			}{
				{"another registry namespace", func(o m) { o["metadata"].(m)["annotations"].(m)["openagentix.io/registry-namespace"] = "team-b" }},
				{"another registry profile", func(o m) { o["metadata"].(m)["annotations"].(m)["openagentix.io/registry-profile"] = "other" }},
				{"another registry version", func(o m) { o["metadata"].(m)["annotations"].(m)["openagentix.io/registry-version"] = "4" }},
				{"another gateway label", func(o m) {
					o["metadata"].(m)["labels"].(m)["openagentix.io/registry-gateway"] = "tp-lookup-ffffffffffffffff"
				}},
			} {
				o := gwSet(tns)[res]
				mod.f(o)
				if v := judge(e, tns, res, "UPDATE", o, old); v.Allowed {
					t.Errorf("%s: allowed", mod.name)
				}
			}
			// an object of somebody else (no labels, no annotations) that the controller's apply would take over
			foreign := m{"apiVersion": old["apiVersion"], "kind": old["kind"], "metadata": m{"name": old["metadata"].(m)["name"], "namespace": tns}}
			if v := judge(e, tns, res, "UPDATE", gwSet(tns)[res], foreign); v.Allowed {
				t.Errorf("an object that does not carry the labels was taken over")
			}
		})
	}
}

// The other guards step aside for the exact resource, the tools namespace and the controller's labels, and for nothing else.
func TestTheStepAsideIsForExactResourcesWithTheLabelsAndNothingElse(t *testing.T) {
	e, tns := gwEngine(t, containerSets...)
	for _, r := range []struct{ group, res, sub string }{{"", "serviceaccounts", "token"}, {"toolhive.stacklok.dev", "virtualmcpservers", "status"}, {"toolhive.stacklok.dev", "mcpgroups", "status"}, {"networking.k8s.io", "networkpolicies", "status"}} {
		for _, op := range []string{"CREATE", "UPDATE"} {
			o := m{"metadata": m{"name": cgw, "namespace": tns, "labels": m{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": cgw}}}
			v := e.eval(request{Name: "sub", User: gwController, Op: op, Group: r.group, Resource: r.res, Sub: r.sub, Namespace: tns, ObjName: cgw, Object: o, Old: o})
			if v.Allowed && len(v.Matched) == 0 {
				t.Errorf("%s/%s %s by the controller in the tools namespace: no policy judged it", r.res, r.sub, op)
			}
			if contains(v.Matched, "openagentix-control-plane-guard-registry-gateway") {
				t.Errorf("%s/%s %s: the gateway guard judges the exact kinds only", r.res, r.sub, op)
			}
		}
	}
	// the exact kinds without the labels: judged by the gateway guard and by the others, and refused by both
	for res := range gwSet(tns) {
		o := gwSet(tns)[res]
		delete(o["metadata"].(m), "labels")
		v := judge(e, tns, res, "CREATE", o, nil)
		if v.Allowed {
			t.Errorf("%s without the labels was allowed", res)
		}
		others := false
		for _, n := range v.Matched {
			if n == "openagentix-control-plane-guard-other" || strings.HasPrefix(n, "openagentix-control-plane-guard-workload") {
				others = true
			}
		}
		if !others {
			t.Errorf("%s without the labels: only %v looked at it", res, v.Matched)
		}
	}
	// a delete of an object that carries the labels is judged by the gateway guard alone; without them by the others too
	o := gwSet(tns)["virtualmcpservers"]
	if v := judge(e, tns, "virtualmcpservers", "DELETE", nil, o); !v.Allowed || contains(v.Matched, "openagentix-control-plane-guard-other") {
		t.Errorf("a delete of the controller's own gateway: allowed=%v matched=%v", v.Allowed, v.Matched)
	}
	delete(o["metadata"].(m), "labels")
	if v := judge(e, tns, "virtualmcpservers", "DELETE", nil, o); v.Allowed {
		t.Errorf("a delete of a gateway without the labels was allowed")
	}
}

// The upstream CRD may default a field that the renderer does not write. What the API server adds before admission is judged like what the controller sends, so
// a default that is harmless must be allowed and pinned, and a value that is not the default is refused.
func TestAHarmlessUpstreamDefaultIsAllowedAndOnlyThatValue(t *testing.T) {
	e, tns := gwEngine(t)
	with := func(v any) m {
		o := gwSet(tns)["virtualmcpservers"]
		o["spec"].(m)["incomingAuth"].(m)["authzConfig"].(m)["inline"].(m)["entitiesJson"] = v
		return o
	}
	if v := judge(e, tns, "virtualmcpservers", "CREATE", with("[]"), nil); !v.Allowed {
		t.Errorf("entitiesJson [] is the default: %v", v.Why)
	}
	if v := judge(e, tns, "virtualmcpservers", "CREATE", with(`[{"uid":{"type":"User","id":"x"}}]`), nil); v.Allowed {
		t.Errorf("entitiesJson with entities is refused")
	}
}

// The CRD of the upstream (v0.67.1, read from its source) defaults three fields of the audit block when the block is there: detectApplicationErrors true,
// maxDataSize 1024 and maxDelegationDepth 10. The API server adds them before admission. The first live run of the closed guard was refused for exactly this.
func TestTheDefaultsTheUpstreamCRDAddsToTheAuditBlockAreAllowedAndNoOtherValue(t *testing.T) {
	e, tns := gwEngine(t)
	with := func(k string, v any) m {
		o := gwSet(tns)["virtualmcpservers"]
		o["spec"].(m)["config"].(m)["audit"].(m)[k] = v
		return o
	}
	all := gwSet(tns)["virtualmcpservers"]
	a := all["spec"].(m)["config"].(m)["audit"].(m)
	a["detectApplicationErrors"], a["maxDataSize"], a["maxDelegationDepth"] = true, int64(1024), int64(10)
	if v := judge(e, tns, "virtualmcpservers", "CREATE", all, nil); !v.Allowed {
		t.Errorf("the three defaults together: %v", v.Why)
	}
	for _, c := range []struct {
		k string
		v any
	}{{"maxDataSize", int64(10485760)}, {"maxDelegationDepth", int64(1000)}, {"detectApplicationErrors", "yes"}, {"logFile", "/etc/x"}, {"component", "x"}, {"eventTypes", []any{"x"}}} {
		if v := judge(e, tns, "virtualmcpservers", "CREATE", with(c.k, c.v), nil); v.Allowed {
			t.Errorf("audit.%s=%v is refused", c.k, c.v)
		}
	}
}

// Round 3 (ADR 0033 Amendment 7, point 10): the controller reads every name before it writes, and writes by server-side apply. A name that was taken between
// the read and the write is closed by this rule: an apply over an object that does not carry the identity of the version is an UPDATE that the guard refuses.
// For each of the seven kinds, the controller's apply over an existing object of somebody else is refused, whatever that object carries.
func TestAnApplyOverAnObjectThatIsNotTheControllersIsRefusedForEachOfTheSevenKinds(t *testing.T) {
	e, tns := gwEngine(t)
	for res := range gwSet(tns) {
		res := res
		t.Run(res, func(t *testing.T) {
			obj := gwSet(tns)[res]
			name := obj["metadata"].(m)["name"]
			bare := func() m {
				return m{"apiVersion": obj["apiVersion"], "kind": obj["kind"], "metadata": m{"name": name, "namespace": tns}}
			}
			for what, old := range map[string]m{
				"an object with no labels and no annotations": bare(),
				"an object with the managed-by label only": func() m {
					o := bare()
					o["metadata"].(m)["labels"] = m{"app.kubernetes.io/managed-by": "openagentix-control-plane"}
					return o
				}(),
				"an object with the labels and no identity annotations": func() m {
					o := bare()
					o["metadata"].(m)["labels"] = gwSet(tns)[res]["metadata"].(m)["labels"]
					return o
				}(),
				"an object of another profile version": func() m {
					o := gwSet(tns)[res]
					o["metadata"].(m)["annotations"].(m)["openagentix.io/registry-version"] = "9"
					return o
				}(),
			} {
				if v := judge(e, tns, res, "UPDATE", gwSet(tns)[res], old); v.Allowed {
					t.Errorf("an apply over %s was allowed", what)
				}
			}
			// the control: the same apply over the controller's own object is allowed
			if v := judge(e, tns, res, "UPDATE", gwSet(tns)[res], gwSet(tns)[res]); !v.Allowed {
				t.Errorf("control: an apply over the controller's own object was refused: %v", v.Why)
			}
		})
	}
}
