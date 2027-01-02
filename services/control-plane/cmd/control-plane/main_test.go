package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
)

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

func getenv(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func baseEnv() map[string]string {
	return map[string]string{
		"CONTROL_PLANE_CATALOG_FILE": "../../testdata/catalog.json",
		"CONTROL_PLANE_POLICY_FILE":  "../../testdata/policy.json",
		"CONTROL_PLANE_HEALTH_ADDR":  "127.0.0.1:0",
		"CONTROL_PLANE_RESYNC":       "1s",
	}
}

func TestRunServesHealthReconcilesAndStopsOnCancel(t *testing.T) {
	srv := kubetest.New()
	defer srv.Close()
	srv.Seed("configmaps", kubetest.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": kubetest.Object{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}})
	srv.Seed("agentdefinitions", kubetest.Object{"apiVersion": "openagentix.io/v1alpha1", "kind": "AgentDefinition",
		"metadata": kubetest.Object{"name": "researcher", "namespace": "kagent", "creationTimestamp": "2026-11-25T10:00:00Z"},
		"spec":     kubetest.Object{"model": "claude-haiku", "instructions": "Be brief.", "toolProfile": "lookup", "tools": []any{"osv_query_vulnerability"}}})
	logs := &lockedBuf{}
	addr := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, getenv(baseEnv()), deps{
			Log:      slog.New(slog.NewJSONHandler(logs, nil)),
			Kube:     kube.New(srv.URL, srv.Client(), func() (string, error) { return "t", nil }),
			OnListen: func(a string) { addr <- a },
		})
	}()
	base := "http://" + <-addr
	if code := get(t, base+"/healthz"); code != 200 {
		t.Fatalf("healthz %d", code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for get(t, base+"/readyz") != 200 {
		if time.Now().After(deadline) {
			t.Fatal("never ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// the definition was reconciled with the real adapters: the five kagent objects and the gateway entry
	for _, n := range [][2]string{{"modelconfigs", "gateway-researcher"}, {"harnesses", "researcher-harness"}, {"agenttemplates", "researcher-template"}, {"agents", "researcher"}} {
		if _, ok := srv.Get(n[0], "kagent", n[1]); !ok {
			t.Fatalf("%s/%s missing", n[0], n[1])
		}
	}
	cm, _ := srv.Get("configmaps", "agentgateway-system", "llm-api-keys-control-plane")
	if e, _ := cm["data"].(map[string]any)["kagent.researcher"].(string); !strings.HasPrefix(e, `{"keyHash":"sha256:`) {
		t.Fatalf("gateway entry %v", cm["data"])
	}
	// the registry is off (the policy has no registry block): no request names a registry kind, so no watch was started
	for _, r := range srv.Requests() {
		for _, p := range []string{"toolservers", "toolserverversions", "toolprofiles", "toolprofileversions", "registryapprovals"} {
			if strings.Contains(r.Path, p) {
				t.Fatalf("the registry is off but the controller asked for %s: %s %s", p, r.Method, r.Path)
			}
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && err != context.Canceled {
			t.Fatalf("run returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not shut down")
	}
	for _, line := range strings.Split(strings.TrimSpace(logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) != nil {
			t.Fatalf("log line not JSON: %q", line)
		}
	}
	if strings.Contains(logs.String(), "vk-") {
		t.Fatal("a key-shaped value is in the log")
	}
}

// With a registry block in the policy the controller watches the registry kinds, is not ready before the platform namespace is in sync, and writes a status.
func TestRunWithTheRegistryOnWatchesAndWritesStatus(t *testing.T) {
	srv := kubetest.New()
	defer srv.Close()
	srv.Seed("configmaps", kubetest.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": kubetest.Object{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}})
	srv.Seed("toolservers", kubetest.Object{"metadata": kubetest.Object{"name": "vuln", "namespace": "openagentix-system"}, "spec": kubetest.Object{"description": "d", "owner": kubetest.Object{"team": "t"}}})
	srv.Seed("toolserverversions", kubetest.Object{"metadata": kubetest.Object{"name": "vuln.1", "namespace": "openagentix-system"}, "spec": kubetest.Object{
		"toolServer": "vuln", "version": "1", "publishedBy": "alice", "source": kubetest.Object{"remote": kubetest.Object{"url": "https://mcp.example/mcp", "transport": "streamable-http"}},
		"tools": []any{kubetest.Object{"name": "q", "effect": "read"}}}})
	dir := t.TempDir()
	pol := filepath.Join(dir, "pol.json")
	_ = os.WriteFile(pol, []byte(`{"maxAgents": 1, "registry": {"platformNamespace": "openagentix-system", "namespaces": ["openagentix-system"],
		"approval": {"defaultMode": "self", "namespaces": {}}, "platformApproverIdentities": [], "breakGlassIdentities": [], "gitOpsIdentities": [],
		"blocked": {"digests": [], "origins": []}}}`), 0o600)
	env := baseEnv()
	env["CONTROL_PLANE_POLICY_FILE"] = pol
	addr := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, getenv(env), deps{Log: slog.New(slog.NewJSONHandler(io.Discard, nil)), Kube: kube.New(srv.URL, srv.Client(), func() (string, error) { return "t", nil }), OnListen: func(a string) { addr <- a }})
	}()
	base := "http://" + <-addr
	deadline := time.Now().Add(10 * time.Second)
	for get(t, base+"/readyz") != 200 {
		if time.Now().After(deadline) {
			t.Fatal("never ready")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for {
		o, _ := srv.Get("toolserverversions", "openagentix-system", "vuln.1")
		if st, _ := o["status"].(map[string]any); st["state"] == "Draft" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no status was written: %v", o)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(srv.Matching("GET", "/namespaces/openagentix-system/registryapprovals")) == 0 {
		t.Fatal("the approvals were not read")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not shut down")
	}
}

func get(t *testing.T, url string) int {
	t.Helper()
	r, err := http.Get(url)
	if err != nil {
		return 0
	}
	defer r.Body.Close()
	_, _ = io.Copy(io.Discard, r.Body)
	return r.StatusCode
}

func TestRunRefusesBadSetup(t *testing.T) {
	dir := t.TempDir()
	badCat := filepath.Join(dir, "cat.json")
	b, _ := os.ReadFile("../../testdata/catalog.json")
	_ = os.WriteFile(badCat, []byte(strings.Replace(string(b), `"runtime": "kagent"`, `"runtime": "ax"`, 1)), 0o600)
	badPol := filepath.Join(dir, "pol.json")
	badRT := filepath.Join(dir, "rt.json")
	rt := strings.Replace(string(b), `"adapters": {`, `"adapters": {"runtimes": {"builtin": "kagent", "container": "sandbox9"},`, 1)
	rt = strings.Replace(rt, `"runtime": {`, `"runtime": {"container": {"namespace": "ws", "gatewayNamespace": "g", "gatewayPodSelector": {"a": "b"}, "gateNamespace": "gt", "gatePodSelector": {"a": "b"}}, `, 1)
	_ = os.WriteFile(badRT, []byte(rt), 0o600)
	_ = os.WriteFile(badPol, []byte(`{"maxAgents": 1, "egress": {"inClusterDestinations": ["vmcp.mcp-tools.svc:4483"]}}`), 0o600)
	badDeny := filepath.Join(dir, "deny.json")
	_ = os.WriteFile(badDeny, []byte(`{"maxAgents": 1, "registry": {"platformNamespace": "openagentix-system", "namespaces": ["openagentix-system"],
		"approval": {"defaultMode": "self", "namespaces": {}}, "platformApproverIdentities": [], "breakGlassIdentities": [], "gitOpsIdentities": [],
		"blocked": {"digests": [], "origins": ["https://*.evil.example"]}}}`), 0o600)
	for name, tc := range map[string]struct {
		env  map[string]string
		want string
	}{
		"an invalid deny list entry refuses the start, naming the list and the entry": {map[string]string{"CONTROL_PLANE_CATALOG_FILE": "../../testdata/catalog.json", "CONTROL_PLANE_POLICY_FILE": badDeny}, `registry.blocked.origins entry "https://*.evil.example"`},
		"no files":                      {map[string]string{}, "CONTROL_PLANE_CATALOG_FILE"},
		"missing catalog":               {map[string]string{"CONTROL_PLANE_CATALOG_FILE": filepath.Join(dir, "none.json"), "CONTROL_PLANE_POLICY_FILE": "../../testdata/policy.json"}, "catalog"},
		"unsupported runtime":           {map[string]string{"CONTROL_PLANE_CATALOG_FILE": badCat, "CONTROL_PLANE_POLICY_FILE": "../../testdata/policy.json"}, `adapter "ax"`},
		"unsupported container adapter": {map[string]string{"CONTROL_PLANE_CATALOG_FILE": badRT, "CONTROL_PLANE_POLICY_FILE": "../../testdata/policy.json"}, `adapter "sandbox9"`},
		"an in-cluster destination in the tools namespace": {map[string]string{"CONTROL_PLANE_CATALOG_FILE": "../../testdata/catalog.json", "CONTROL_PLANE_POLICY_FILE": badPol}, "tools namespace"},
	} {
		t.Run(name, func(t *testing.T) {
			err := run(context.Background(), getenv(tc.env), deps{Log: slog.New(slog.NewJSONHandler(io.Discard, nil)), Kube: kube.New("http://127.0.0.1:1", http.DefaultClient, func() (string, error) { return "", nil })})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want %q, got %v", tc.want, err)
			}
		})
	}
}

// The canary, with the real adapters and several passes: a planted key value appears in exactly one request body (the
// Secret create), nowhere else, and the controller mints and POSTs once however many passes run.
func TestCanaryAndOneMintAcrossSeveralPassesWithTheRealAdapters(t *testing.T) {
	const canary = "vk-CANARY1234567890canary1234567890"
	b64 := base64.StdEncoding.EncodeToString([]byte(canary))
	srv := kubetest.New()
	defer srv.Close()
	srv.Seed("configmaps", kubetest.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": kubetest.Object{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}})
	srv.Seed("agentdefinitions", kubetest.Object{"apiVersion": "openagentix.io/v1alpha1", "kind": "AgentDefinition",
		"metadata": kubetest.Object{"name": "researcher", "namespace": "kagent", "creationTimestamp": "2026-11-25T10:00:00Z"},
		"spec":     kubetest.Object{"model": "claude-haiku", "instructions": "Be brief.", "toolProfile": "lookup", "tools": []any{"osv_query_vulnerability"}}})
	logs := &lockedBuf{}
	mints := 0
	addr := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	env := baseEnv()
	env["CONTROL_PLANE_MIN_INTERVAL"] = "10ms"
	go func() {
		done <- run(ctx, getenv(env), deps{
			Log:      slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			Kube:     kube.New(srv.URL, srv.Client(), func() (string, error) { return "t", nil }),
			OnListen: func(a string) { addr <- a },
			Mint:     func() (string, error) { mints++; return canary, nil },
		})
	}()
	base := "http://" + <-addr
	for get(t, base+"/readyz") != 200 {
		time.Sleep(10 * time.Millisecond)
	}
	for i := 0; i < 2; i++ { // two more passes by spec changes, one by the resync timer
		time.Sleep(300 * time.Millisecond)
		srv.Modify("agentdefinitions", "kagent", "researcher", func(o kubetest.Object) {
			m := kube.Meta(o)
			g, _ := m["generation"].(float64)
			m["generation"] = g + 1
			o["spec"].(map[string]any)["description"] = fmt.Sprintf("edit %d", i)
		})
	}
	time.Sleep(1500 * time.Millisecond)
	cancel()
	<-done

	if mints != 1 {
		t.Fatalf("%d keys minted, want 1", mints)
	}
	posts := 0
	for _, r := range srv.Requests() {
		if r.Method == "POST" && strings.HasSuffix(r.Path, "/secrets") {
			posts++
			continue
		}
		if strings.Contains(string(r.Body), canary) || strings.Contains(string(r.Body), b64) || strings.Contains(r.Query, canary) {
			t.Fatalf("the key is in the request %s %s", r.Method, r.Path)
		}
	}
	if posts != 1 {
		t.Fatalf("%d Secret creates, want 1", posts)
	}
	if strings.Contains(logs.String(), canary) || strings.Contains(logs.String(), b64) {
		t.Fatal("the key is in the log")
	}
	for _, st := range [][2]string{{"agentdefinitions", "kagent"}, {"configmaps", "agentgateway-system"}, {"agents", "kagent"}, {"harnesses", "kagent"}, {"modelconfigs", "kagent"}} {
		for _, o := range srv.List(st[0], st[1]) {
			raw, _ := json.Marshal(o)
			if strings.Contains(string(raw), canary) || strings.Contains(string(raw), b64) {
				t.Fatalf("the key is in a stored %s", st[0])
			}
		}
	}
}

func getBody(t *testing.T, url string) (int, string) {
	t.Helper()
	r, err := http.Get(url)
	if err != nil {
		return 0, ""
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

// One team namespace that cannot be listed does not take the controller out of service, and /readyz says which namespace and which kinds.
func TestReadyzNamesTheNamespaceThatIsNotInSync(t *testing.T) {
	srv := kubetest.New()
	defer srv.Close()
	srv.Seed("configmaps", kubetest.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": kubetest.Object{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}})
	srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && strings.Contains(r.Path, "/namespaces/team-a/toolservers") && !strings.Contains(r.Query, "watch=true") {
			return 500, map[string]any{"kind": "Status", "code": 500, "reason": "InternalError"}, true
		}
		return 0, nil, false
	}
	dir := t.TempDir()
	pol := filepath.Join(dir, "pol.json")
	_ = os.WriteFile(pol, []byte(`{"maxAgents": 1, "registry": {"platformNamespace": "openagentix-system", "namespaces": ["openagentix-system", "team-a"],
		"approval": {"defaultMode": "self", "namespaces": {}}, "platformApproverIdentities": [], "breakGlassIdentities": [], "gitOpsIdentities": [],
		"blocked": {"digests": [], "origins": []}}}`), 0o600)
	env := baseEnv()
	env["CONTROL_PLANE_POLICY_FILE"] = pol
	addr := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var logs bytes.Buffer
	go func() {
		done <- run(ctx, getenv(env), deps{Log: slog.New(slog.NewJSONHandler(&logs, nil)), Kube: kube.New(srv.URL, srv.Client(), func() (string, error) { return "t", nil }), OnListen: func(a string) { addr <- a }})
	}()
	base := "http://" + <-addr
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, body := getBody(t, base+"/readyz")
		if code == 200 && strings.Contains(body, "registry: namespace team-a is not in sync (ToolServer)") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("readyz never named the namespace: %d %q", code, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not shut down")
	}
}

// A namespace whose Namespace object cannot be read is named by readyz in its own words, not as a cache problem (ADR 0033 Amendment 6, point 6).
func TestReadyzNamesTheNamespaceWhosePhaseWasNeverRead(t *testing.T) {
	srv := kubetest.New()
	defer srv.Close()
	srv.Seed("configmaps", kubetest.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": kubetest.Object{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}})
	srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "GET" && r.Path == "/api/v1/namespaces/team-a" {
			return 403, map[string]any{"kind": "Status", "code": 500, "reason": "Forbidden"}, true
		}
		return 0, nil, false
	}
	dir := t.TempDir()
	pol := filepath.Join(dir, "pol.json")
	_ = os.WriteFile(pol, []byte(`{"maxAgents": 1, "registry": {"platformNamespace": "openagentix-system", "namespaces": ["openagentix-system", "team-a"],
		"approval": {"defaultMode": "self", "namespaces": {}}, "platformApproverIdentities": [], "breakGlassIdentities": [], "gitOpsIdentities": [],
		"blocked": {"digests": [], "origins": []}}}`), 0o600)
	env := baseEnv()
	env["CONTROL_PLANE_POLICY_FILE"] = pol
	addr := make(chan string, 1)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var logs bytes.Buffer
	go func() {
		done <- run(ctx, getenv(env), deps{Log: slog.New(slog.NewJSONHandler(&logs, nil)), Kube: kube.New(srv.URL, srv.Client(), func() (string, error) { return "t", nil }), OnListen: func(a string) { addr <- a }})
	}()
	base := "http://" + <-addr
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, body := getBody(t, base+"/readyz")
		if code == 200 && strings.Contains(body, "registry: namespace team-a phase not read") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("readyz never named the namespace: %d %q", code, body)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not shut down")
	}
}

// The origins of the chart's seeded endpoints reach the status controller only (ADR 0033 Amendment 11, point 7). The tool gateway controller is given the operator's
// list and nothing else: it never sees a seed origin, so no gateway of a team can be made private by one, and a seeded version gets no gateway from it.
func TestTheGatewayControllerIsGivenOnlyTheOperatorsOrigins(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	var gw string
	for _, l := range strings.Split(string(src), "\n") {
		if strings.Contains(l, "registrygw.New(") {
			gw = l
		}
	}
	if gw == "" {
		t.Fatal("the call of registrygw.New is not found: update this test with the code")
	}
	if !strings.Contains(gw, "AllowedOrigins: pol.Registry.AllowedRemoteOrigins") || strings.Contains(gw, "seedOrigins") || strings.Contains(gw, "SeedOrigins") {
		t.Errorf("the gateway controller must get pol.Registry.AllowedRemoteOrigins and no seed origin: %s", gw)
	}
	n := strings.Count(string(src), "seedOrigins")
	if n != 3 { // the declaration, the catalog assignment and the status controller's config: nowhere else
		t.Errorf("seedOrigins is used %d times in main.go, want 3 (declaration, assignment, registryctl.Config): check that no other consumer got it", n)
	}
}

// The seed lists of the catalog (ADR 0033 Amendment 11, point 12a). A catalog with no registry section gives no list at all (nil: no chart- version is served and
// none is retired). A registry section always gives a list, even when the chart's key is missing or null: it fails toward stopping, so the chart- versions of an
// earlier value are retired and are never served again by a broken catalog.
func TestSeedListsOfTheCatalog(t *testing.T) {
	if h, o := seedLists(nil); h != nil || o != nil {
		t.Errorf("no registry section: want nil lists, got %#v %#v", h, o)
	}
	for name, r := range map[string]*catalog.CatalogRegistry{
		"key missing": {},
		"null":        {SeedHashes: nil, SeedOrigins: nil},
		"empty":       {SeedHashes: []string{}},
	} {
		h, _ := seedLists(r)
		if h == nil || len(h) != 0 {
			t.Errorf("%s: want an empty list that is not nil, got %#v", name, h)
		}
	}
	h, o := seedLists(&catalog.CatalogRegistry{SeedHashes: []string{"sha256:a"}, SeedOrigins: []string{"http://x"}})
	if len(h) != 1 || len(o) != 1 {
		t.Errorf("a list is passed on as it is: %#v %#v", h, o)
	}
}
