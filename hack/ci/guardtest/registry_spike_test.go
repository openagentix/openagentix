package guardtest

// Spike of issue #431 (ADR 0033, section 6): the output guard for the tool gateway objects that the controller of registry slice 1 would write in the tools
// namespace, hack/ci/registry-spike/guard.yaml, executed with the Kubernetes CEL code. Each refusal has a control: the same write with the derived names is allowed.

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	v1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const spikeController = "system:serviceaccount:mcp-tools:spike-registry-controller"

func loadSpikeGuard(t *testing.T) *engine {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(), "hack/ci/registry-spike/guard.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var pols []v1.ValidatingAdmissionPolicy
	dec := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(b), 4096)
	for {
		var d map[string]any
		if err := dec.Decode(&d); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			t.Fatal(err)
		}
		if d["kind"] != "ValidatingAdmissionPolicy" {
			continue
		}
		j, _ := json.Marshal(d)
		var p v1.ValidatingAdmissionPolicy
		if err := json.Unmarshal(j, &p); err != nil {
			t.Fatal(err)
		}
		pols = append(pols, p)
	}
	if len(pols) != 1 {
		t.Fatalf("want one policy, got %d", len(pols))
	}
	e, err := newEngine(pols)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestRegistrySpikeGuard(t *testing.T) {
	e := loadSpikeGuard(t)
	const gw, ent = "tp-lookup-1a2b3c4d", "ts-osv-5e6f7a8b"
	const sec = "toolserver.team-a.osv.9c0d1e2f"
	meta := func(n string) m { return m{"name": n, "namespace": "mcp-tools"} }
	vmcp := func(mod func(m)) m {
		o := m{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "VirtualMCPServer", "metadata": meta(gw), "spec": m{
			"groupRef": m{"name": gw}, "serviceAccount": gw, "serviceType": "ClusterIP", "sessionAffinity": "ClientIP",
			"config":       m{"aggregation": m{"conflictResolution": "prefix"}},
			"incomingAuth": m{"type": "oidc", "oidcConfigRef": m{"name": "spike-registry-sa", "audience": "a"}},
			"outgoingAuth": m{"source": "discovered"}}}
		if mod != nil {
			mod(o["spec"].(m))
		}
		return o
	}
	entry := func(mod func(m)) m {
		o := m{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "MCPServerEntry", "metadata": meta(ent), "spec": m{
			"remoteUrl": "http://x.mcp-tools.svc.cluster.local:8080/mcp", "transport": "streamable-http", "allowPrivateEndpoint": true,
			"groupRef": m{"name": gw}, "externalAuthConfigRef": m{"name": ent + "-noauth"},
			"headerForward": m{"addHeadersFromSecret": []any{m{"headerName": "Authorization", "valueSecretRef": m{"name": sec, "key": "value"}}}}}}
		if mod != nil {
			mod(o["spec"].(m))
		}
		return o
	}
	sa := func(n string, extra m) m {
		o := m{"apiVersion": "v1", "kind": "ServiceAccount", "metadata": meta(n)}
		for k, v := range extra {
			o[k] = v
		}
		return o
	}
	rb := func(name, subj, role string) m {
		return m{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding", "metadata": meta(name),
			"subjects": []any{m{"kind": "ServiceAccount", "name": subj, "namespace": "mcp-tools"}},
			"roleRef":  m{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": role}}
	}
	np := func(name string, labels m, types []any) m {
		return m{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy", "metadata": meta(name),
			"spec": m{"podSelector": m{"matchLabels": labels}, "policyTypes": types}}
	}
	gwLabels := m{"app": "virtualmcpserver", "toolhive-name": gw}
	th := "toolhive.stacklok.dev"
	type c struct {
		name     string
		group    string
		resource string
		obj      m
		allow    bool
		user     string
	}
	cs := []c{
		{"VirtualMCPServer with the derived names", th, "virtualmcpservers", vmcp(nil), true, spikeController},
		{"VirtualMCPServer on the account of another gateway", th, "virtualmcpservers", vmcp(func(s m) { s["serviceAccount"] = "tools-vmcp" }), false, spikeController},
		{"VirtualMCPServer with no serviceAccount (the operator would make its own Role that reads Secrets)", th, "virtualmcpservers", vmcp(func(s m) { delete(s, "serviceAccount") }), false, spikeController},
		{"VirtualMCPServer with podTemplateSpec", th, "virtualmcpservers", vmcp(func(s m) { s["podTemplateSpec"] = m{"spec": m{"volumes": []any{}}} }), false, spikeController},
		{"VirtualMCPServer on the group of a chart profile", th, "virtualmcpservers", vmcp(func(s m) { s["groupRef"] = m{"name": "tools"} }), false, spikeController},
		{"VirtualMCPServer with anonymous incoming auth", th, "virtualmcpservers", vmcp(func(s m) { s["incomingAuth"] = m{"type": "anonymous"} }), false, spikeController},
		{"VirtualMCPServer with inline outgoing auth", th, "virtualmcpservers", vmcp(func(s m) { s["outgoingAuth"] = m{"source": "inline"} }), false, spikeController},
		{"VirtualMCPServer named like a chart gateway", th, "virtualmcpservers", func() m { o := vmcp(nil); o["metadata"] = meta("tools-lookup"); return o }(), false, spikeController},
		{"MCPGroup with a derived name", th, "mcpgroups", m{"metadata": meta(gw), "spec": m{}}, true, spikeController},
		{"MCPGroup named like the shared group", th, "mcpgroups", m{"metadata": meta("tools"), "spec": m{}}, false, spikeController},
		{"MCPServerEntry with the derived Secret", th, "mcpserverentries", entry(nil), true, spikeController},
		{"MCPServerEntry that names a Secret of someone else", th, "mcpserverentries", entry(func(s m) {
			s["headerForward"] = m{"addHeadersFromSecret": []any{m{"headerName": "Authorization", "valueSecretRef": m{"name": "records-mcp-auth", "key": "value"}}}}
		}), false, spikeController},
		{"MCPServerEntry with a plaintext header", th, "mcpserverentries", entry(func(s m) { s["headerForward"] = m{"addPlaintextHeaders": m{"Authorization": "x"}} }), false, spikeController},
		{"MCPServerEntry in the shared group", th, "mcpserverentries", entry(func(s m) { s["groupRef"] = m{"name": "tools"} }), false, spikeController},
		{"MCPServerEntry with a field that is not listed (caBundleRef)", th, "mcpserverentries", entry(func(s m) { s["caBundleRef"] = m{"configMapRef": m{"name": "x"}} }), false, spikeController},
		{"MCPServerEntry with another auth config", th, "mcpserverentries", entry(func(s m) { s["externalAuthConfigRef"] = m{"name": "other"} }), false, spikeController},
		{"MCPServerEntry that is not named ts-", th, "mcpserverentries", func() m { o := entry(nil); o["metadata"] = meta("osv"); return o }(), false, spikeController},
		{"MCPExternalAuthConfig unauthenticated", th, "mcpexternalauthconfigs", m{"metadata": meta(ent + "-noauth"), "spec": m{"type": "unauthenticated"}}, true, spikeController},
		{"MCPExternalAuthConfig headerInjection", th, "mcpexternalauthconfigs", m{"metadata": meta(ent + "-noauth"), "spec": m{"type": "headerInjection"}}, false, spikeController},
		{"ServiceAccount with the derived name", "", "serviceaccounts", sa(gw, nil), true, spikeController},
		{"ServiceAccount of another name", "", "serviceaccounts", sa("default", nil), false, spikeController},
		{"ServiceAccount with a pull secret", "", "serviceaccounts", sa(gw, m{"imagePullSecrets": []any{m{"name": "x"}}}), false, spikeController},
		{"RoleBinding to the one Role", "rbac.authorization.k8s.io", "rolebindings", rb(gw, gw, "spike-registry-gateway"), true, spikeController},
		{"RoleBinding to another Role", "rbac.authorization.k8s.io", "rolebindings", rb(gw, gw, "tools-vmcp"), false, spikeController},
		{"RoleBinding for another subject", "rbac.authorization.k8s.io", "rolebindings", rb(gw, "default", "spike-registry-gateway"), false, spikeController},
		{"RoleBinding to a ClusterRole", "rbac.authorization.k8s.io", "rolebindings", func() m {
			o := rb(gw, gw, "spike-registry-gateway")
			o["roleRef"].(m)["kind"] = "ClusterRole"
			return o
		}(), false, spikeController},
		{"NetworkPolicy on the pods of its own gateway, ingress", "networking.k8s.io", "networkpolicies", np(gw, gwLabels, []any{"Ingress"}), true, spikeController},
		{"NetworkPolicy on every pod", "networking.k8s.io", "networkpolicies", np(gw, m{}, []any{"Ingress"}), false, spikeController},
		{"NetworkPolicy on the pods of another gateway", "networking.k8s.io", "networkpolicies", np(gw, m{"app": "virtualmcpserver", "toolhive-name": "tools"}, []any{"Ingress"}), false, spikeController},
		{"NetworkPolicy with egress", "networking.k8s.io", "networkpolicies", np(gw, gwLabels, []any{"Ingress", "Egress"}), false, spikeController},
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
			v := e.eval(request{Name: x.name, User: x.user, Op: "CREATE", Group: x.group, Resource: x.resource, Namespace: "mcp-tools", ObjName: "x", Object: x.obj})
			if len(v.Matched) == 0 {
				t.Fatalf("no policy looked at the write")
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
	t.Logf("spike guard: %d cases to allow, %d to refuse", allowed, denied)
	// a write by anyone else (the operator, a person) is outside this policy
	v := e.eval(request{Name: "other user", User: "system:serviceaccount:toolhive-system:toolhive-operator", Op: "CREATE", Group: th, Resource: "virtualmcpservers", Namespace: "mcp-tools", ObjName: gw, Object: vmcp(func(s m) { s["serviceAccount"] = "tools-vmcp" })})
	if len(v.Matched) != 0 || !v.Allowed {
		t.Errorf("the policy must leave other users alone: matched %v allowed %v", v.Matched, v.Allowed)
	}
}
