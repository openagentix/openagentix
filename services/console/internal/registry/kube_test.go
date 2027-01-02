package registry_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/openagentix/openagentix/services/console/internal/backend"
	"github.com/openagentix/openagentix/services/console/internal/kube"
	"github.com/openagentix/openagentix/services/console/internal/platform"
	"github.com/openagentix/openagentix/services/console/internal/registry"
)

const (
	group  = "/apis/openagentix.io/v1alpha1/namespaces/"
	hashA  = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashB  = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	secret = "CANARY-SECRET-VALUE"
)

// cluster is a small fake API server: objects by plural and namespace, list with limit and continue (an index), and a log of every request.
type cluster struct {
	mu   sync.Mutex
	objs map[string]map[string]map[string]any // plural -> namespace -> name -> object
	reqs []string
	srv  *httptest.Server
}

func newCluster(t *testing.T) *cluster {
	c := &cluster{objs: map[string]map[string]map[string]any{}}
	c.srv = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *cluster) put(plural, ns, name string, o map[string]any) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.objs[plural] == nil {
		c.objs[plural] = map[string]map[string]any{}
	}
	if c.objs[plural][ns] == nil {
		c.objs[plural][ns] = map[string]any{}
	}
	md, _ := o["metadata"].(map[string]any)
	if md == nil {
		md = map[string]any{}
		o["metadata"] = md
	}
	md["name"], md["namespace"] = name, ns
	if md["creationTimestamp"] == nil {
		md["creationTimestamp"] = "2027-01-02T10:00:00Z"
	}
	c.objs[plural][ns][name] = o
}

func (c *cluster) requests() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.reqs...)
}

