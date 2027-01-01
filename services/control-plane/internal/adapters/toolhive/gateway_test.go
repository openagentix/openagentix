package toolhive

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

func gwAdapter() *Adapter {
	cat := &catalog.Catalog{
		Namespaces: catalog.Namespaces{Tools: "mcp-tools"},
		Tools: catalog.ToolSections{Toolhive: &catalog.ToolhiveSettings{RegistryGateways: &catalog.RegistryGateways{
			Role: "openagentix-registry-gateway", IdentityConfig: "substrate-actor-jwt", Port: 4483, PrefixFormat: "{workload}_",
			Peers: []catalog.GatewayPeer{{Namespace: "ate-system", PodLabels: map[string]string{"app": "atenet-egress"}}, {Namespace: "kagent", PodLabels: map[string]string{"app.kubernetes.io/name": "kagent"}}},
		}}},
	}
	return New(cat)
}

func sampleGateway(a *Adapter) registrygw.Gateway {
	name := a.GatewayName("team-a", "lookup", "3")
	sec, _ := registry.CredentialSecretName("team-a", "vulndb", "http://vulndb.team-a.svc.cluster.local:8080/mcp")
	return registrygw.Gateway{Namespace: "team-a", Profile: "lookup", Version: "3", Hash: "sha256:" + strings.Repeat("a", 64), Name: name, Audience: name,
		Servers: []registrygw.GatewayServer{
			{Namespace: "team-a", Item: "vulndb", Object: "vulndb.1.4.0", Hash: "sha256:" + strings.Repeat("b", 64), URL: "http://vulndb.team-a.svc.cluster.local:8080/mcp", Transport: "streamable-http",
				AllowPrivate: true, Credential: &registrygw.GatewayCredential{Header: "Authorization", Key: "value", SecretName: sec}, Tools: []string{"query_vulnerability", "list"}},
			{Namespace: "team-a", Item: "docs", Object: "docs.2", Hash: "sha256:" + strings.Repeat("c", 64), URL: "https://docs.example/mcp", Transport: "sse", Tools: []string{"search"}},
		}}
}

func TestGatewayNamesAreDerivedAndFitTheGuardPatterns(t *testing.T) {
	a := gwAdapter()
	gw := a.GatewayName("team-a", "lookup", "3")
	if !regexp.MustCompile(`^tp-[a-z0-9-]{1,20}-[0-9a-f]{8}$`).MatchString(gw) {
		t.Fatalf("gateway name %q", gw)
	}
	if gw != a.GatewayName("team-a", "lookup", "3") || gw == a.GatewayName("team-b", "lookup", "3") || gw == a.GatewayName("team-a", "lookup", "4") || gw == a.GatewayName("team-a", "lookup2", "3") {
		t.Fatal("the name is a function of namespace, profile and version, and differs when any differs")
	}
	long := a.GatewayName("team-a", "a-very-long-profile-name-that-is-cut-at-twenty", "1")
	if len(long) > 63-len("-hmac-secret") || !regexp.MustCompile(`^tp-[a-z0-9-]{1,20}-[0-9a-f]{8}$`).MatchString(long) || strings.Contains(long, "--") {
		t.Fatalf("a long profile name is cut: %q", long)
	}
	// two profiles that share their first 20 characters still differ, through the hash
	if a.GatewayName("t", "abcdefghijklmnopqrst1", "1") == a.GatewayName("t", "abcdefghijklmnopqrst2", "1") {
		t.Fatal("names cut to 20 characters collide")
	}
	e := EntryName(gw, "team-a", "vulndb", "vulndb.1.4.0")
	if !regexp.MustCompile(`^ts-[a-z0-9-]{1,20}-[0-9a-f]{8}$`).MatchString(e) || e == EntryName("tp-other-00000000", "team-a", "vulndb", "vulndb.1.4.0") {
		t.Fatalf("entry name %q", e)
	}
}