func (c *cluster) serve(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reqs = append(c.reqs, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
	w.Header().Set("Content-Type", "application/json")
	rest := strings.TrimPrefix(r.URL.Path, group)
	if rest == r.URL.Path {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"kind":"Status","reason":"NotFound"}`))
		return
	}
	parts := strings.Split(rest, "/")
	ns, plural := parts[0], parts[1]
	byName := c.objs[plural][ns]
	if len(parts) == 3 {
		o, ok := byName[parts[2]]
		if !ok {
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"kind":"Status","reason":"NotFound","message":"SECRET-UPSTREAM-TEXT"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(o)
		return
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	sort.Strings(names)
	q := r.URL.Query()
	start := 0
	if tok := q.Get("continue"); tok != "" {
		if tok == "expired" {
			w.WriteHeader(410)
			_, _ = w.Write([]byte(`{"kind":"Status","reason":"Expired"}`))
			return
		}
		start, _ = strconv.Atoi(strings.TrimPrefix(tok, "t"))
	}
	end := len(names)
	meta := map[string]any{}
	if l, _ := strconv.Atoi(q.Get("limit")); l > 0 && start+l < end {
		end = start + l
		meta["continue"] = "t" + strconv.Itoa(end)
	}
	items := []any{}
	for _, n := range names[min(start, len(names)):end] {
		items = append(items, byName[n])
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "metadata": meta})
}

func (c *cluster) source(t *testing.T, served *platform.RegistryServed) *registry.Kube {
	t.Helper()
	tok := filepath.Join(t.TempDir(), "t")
	_ = os.WriteFile(tok, []byte("sa"), 0o600)
	kc, err := kube.New(c.srv.URL, tok, "")
	if err != nil {
		t.Fatal(err)
	}
	return &registry.Kube{C: kc, Platform: platform.Static{Value: platform.Both{Registry: served}}, AgentsNamespace: "kagent"}
}

var served = &platform.RegistryServed{PlatformNamespace: "openagentix", Namespaces: []string{"openagentix", "team-a"}}

func cond(t, s, reason, msg string) map[string]any {
	return map[string]any{"type": t, "status": s, "reason": reason, "message": msg}
}

func serverVersion(item, ver, state, hash string, approvals ...string) map[string]any {
	st := map[string]any{"hash": hash, "state": state, "approvals": approvals, "reachable": "unknown", "credentialSecret": "toolserver.team-a." + item + ".deadbeefdeadbeef",
		"conditions": []any{cond("Accepted", "True", "Accepted", "")}}
	if state == "" {
		st = nil
	}
	o := map[string]any{"spec": map[string]any{"toolServer": item, "version": ver, "publishedBy": "user:alice@example.invalid",
		"source": map[string]any{"remote": map[string]any{"url": "https://mcp.example.invalid:8443/secret/path?token=" + secret, "transport": "streamable-http",
			"credential": map[string]any{"header": "X-Api-Key-" + secret, "key": "value"}}},
		"tools": []any{map[string]any{"name": "query", "effect": "read"}}}}
	if st != nil {
		o["status"] = st
	}
	return o
}

func approval(ver, state, hash, who, reason string) map[string]any {
	sub := map[string]any{"kind": "ToolServerVersion", "name": ver}
	if hash != "" {
		sub["hash"] = hash
	}
	return map[string]any{"spec": map[string]any{"subject": sub, "state": state, "approver": map[string]any{"user": who}, "reason": reason},
		"status": map[string]any{"evaluatedMode": "self", "conditions": []any{cond("Accepted", "True", "Accepted", "")}}}
}

func TestItemsArePagedOnTheServerAndTheContinueTokenPassesThrough(t *testing.T) {
	c := newCluster(t)
	for i := 0; i < 7; i++ {
		c.put("toolservers", "team-a", fmt.Sprintf("srv-%02d", i), map[string]any{"spec": map[string]any{"description": "d"}})
	}
	src := c.source(t, served)
	l, err := src.Items(context.Background(), registry.Servers, "team-a", registry.Page{Limit: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Items) != 3 || l.Continue != "t3" || l.Items[0].Name != "srv-00" {
		t.Fatalf("%+v", l)
	}
	l2, err := src.Items(context.Background(), registry.Servers, "team-a", registry.Page{Limit: 3, Continue: l.Continue})
	if err != nil || len(l2.Items) != 3 || l2.Items[0].Name != "srv-03" || l2.Continue != "t6" {
		t.Fatalf("%+v %v", l2, err)
	}
	l3, _ := src.Items(context.Background(), registry.Servers, "team-a", registry.Page{Limit: 3, Continue: l2.Continue})
	if len(l3.Items) != 1 || l3.Continue != "" {
		t.Fatalf("%+v", l3)
	}
	reqs := c.requests()
	if len(reqs) != 3 || !strings.Contains(reqs[0], "limit=3") || !strings.Contains(reqs[1], "continue=t3") {
		t.Fatalf("requests: %v", reqs)
	}
	for _, r := range reqs {
		if !strings.HasPrefix(r, "GET "+group+"team-a/toolservers?") {
			t.Errorf("a request left the namespace or the kind: %s", r)
		}
	}
}

func TestAnExpiredContinueTokenIsAClearAnswer(t *testing.T) {
	c := newCluster(t)
	c.put("toolservers", "team-a", "a", map[string]any{})
	_, err := c.source(t, served).Items(context.Background(), registry.Servers, "team-a", registry.Page{Limit: 5, Continue: "expired"})
	var be *backend.Error
	if !asBackend(err, &be) || be.Status != 410 || be.Code != "continue_expired" {
		t.Fatalf("%v", err)
	}
}

func asBackend(err error, out **backend.Error) bool {
	e, ok := err.(*backend.Error)
	if ok {
		*out = e
	}
	return ok
}

func TestANamespaceThatIsNotServedIsRefusedBeforeAnyRequest(t *testing.T) {
	c := newCluster(t)
	src := c.source(t, served)
	for _, call := range []func() error{
		func() error {
			_, e := src.Items(context.Background(), registry.Servers, "kube-system", registry.Page{Limit: 5})
			return e
		},
		func() error { _, e := src.Item(context.Background(), registry.Servers, "kube-system", "x"); return e },
		func() error {
			_, e := src.Versions(context.Background(), registry.Servers, "kube-system", "x", registry.Page{Limit: 5})
			return e
		},
		func() error {
			_, e := src.Version(context.Background(), registry.Servers, "kube-system", "x", "1")
			return e
		},
		func() error {
			_, e := src.Users(context.Background(), registry.Servers, "kube-system", "x", "1", registry.Page{Limit: 5})
			return e
		},
	} {
		var be *backend.Error
		if err := call(); !asBackend(err, &be) || be.Status != 403 || be.Code != "namespace_not_served" || !strings.Contains(be.Message, "team-a") {
			t.Errorf("%v", err)
		}
	}
	if n := len(c.requests()); n != 0 {
		t.Fatalf("%d requests reached the cluster", n)
	}
}

func TestRegistryOffAnswersNotConfigured(t *testing.T) {
	c := newCluster(t)
	src := c.source(t, nil)
	info, err := src.Info(context.Background())
	if err != nil || info.Configured || len(info.Namespaces) != 0 {
		t.Fatalf("%+v %v", info, err)
	}
	l, err := src.Items(context.Background(), registry.Servers, "team-a", registry.Page{Limit: 5})
	if err != nil || l.Configured || len(l.Items) != 0 || len(c.requests()) != 0 {
		t.Fatalf("%+v %v", l, err)
	}
	_, err = src.Item(context.Background(), registry.Servers, "team-a", "x")
	var be *backend.Error
	if !asBackend(err, &be) || be.Status != 404 || be.Code != "registry_off" {
		t.Fatalf("%v", err)
	}
}

func TestAVersionWithoutStatusIsUnknownAndNothingIsGuessed(t *testing.T) {
	c := newCluster(t)
	c.put("toolserverversions", "team-a", "vulndb.1.0.0", serverVersion("vulndb", "1.0.0", "", ""))
	src := c.source(t, served)
	l, err := src.Versions(context.Background(), registry.Servers, "team-a", "vulndb", registry.Page{Limit: 10})
	if err != nil || len(l.Items) != 1 {
		t.Fatalf("%+v %v", l, err)
	}
	v := l.Items[0]
	if v.State != "unknown" || v.Hash != "" || v.Accepted != "unknown" || v.Reachable != "unknown" || v.Approvals != 0 {
		t.Fatalf("%+v", v)
	}
	// an item with no status says unknown for its counts and its Ready
	c.put("toolservers", "team-a", "vulndb", map[string]any{"spec": map[string]any{"description": "x"}})
	it, err := src.Item(context.Background(), registry.Servers, "team-a", "vulndb")
	if err != nil || it.Ready != "unknown" || it.Versions != nil || it.UsedBy.Agents != nil || it.UsedBy.Profiles != nil {
		t.Fatalf("%+v %v", it, err)
	}
	// a state word that is not one of the five is not passed on
	bad := serverVersion("vulndb", "2.0.0", "Approved", hashA)
	bad["status"].(map[string]any)["state"] = "<script>alert(1)</script>"
	c.put("toolserverversions", "team-a", "vulndb.2.0.0", bad)
	l, _ = src.Versions(context.Background(), registry.Servers, "team-a", "vulndb", registry.Page{Limit: 10})
	for _, v := range l.Items {
		if v.Version == "2.0.0" && v.State != "unknown" {
			t.Fatalf("state: %q", v.State)
		}
	}
}

func TestVersionsOfOneItemComeFromABoundedWalkOfTheNamespace(t *testing.T) {
	c := newCluster(t)
	for i := 0; i < 120; i++ {
		c.put("toolserverversions", "team-a", fmt.Sprintf("other%03d.1", i), serverVersion(fmt.Sprintf("other%03d", i), "1", "Approved", hashA))
	}
	c.put("toolserverversions", "team-a", "zeta.1.0.0", serverVersion("zeta", "1.0.0", "Approved", hashA))
	c.put("toolserverversions", "team-a", "zeta.2.0.0", serverVersion("zeta", "2.0.0", "Draft", hashB))
	src := c.source(t, served)
	got, cont, pages := []string{}, "", 0
	for {
		l, err := src.Versions(context.Background(), registry.Servers, "team-a", "zeta", registry.Page{Limit: 50, Continue: cont})
		if err != nil {
			t.Fatal(err)
		}
		pages++
		for _, v := range l.Items {
			got = append(got, v.Version)
		}
		if cont = l.Continue; cont == "" || pages > 10 {
			break
		}
	}
	if strings.Join(got, ",") != "1.0.0,2.0.0" {
		t.Fatalf("versions: %v", got)
	}
	// 122 objects with a page size of 50: one request reads at most 5 pages of the namespace, so the whole walk is 3 list calls
	perRequest := 0
	for _, r := range c.requests() {
		if strings.Contains(r, "limit=50") {
			perRequest++
		}
		if strings.Contains(r, "limit=500") {
			t.Errorf("a page larger than the bound: %s", r)
		}
	}
	if perRequest == 0 || perRequest > 5*pages {
		t.Fatalf("list calls: %d for %d requests", perRequest, pages)
	}
}

func TestOneRequestReadsAtMostFivePagesOfAHundred(t *testing.T) {
	c := newCluster(t)
	for i := 0; i < 1200; i++ {
		c.put("toolserverversions", "team-a", fmt.Sprintf("o%04d.1", i), serverVersion(fmt.Sprintf("o%04d", i), "1", "Approved", hashA))
	}
	src := c.source(t, served)
	l, err := src.Versions(context.Background(), registry.Servers, "team-a", "nomatch", registry.Page{Limit: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Items) != 0 || l.Continue == "" || l.Scanned != 500 {
		t.Fatalf("%+v", l)
	}
	if n := len(c.requests()); n != 5 {
		t.Fatalf("%d list calls in one request: %v", n, c.requests())
	}
	for _, r := range c.requests() {
		if !strings.Contains(r, "limit=100") {
			t.Errorf("page size: %s", r)
		}
	}
}

func TestTheHistoryIsTheApprovalsTheControllerCountsAndOthersAreNotShown(t *testing.T) {
	c := newCluster(t)
	c.put("toolserverversions", "team-a", "vulndb.1.4.0", serverVersion("vulndb", "1.4.0", "Deprecated", hashA, "ok-1", "dep-1", "other-item", "wrong-hash", "gone"))
	c.put("registryapprovals", "team-a", "dep-1", approval("vulndb.1.4.0", "Deprecated", "", "user:carol@example.invalid", "newer one exists"))
	ok := approval("vulndb.1.4.0", "Approved", hashA, "user:alice@example.invalid", "reviewed <script>alert(1)</script>")
	ok["metadata"] = map[string]any{"creationTimestamp": "2027-01-02T09:00:00Z"}
	c.put("registryapprovals", "team-a", "ok-1", ok)
	c.put("registryapprovals", "team-a", "other-item", approval("vulndb.9.9.9", "Approved", hashA, "user:mallory@example.invalid", "not this one"))
	c.put("registryapprovals", "team-a", "wrong-hash", approval("vulndb.1.4.0", "Approved", hashB, "user:mallory@example.invalid", "another item's hash"))
	src := c.source(t, served)
	d, err := src.Version(context.Background(), registry.Servers, "team-a", "vulndb", "1.4.0")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.History) != 2 || d.History[0].Name != "ok-1" || d.History[1].Name != "dep-1" {
		t.Fatalf("history (oldest first): %+v", d.History)
	}
	if d.Omitted != 3 {
		t.Fatalf("omitted: %d", d.Omitted)
	}
	h := d.History[0]
	if h.State != "Approved" || h.Approver != "user:alice@example.invalid" || h.ApproverKind != "user" || h.Accepted != "True" || h.EvaluatedMode != "self" || !strings.Contains(h.Reason, "reviewed") {
		t.Fatalf("%+v", h)
	}
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "mallory") {
		t.Fatalf("an approval of another version is shown: %s", b)
	}
	if !strings.Contains(string(b), `\u003cscript\u003e`) || strings.Contains(string(b), "<script>") {
		t.Fatalf("hostile text must come back as escaped data: %s", b)
	}
	// 1 version, 5 approvals by name: no list of approvals, no walk
	for _, r := range c.requests() {
		if strings.Contains(r, "registryapprovals?") {
			t.Errorf("the approvals were listed: %s", r)
		}
	}
}

func TestNoCredentialAndNoSecretNameIsEverInAnAnswer(t *testing.T) {
	c := newCluster(t)
	c.put("toolservers", "team-a", "vulndb", map[string]any{"spec": map[string]any{"description": "d", "owner": map[string]any{"team": "sec"}},
		"status": map[string]any{"versions": map[string]any{"approved": 1}, "usedBy": map[string]any{"profiles": 2, "agents": 3}, "conditions": []any{cond("Ready", "True", "Ready", "")}}})
	c.put("toolserverversions", "team-a", "vulndb.1.4.0", serverVersion("vulndb", "1.4.0", "Approved", hashA, "ok-1"))
	c.put("registryapprovals", "team-a", "ok-1", approval("vulndb.1.4.0", "Approved", hashA, "user:alice@example.invalid", "fine"))
	src := c.source(t, served)
	ctx := context.Background()
	it, _ := src.Item(ctx, registry.Servers, "team-a", "vulndb")
	vl, _ := src.Versions(ctx, registry.Servers, "team-a", "vulndb", registry.Page{Limit: 10})
	vd, err := src.Version(ctx, registry.Servers, "team-a", "vulndb", "1.4.0")
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{it, vl, vd} {
		b, _ := json.Marshal(v)
		for _, bad := range []string{secret, "credential", "X-Api-Key", "toolserver.team-a", "deadbeef", "/secret/path", "token="} {
			if strings.Contains(string(b), bad) {
				t.Errorf("an answer holds %q: %s", bad, b)
			}
		}
	}
	if vd.Origin != "https://mcp.example.invalid:8443" || vd.Transport != "streamable-http" || vd.Source != "remote" {
		t.Fatalf("origin only: %+v", vd)
	}
	if it.UsedBy.Agents == nil || *it.UsedBy.Agents != 3 || *it.UsedBy.Profiles != 2 || it.Versions == nil || it.Versions.Approved != 1 {
		t.Fatalf("counts: %+v", it)
	}
}

func TestANameThatIsNotANameNeverReachesTheClusterPath(t *testing.T) {
	c := newCluster(t)
	src := c.source(t, served)
	for _, item := range []string{"../x", "a/b", "A", "x y", strings.Repeat("a", 41), "%2e%2e"} {
		if _, err := src.Item(context.Background(), registry.Servers, "team-a", item); err == nil {
			t.Errorf("item %q accepted", item)
		}
	}
	for _, ver := range []string{"../x", "1/2", "Up", "-1", ""} {
		if _, err := src.Version(context.Background(), registry.Servers, "team-a", "x", ver); err == nil {
			t.Errorf("version %q accepted", ver)
		}
	}
	if n := len(c.requests()); n != 0 {
		t.Fatalf("%d requests", n)
	}
}

func agentDef(name, ns, prof, ver string, current ...string) map[string]any {
	ref := map[string]any{"namespace": ns, "name": prof}
	if ver != "" {
		ref["version"] = ver
	}
	st := map[string]any{}
	if len(current) == 3 {
		st["conditions"] = []any{cond("RegistryCurrent", current[0], current[1], current[2]), cond("Ready", "True", "Ready", "")}
	}
	return map[string]any{"spec": map[string]any{"toolProfileRef": ref, "instructions": "SECRET-PROMPT"}, "status": st}
}

func TestAgentsOfAProfileVersionComeFromAPagedWalkOfTheDefinitions(t *testing.T) {
	c := newCluster(t)
	c.put("toolprofiles", "team-a", "lookup", map[string]any{"status": map[string]any{"servedVersion": "3"}})
	c.put("toolprofileversions", "team-a", "lookup.3", map[string]any{"spec": map[string]any{"toolProfile": "lookup", "version": "3"}, "status": map[string]any{"state": "Approved", "hash": hashA}})
	c.put("agentdefinitions", "kagent", "pinned", agentDef("pinned", "team-a", "lookup", "3", "True", "Current", "the version 3 is approved"))
	c.put("agentdefinitions", "kagent", "pinned-old", agentDef("pinned-old", "team-a", "lookup", "2", "False", "Deprecated", "version 2 is deprecated"))
	c.put("agentdefinitions", "kagent", "follows", agentDef("follows", "team-a", "lookup", ""))
	c.put("agentdefinitions", "kagent", "other-ns", agentDef("other-ns", "team-b", "lookup", "3"))
	c.put("agentdefinitions", "kagent", "other-prof", agentDef("other-prof", "team-a", "different", "3"))
	c.put("agentdefinitions", "kagent", "plain", map[string]any{"spec": map[string]any{"toolProfile": "lookup"}})
	src := c.source(t, served)
	u, err := src.Users(context.Background(), registry.Profiles, "team-a", "lookup", "3", registry.Page{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, x := range u.Items {
		names = append(names, x.Name+":"+x.Via)
	}
	if strings.Join(names, ",") != "follows:served,pinned:pinned" && strings.Join(names, ",") != "pinned:pinned,follows:served" {
		t.Fatalf("agents: %v", names)
	}
	for _, x := range u.Items {
		if x.Name == "pinned" && (x.Current != "True" || x.CurrentReason != "Current") {
			t.Fatalf("%+v", x)
		}
		if x.Name == "follows" && (x.Current != "unknown" || x.CurrentReason != "") {
			t.Fatalf("a definition with no RegistryCurrent condition is unknown: %+v", x)
		}
	}
	if u.Scanned != 6 || u.Kind != "agents" {
		t.Fatalf("%+v", u)
	}
	b, _ := json.Marshal(u)
	if strings.Contains(string(b), "SECRET-PROMPT") {
		t.Fatalf("a definition's instructions are in the answer: %s", b)
	}
	// only the agents namespace was read, and one page of it
	for _, r := range c.requests() {
		if strings.Contains(r, "/agentdefinitions") && !strings.HasPrefix(r, "GET "+group+"kagent/agentdefinitions?") {
			t.Errorf("another namespace: %s", r)
		}
	}
	// version 2 lists only the pinned agent that names it; an agent that follows the served version is not listed under 2
	u2, _ := src.Users(context.Background(), registry.Profiles, "team-a", "lookup", "2", registry.Page{Limit: 50})
	if len(u2.Items) != 1 || u2.Items[0].Name != "pinned-old" || u2.Items[0].Current != "False" || u2.Items[0].CurrentReason != "Deprecated" {
		t.Fatalf("%+v", u2)
	}
}

func TestProfileVersionsThatPinAServerVersionAreListedInItsNamespaceOnly(t *testing.T) {
	c := newCluster(t)
	pv := func(ver string, srv ...string) map[string]any {
		var sv []any
		for _, s := range srv {
			sv = append(sv, map[string]any{"toolServerVersion": map[string]any{"namespace": "team-a", "name": s, "hash": hashA}, "tools": []any{"query"}})
		}
		return map[string]any{"spec": map[string]any{"toolProfile": "lookup", "version": ver, "servers": sv}, "status": map[string]any{"state": "Approved"}}
	}
	c.put("toolprofileversions", "team-a", "lookup.1", pv("1", "vulndb.1.4.0"))
	c.put("toolprofileversions", "team-a", "lookup.2", pv("2", "vulndb.1.5.0"))
	src := c.source(t, served)
	u, err := src.Users(context.Background(), registry.Servers, "team-a", "vulndb", "1.4.0", registry.Page{Limit: 50})
	if err != nil || u.Kind != "toolprofileversions" || len(u.Items) != 1 || u.Items[0].Name != "lookup" || u.Items[0].Version != "1" || u.Scope != "namespace" {
		t.Fatalf("%+v %v", u, err)
	}
	up, _ := src.Users(context.Background(), registry.Servers, "openagentix", "vulndb", "1.4.0", registry.Page{Limit: 50})
	if up.Scope != "platform" {
		t.Fatalf("a platform namespace version is used from other namespaces, and the answer must say it lists only its own: %+v", up)
	}
}

func TestServersOfAProfileVersionAreShownWithoutTheirContent(t *testing.T) {
	c := newCluster(t)
	c.put("toolprofileversions", "team-a", "lookup.3", map[string]any{"spec": map[string]any{"toolProfile": "lookup", "version": "3", "publishedBy": "platform:chart", "codeMode": false,
		"servers": []any{map[string]any{"toolServerVersion": map[string]any{"namespace": "team-a", "name": "vulndb.1.4.0", "hash": hashA}, "tools": []any{"query", "list"}}}},
		"status": map[string]any{"state": "Approved", "hash": hashB, "tools": []any{"vulndb_query"}, "gateway": "tp-lookup-0123456789abcdef"}})
	d, err := c.source(t, served).Version(context.Background(), registry.Profiles, "team-a", "lookup", "3")
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Servers) != 1 || d.Servers[0].Name != "vulndb.1.4.0" || d.Servers[0].ToolsCount != 2 || len(d.AgentTools) != 1 || d.State != "Approved" {
		t.Fatalf("%+v", d)
	}
	b, _ := json.Marshal(d)
	if strings.Contains(string(b), "tp-lookup-") {
		t.Fatalf("the gateway name is opaque and not shown: %s", b)
	}
}

func TestAnUpstreamFailureKeepsItsTextOutOfTheAnswer(t *testing.T) {
	c := newCluster(t)
	_, err := c.source(t, served).Item(context.Background(), registry.Servers, "team-a", "missing")
	var be *backend.Error
	if !asBackend(err, &be) || be.Status != 404 || be.Code != "not_found" || strings.Contains(be.Message, "SECRET-UPSTREAM-TEXT") {
		t.Fatalf("%v", err)
	}
}

func TestPageParsing(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int
		bad  bool
	}{{"", 50, false}, {"1", 1, false}, {"500", 500, false}, {"0", 0, true}, {"501", 0, true}, {"-3", 0, true}, {"x", 0, true}, {"1e2", 0, true}} {
		p, err := registry.ParsePage(tc.in, "")
		if tc.bad != (err != nil) || (!tc.bad && p.Limit != tc.want) {
			t.Errorf("limit %q: %+v %v", tc.in, p, err)
		}
	}
	for _, tok := range []string{strings.Repeat("a", 2049), "a b", "a\nb", "<x>", "a\x00"} {
		if _, err := registry.ParsePage("10", tok); err == nil {
			t.Errorf("continue %q accepted", tok)
		}
	}
	if _, err := registry.ParsePage("10", "eyJ2IjoibWV0YS5rOHMuaW8vdjEiLCJydiI6MTIzLCJzdGFydCI6ImEifQ"); err != nil {
		t.Errorf("a real token: %v", err)
	}
}