func TestGatewayObjectsAreTheSevenOfAmendment1(t *testing.T) {
	a := gwAdapter()
	g := sampleGateway(a)
	r, err := a.GatewayObjects(g, "")
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]int{}
	all := append([]kube.Manifest{r.Primary}, r.Children...)
	for _, m := range all {
		kinds[m.Resource.Kind]++
		if m.Namespace != "mcp-tools" {
			t.Errorf("%s is in %q, not the tools namespace", m.Resource.Kind, m.Namespace)
		}
		md := kube.Meta(m.Object)
		labels, _ := md["labels"].(map[string]any)
		if labels["app.kubernetes.io/managed-by"] != "openagentix-control-plane" || labels["openagentix.io/registry-gateway"] != g.Name {
			t.Errorf("%s %s: labels %v", m.Resource.Kind, md.String("name"), labels)
		}
		if m.Object["apiVersion"] == nil || m.Object["kind"] != m.Resource.Kind {
			t.Errorf("apiVersion and kind must be set for server-side apply: %v", m.Object)
		}
	}
	// 2 servers: one group, one service account, one role binding, one network policy, one gateway, and two entries with two auth configs
	want := map[string]int{"VirtualMCPServer": 1, "MCPGroup": 1, "MCPServerEntry": 2, "MCPExternalAuthConfig": 2, "ServiceAccount": 1, "RoleBinding": 1, "NetworkPolicy": 1}
	if len(kinds) != len(want) {
		t.Fatalf("kinds %v, want %v", kinds, want)
	}
	for k, n := range want {
		if kinds[k] != n {
			t.Errorf("%s: %d objects, want %d", k, kinds[k], n)
		}
	}
	if r.Primary.Resource.Kind != "VirtualMCPServer" {
		t.Fatal("the primary is the gateway")
	}
	// the gateway
	sp := r.Primary.Object["spec"].(map[string]any)
	if sp["serviceAccount"] != g.Name || sp["groupRef"].(map[string]any)["name"] != g.Name {
		t.Errorf("the gateway runs as its own account on its own group: %v", sp)
	}
	if _, has := sp["podTemplateSpec"]; has {
		t.Error("no podTemplateSpec")
	}
	ia := sp["incomingAuth"].(map[string]any)
	oc := ia["oidcConfigRef"].(map[string]any)
	if ia["type"] != "oidc" || oc["name"] != "substrate-actor-jwt" || oc["audience"] != g.Name {
		t.Errorf("the audience is the gateway name: %v", ia)
	}
	if sp["outgoingAuth"].(map[string]any)["source"] != "discovered" {
		t.Error("outgoing auth discovered")
	}
	ann := kube.Meta(r.Primary.Object)["annotations"].(map[string]any)
	if ann["openagentix.io/registry-namespace"] != "team-a" || ann["openagentix.io/registry-profile"] != "lookup" || ann["openagentix.io/registry-version"] != "3" ||
		ann["openagentix.io/registry-hash"] != g.Hash || ann["openagentix.io/registry-render"] != r.Fingerprint {
		t.Errorf("annotations %v", ann)
	}
	// tool names as an agent sees them, and the allow list that admits exactly them
	e0, e1 := EntryName(g.Name, "team-a", "vulndb", "vulndb.1.4.0"), EntryName(g.Name, "team-a", "docs", "docs.2")
	wantTools := []string{e0 + "_list", e0 + "_query_vulnerability", e1 + "_search"}
	slices.Sort(wantTools)
	if !slices.Equal(r.Tools, wantTools) {
		t.Errorf("tools %v, want %v", r.Tools, wantTools)
	}
	pol := policyStrings(t, ia["authzConfig"].(map[string]any)["inline"].(map[string]any)["policies"])
	if len(pol) != len(wantTools)+1 {
		t.Errorf("one permit per tool and list_tools: %v", pol)
	}
	for _, tn := range wantTools {
		if !slices.Contains(pol, `permit(principal, action == Action::"call_tool", resource == Tool::"`+tn+`");`) {
			t.Errorf("no permit for %s", tn)
		}
	}
	if !slices.Equal(r.Entries, []string{e0, e1}) {
		t.Errorf("entries %v", r.Entries)
	}
	agg := sp["config"].(map[string]any)["aggregation"].(map[string]any)
	if agg["defaultToolVisibility"] != "deny" || agg["conflictResolution"] != "prefix" {
		t.Errorf("aggregation %v", agg)
	}
	// the entries
	for _, m := range r.Children {
		switch m.Resource.Kind {
		case "MCPServerEntry":
			s := m.Object["spec"].(map[string]any)
			n := kube.Meta(m.Object).String("name")
			if s["groupRef"].(map[string]any)["name"] != g.Name || s["externalAuthConfigRef"].(map[string]any)["name"] != n+"-noauth" {
				t.Errorf("entry %s: %v", n, s)
			}
			if n == e0 {
				if s["allowPrivateEndpoint"] != true {
					t.Error("an in-cluster server gets allowPrivateEndpoint")
				}
				h := s["headerForward"].(map[string]any)["addHeadersFromSecret"].([]any)[0].(map[string]any)
				ref := h["valueSecretRef"].(map[string]any)
				if h["headerName"] != "Authorization" || ref["key"] != "value" || !strings.HasPrefix(ref["name"].(string), "toolserver.team-a.vulndb.") {
					t.Errorf("credential: %v", h)
				}
				if _, plain := s["headerForward"].(map[string]any)["addPlaintextHeaders"]; plain {
					t.Error("no plaintext header")
				}
			} else {
				if _, has := s["allowPrivateEndpoint"]; has {
					t.Error("a remote server outside the cluster must not get allowPrivateEndpoint")
				}
				if _, has := s["headerForward"]; has {
					t.Error("no credential declared: no header")
				}
				if s["transport"] != "sse" {
					t.Errorf("transport %v", s["transport"])
				}
			}
		case "MCPExternalAuthConfig":
			if m.Object["spec"].(map[string]any)["type"] != "unauthenticated" {
				t.Error("auth config unauthenticated")
			}
		case "RoleBinding":
			if m.Object["roleRef"].(map[string]any)["name"] != "openagentix-registry-gateway" || m.Object["roleRef"].(map[string]any)["kind"] != "Role" {
				t.Errorf("roleRef %v", m.Object["roleRef"])
			}
			subj := m.Object["subjects"].([]any)
			if len(subj) != 1 || subj[0].(map[string]any)["name"] != g.Name || subj[0].(map[string]any)["namespace"] != "mcp-tools" {
				t.Errorf("subjects %v", subj)
			}
		case "NetworkPolicy":
			s := m.Object["spec"].(map[string]any)
			if !slices.Equal(s["policyTypes"].([]any), []any{"Ingress"}) {
				t.Errorf("ingress only: %v", s["policyTypes"])
			}
			if _, has := s["egress"]; has {
				t.Error("no egress")
			}
			ml := s["podSelector"].(map[string]any)["matchLabels"].(map[string]any)
			if len(ml) != 2 || ml["app"] != "virtualmcpserver" || ml["toolhive-name"] != g.Name {
				t.Errorf("pod selector %v", ml)
			}
			rules := s["ingress"].([]any)
			if len(rules) != 1 || len(rules[0].(map[string]any)["from"].([]any)) != 2 {
				t.Errorf("exactly the two peers: %v", rules)
			}
		}
	}
}

func TestGatewayChildrenAreOwnedByTheGatewayAndTheFingerprintIgnoresTheOwner(t *testing.T) {
	a := gwAdapter()
	g := sampleGateway(a)
	r1, _ := a.GatewayObjects(g, "")
	r2, err := a.GatewayObjects(g, "11111111-2222-4333-8444-555555555555")
	if err != nil {
		t.Fatal(err)
	}
	if r1.Fingerprint != r2.Fingerprint || len(r1.Fingerprint) != 16 {
		t.Fatalf("the render fingerprint does not depend on the owner uid: %q %q", r1.Fingerprint, r2.Fingerprint)
	}
	for _, m := range r2.Children {
		refs, _ := kube.Meta(m.Object)["ownerReferences"].([]any)
		if len(refs) != 1 {
			t.Fatalf("%s: owner refs %v", m.Resource.Kind, refs)
		}
		o := refs[0].(map[string]any)
		if o["kind"] != "VirtualMCPServer" || o["name"] != g.Name || o["uid"] != "11111111-2222-4333-8444-555555555555" || o["apiVersion"] != "toolhive.stacklok.dev/v1beta1" {
			t.Errorf("%s: %v", m.Resource.Kind, o)
		}
	}
	if _, has := kube.Meta(r2.Primary.Object)["ownerReferences"]; has {
		t.Error("the gateway is not owned")
	}
	g.Servers[1].Tools = []string{"search", "more"}
	r3, _ := a.GatewayObjects(g, "")
	if r3.Fingerprint == r1.Fingerprint {
		t.Fatal("a change of the tools changes the fingerprint")
	}
}

func TestGatewayObjectsRefuseWhatTheGuardWouldRefuse(t *testing.T) {
	a := gwAdapter()
	bad := func(mod func(*registrygw.Gateway)) error {
		g := sampleGateway(a)
		mod(&g)
		_, err := a.GatewayObjects(g, "")
		return err
	}
	for name, mod := range map[string]func(*registrygw.Gateway){
		"a tool name with a quote": func(g *registrygw.Gateway) {
			g.Servers[0].Tools = []string{`x"); permit(principal, action, resource); //`}
		},
		"a header with a space":                func(g *registrygw.Gateway) { g.Servers[0].Credential.Header = "X Evil" },
		"a secret name off pattern":            func(g *registrygw.Gateway) { g.Servers[0].Credential.SecretName = "records-mcp-auth" },
		"a gateway name off pattern":           func(g *registrygw.Gateway) { g.Name, g.Audience = "tools-lookup", "tools-lookup" },
		"no servers":                           func(g *registrygw.Gateway) { g.Servers = nil },
		"no tools from a server":               func(g *registrygw.Gateway) { g.Servers[1].Tools = nil },
		"a transport that is unknown":          func(g *registrygw.Gateway) { g.Servers[1].Transport = "grpc" },
		"private endpoint outside the cluster": func(g *registrygw.Gateway) { g.Servers[1].AllowPrivate = true },
		"an audience that is not the gateway":  func(g *registrygw.Gateway) { g.Audience = "other" },
	} {
		if err := bad(mod); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
	// the control: the unchanged gateway renders
	if err := bad(func(*registrygw.Gateway) {}); err != nil {
		t.Fatalf("the control render failed: %v", err)
	}
	// an adapter without the registry settings renders nothing
	if _, err := New(&catalog.Catalog{Namespaces: catalog.Namespaces{Tools: "mcp-tools"}}).GatewayObjects(sampleGateway(a), ""); err == nil {
		t.Error("no registryGateways in the catalog: nothing to render with")
	}
}

func TestGatewayResourcesAreTheSevenKindsAndNeverASecret(t *testing.T) {
	rs := gwAdapter().GatewayResources()
	if len(rs) != 7 || rs[0].Kind != "VirtualMCPServer" {
		t.Fatalf("%v", rs)
	}
	for _, r := range rs {
		if r.Plural == "secrets" || !r.Namespaced {
			t.Errorf("%v", r)
		}
	}
}

func TestGatewayIdentityReadsTheAnnotations(t *testing.T) {
	a := gwAdapter()
	g := sampleGateway(a)
	r, _ := a.GatewayObjects(g, "")
	id, ok := a.GatewayIdentity(r.Primary.Object)
	if !ok || id.Namespace != "team-a" || id.Profile != "lookup" || id.Version != "3" || id.Hash != g.Hash || id.Fingerprint != r.Fingerprint {
		t.Fatalf("%+v %v", id, ok)
	}
	for _, drop := range []string{"openagentix.io/registry-namespace", "openagentix.io/registry-profile", "openagentix.io/registry-version", "openagentix.io/registry-hash"} {
		b, _ := json.Marshal(r.Primary.Object)
		var c kube.Object
		_ = json.Unmarshal(b, &c)
		delete(kube.Meta(c)["annotations"].(map[string]any), drop)
		if _, ok := a.GatewayIdentity(c); ok {
			t.Errorf("without %s the identity is not readable", drop)
		}
	}
	if !strings.Contains(a.GatewaySelector(), "openagentix.io/registry-gateway") {
		t.Errorf("selector %q", a.GatewaySelector())
	}
}

func TestGatewayStateReadsTheGatewaysOwnReport(t *testing.T) {
	a := gwAdapter()
	entries := []string{"ts-a-11111111", "ts-b-22222222"}
	ready := func(r string, backends ...string) kube.Object { return vmcp(r, backends...) }
	cases := []struct {
		name  string
		o     kube.Object
		ready string
		want  map[string]string
	}{
		{"all ready", ready("True", entries[0], "ready", entries[1], "ready"), "True", map[string]string{entries[0]: "true", entries[1]: "true"}},
		{"one backend down", ready("True", entries[0], "ready", entries[1], "unavailable"), "False", map[string]string{entries[0]: "true", entries[1]: "false"}},
		{"a backend is not reported", ready("True", entries[0], "ready"), "False", map[string]string{entries[0]: "true", entries[1]: "false"}},
		{"not ready", ready("False", entries[0], "ready", entries[1], "ready"), "False", map[string]string{entries[0]: "true", entries[1]: "true"}},
		{"no ready condition", ready("", entries[0], "ready", entries[1], "ready"), "Unknown", map[string]string{entries[0]: "unknown", entries[1]: "unknown"}},
		{"a status older than the spec", at(ready("True", entries[0], "ready", entries[1], "ready"), 4, 3), "Unknown", map[string]string{entries[0]: "unknown", entries[1]: "unknown"}},
		{"no generation", at(ready("True", entries[0], "ready", entries[1], "ready"), -1, 3), "Unknown", map[string]string{entries[0]: "unknown", entries[1]: "unknown"}},
		{"not an object", nil, "Unknown", map[string]string{entries[0]: "unknown", entries[1]: "unknown"}},
	}
	for _, c := range cases {
		st := a.GatewayState(c.o, entries)
		if st.Ready != c.ready || !mapEq(st.Backends, c.want) {
			t.Errorf("%s: %+v, want ready %s backends %v", c.name, st, c.ready, c.want)
		}
		if st.Message == "" {
			t.Errorf("%s: no message", c.name)
		}
		if strings.Contains(st.Message, "upstream words") {
			t.Errorf("%s: the upstream's own words must not be copied: %q", c.name, st.Message)
		}
	}
}

func mapEq(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func policyStrings(t *testing.T, v any) []string {
	t.Helper()
	l, ok := v.([]any)
	if !ok {
		t.Fatalf("policies: %T", v)
	}
	var out []string
	for _, x := range l {
		out = append(out, x.(string))
	}
	return out
}
