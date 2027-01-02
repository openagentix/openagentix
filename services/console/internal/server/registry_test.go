package server_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/openagentix/openagentix/services/console/internal/kube"
	"github.com/openagentix/openagentix/services/console/internal/platform"
	"github.com/openagentix/openagentix/services/console/internal/registry"
	"github.com/openagentix/openagentix/services/console/internal/server"
)

const (
	regBase = "/apis/openagentix.io/v1alpha1/namespaces/"
	hashOK  = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hashBad = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// regObjs answers the registry paths of the fake API: objects by "namespace/plural", a list with limit and continue (an index), and a get by name.
type regObjs struct {
	mu   sync.Mutex
	objs map[string]map[string]map[string]any
	list []string // the list calls: path?query
}

func (o *regObjs) put(ns, plural, name string, obj map[string]any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	key := ns + "/" + plural
	if o.objs == nil {
		o.objs = map[string]map[string]map[string]any{}
	}
	if o.objs[key] == nil {
		o.objs[key] = map[string]map[string]any{}
	}
	obj["metadata"] = map[string]any{"name": name, "namespace": ns, "creationTimestamp": "2027-01-02T10:00:00Z"}
	o.objs[key][name] = obj
}

func (o *regObjs) serve(w http.ResponseWriter, r *http.Request) bool {
	rest := strings.TrimPrefix(r.URL.Path, regBase)
	if rest == r.URL.Path {
		return false
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	parts := strings.Split(rest, "/")
	by := o.objs[parts[0]+"/"+parts[1]]
	if len(parts) == 3 {
		if obj, ok := by[parts[2]]; ok {
			send(w, 200, obj)
		} else {
			status(w, 404, "NotFound", "SECRET-UPSTREAM")
		}
		return true
	}
	o.list = append(o.list, r.URL.Path+"?"+r.URL.RawQuery)
	names := []string{}
	for n := range by {
		names = append(names, n)
	}
	sort.Strings(names)
	start, end := 0, len(names)
	if c := r.URL.Query().Get("continue"); c != "" {
		start, _ = strconv.Atoi(c)
	}
	meta := map[string]any{}
	if l, _ := strconv.Atoi(r.URL.Query().Get("limit")); l > 0 && start+l < end {
		end = start + l
		meta["continue"] = strconv.Itoa(end)
	}
	items := []any{}
	for _, n := range names[min(start, len(names)):end] {
		items = append(items, by[n])
	}
	send(w, 200, map[string]any{"items": items, "metadata": meta})
	return true
}

func withRegistry(objs *regObjs, served *platform.RegistryServed) func(*rigOpt) {
	return func(o *rigOpt) {
		prev := o.mod
		o.mod = func(so *server.Options) {
			if prev != nil {
				prev(so)
			}
		}
		o.after = func(r *rig, so *server.Options) {
			r.api.override = func(w http.ResponseWriter, req *http.Request) bool { return objs.serve(w, req) }
			kc, err := kube.New(r.api.srv.URL, "", "")
			if err != nil {
				panic(err)
			}
			so.Registry = &registry.Kube{C: kc, Platform: platform.Static{Value: platform.Both{Registry: served}}, AgentsNamespace: "kagent"}
		}
	}
}

func regRig(t *testing.T, objs *regObjs, opts ...func(*rigOpt)) *rig {
	return newRig(t, append([]func(*rigOpt){withRegistry(objs, &platform.RegistryServed{PlatformNamespace: "openagentix", Namespaces: []string{"openagentix", "team-a"}})}, opts...)...)
}

func sv(item, ver, state, hash string, approvals ...string) map[string]any {
	o := map[string]any{"spec": map[string]any{"toolServer": item, "version": ver, "publishedBy": "user:alice@example.invalid",
		"source": map[string]any{"remote": map[string]any{"url": "https://mcp.example.invalid/x?key=CANARY-CRED", "transport": "streamable-http", "credential": map[string]any{"header": "Authorization", "key": "value"}}},
		"tools":  []any{map[string]any{"name": "q", "effect": "read"}}}}
	if state != "" {
		o["status"] = map[string]any{"state": state, "hash": hash, "approvals": approvals, "credentialSecret": "toolserver.team-a.x.0123456789abcdef"}
	}
	return o
}

func TestRegistryRoutesNeedTheTokenAndAnswerOnlyGet(t *testing.T) {
	r := regRig(t, &regObjs{})
	for _, p := range []string{"/api/v1/registry", "/api/v1/registry/toolservers?namespace=team-a", "/api/v1/registry/toolservers/team-a/x", "/api/v1/registry/toolservers/team-a/x/versions",
		"/api/v1/registry/toolservers/team-a/x/versions/1", "/api/v1/registry/toolservers/team-a/x/versions/1/users"} {
		if resp, _ := r.do(t, "GET", p, nil, "Authorization", ""); resp.StatusCode != 401 {
			t.Errorf("%s without a token: %d", p, resp.StatusCode)
		}
		for _, m := range []string{"POST", "PUT", "DELETE"} {
			if resp, b := r.do(t, m, p, "{}"); resp.StatusCode < 400 {
				t.Errorf("%s %s: %d %s", m, p, resp.StatusCode, b)
			}
		}
	}
}

func TestRegistryOffAnswersConfiguredFalse(t *testing.T) {
	r := newRig(t)
	resp, b := r.do(t, "GET", "/api/v1/registry", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"configured":false`) || !strings.Contains(string(b), `"namespaces":[]`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	resp, b = r.do(t, "GET", "/api/v1/registry/toolservers", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"configured":false`) || !strings.Contains(string(b), `"items":[]`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	resp, b = r.do(t, "GET", "/api/v1/registry/toolservers/team-a/x", nil)
	if resp.StatusCode != 404 || errCode(t, b) != "registry_off" {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestRegistryInfoListsTheServedNamespaces(t *testing.T) {
	r := regRig(t, &regObjs{})
	resp, b := r.do(t, "GET", "/api/v1/registry", nil)
	info := decodeInto[registry.Info](t, b)
	if resp.StatusCode != 200 || !info.Configured || info.PlatformNamespace != "openagentix" || strings.Join(info.Namespaces, ",") != "openagentix,team-a" || info.DefaultLimit != 50 || info.MaxLimit != 500 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestRegistryLimitDefaultMaximumAndContinue(t *testing.T) {
	objs := &regObjs{}
	for i := 0; i < 120; i++ {
		objs.put("team-a", "toolservers", fmt.Sprintf("s%03d", i), map[string]any{"spec": map[string]any{"description": "d"}})
	}
	r := regRig(t, objs)
	// no limit: 50
	resp, b := r.do(t, "GET", "/api/v1/registry/toolservers?namespace=team-a", nil)
	l := decodeInto[registry.ItemList](t, b)
	if resp.StatusCode != 200 || len(l.Items) != 50 || l.Continue != "50" {
		t.Fatalf("%d %d %q", resp.StatusCode, len(l.Items), l.Continue)
	}
	// continue passes through, the last page is short and has no token
	resp, b = r.do(t, "GET", "/api/v1/registry/toolservers?namespace=team-a&limit=50&continue=100", nil)
	l = decodeInto[registry.ItemList](t, b)
	if resp.StatusCode != 200 || len(l.Items) != 20 || l.Continue != "" || l.Items[0].Name != "s100" {
		t.Fatalf("%d %d %q", resp.StatusCode, len(l.Items), l.Continue)
	}
	// 500 is the maximum; 501 and every other bad value is refused and nothing is read
	before := len(objs.list)
	resp, b = r.do(t, "GET", "/api/v1/registry/toolservers?namespace=team-a&limit=500", nil)
	if resp.StatusCode != 200 || len(decodeInto[registry.ItemList](t, b).Items) != 120 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	before = len(objs.list)
	for _, q := range []string{"limit=501", "limit=0", "limit=-1", "limit=abc", "limit=5&continue=%3Cscript%3E", "limit=5&continue=" + strings.Repeat("a", 3000)} {
		if resp, b = r.do(t, "GET", "/api/v1/registry/toolservers?namespace=team-a&"+q, nil); resp.StatusCode != 400 || errCode(t, b) != "invalid" {
			t.Errorf("%s: %d %s", q, resp.StatusCode, b)
		}
	}
	if len(objs.list) != before {
		t.Fatalf("a refused request reached the cluster: %v", objs.list[before:])
	}
	// the server asks the API for exactly what the caller asked: the limit, in one namespace
	if !strings.Contains(objs.list[0], "limit=50") || !strings.HasPrefix(objs.list[0], regBase+"team-a/toolservers?") {
		t.Fatalf("%v", objs.list)
	}
}

func TestRegistryNamespaceThatIsNotServedIsRefusedNotEmpty(t *testing.T) {
	objs := &regObjs{}
	objs.put("kube-system", "toolservers", "x", map[string]any{})
	r := regRig(t, objs)
	for _, p := range []string{"/api/v1/registry/toolservers?namespace=kube-system", "/api/v1/registry/toolservers/kube-system/x", "/api/v1/registry/toolprofiles/kube-system/x/versions",
		"/api/v1/registry/toolservers/kube-system/x/versions/1", "/api/v1/registry/toolservers/kube-system/x/versions/1/users"} {
		resp, b := r.do(t, "GET", p, nil)
		if resp.StatusCode != 403 || errCode(t, b) != "namespace_not_served" || !strings.Contains(string(b), "openagentix, team-a") {
			t.Errorf("%s: %d %s", p, resp.StatusCode, b)
		}
	}
	if resp, b := r.do(t, "GET", "/api/v1/registry/toolservers?namespace=Bad_Name", nil); resp.StatusCode != 400 || strings.Contains(string(b), "Bad_Name") {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
	if len(objs.list) != 0 {
		t.Fatalf("the cluster was read: %v", objs.list)
	}
	// the platform namespace is the default when no namespace is given
	objs.put("openagentix", "toolservers", "plat", map[string]any{})
	resp, b := r.do(t, "GET", "/api/v1/registry/toolservers", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"namespace":"openagentix"`) || !strings.Contains(string(b), `"plat"`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestRegistryUnknownKindAndNames(t *testing.T) {
	r := regRig(t, &regObjs{})
	if resp, b := r.do(t, "GET", "/api/v1/registry/secrets?namespace=team-a", nil); resp.StatusCode != 404 || errCode(t, b) != "not_found" {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
	if resp, b := r.do(t, "GET", "/api/v1/registry/toolservers/team-a/UPPER", nil); resp.StatusCode != 400 {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
	if resp, b := r.do(t, "GET", "/api/v1/registry/toolservers/team-a/x/versions/%2e%2e", nil); resp.StatusCode != 400 {
		t.Errorf("%d %s", resp.StatusCode, b)
	}
}

func TestRegistryHostileTextComesBackAsEscapedData(t *testing.T) {
	objs := &regObjs{}
	bad := `<script>alert("x")</script>&<img src=x onerror=alert(1)>`
	objs.put("team-a", "toolservers", "evil", map[string]any{"spec": map[string]any{"description": bad, "owner": map[string]any{"team": bad}},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "False", "reason": "AwaitingApproval", "message": bad}}}})
	objs.put("team-a", "toolserverversions", "evil.1", sv("evil", "1", "Approved", hashOK, "a-1"))
	objs.put("team-a", "registryapprovals", "a-1", map[string]any{"spec": map[string]any{"subject": map[string]any{"kind": "ToolServerVersion", "name": "evil.1", "hash": hashOK}, "state": "Approved",
		"approver": map[string]any{"user": bad}, "reason": bad}})
	r := regRig(t, objs)
	for _, p := range []string{"/api/v1/registry/toolservers?namespace=team-a", "/api/v1/registry/toolservers/team-a/evil", "/api/v1/registry/toolservers/team-a/evil/versions/1"} {
		resp, b := r.do(t, "GET", p, nil)
		if resp.StatusCode != 200 || strings.Contains(string(b), "<script>") || strings.Contains(string(b), "<img") || !strings.Contains(string(b), `\u003cscript\u003e`) {
			t.Errorf("%s: %d %s", p, resp.StatusCode, b)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: content type %q", p, ct)
		}
	}
	// the text of an object is never in the console's own log or audit output
	if strings.Contains(r.logs.String()+r.audit.String(), "script") {
		t.Errorf("text of a registry object reached a log: %s %s", r.logs.String(), r.audit.String())
	}
	var got registry.VersionDetail
	_, b := r.do(t, "GET", "/api/v1/registry/toolservers/team-a/evil/versions/1", nil)
	_ = json.Unmarshal(b, &got)
	if len(got.History) != 1 || got.History[0].Reason != bad || got.History[0].Approver != bad {
		t.Fatalf("the text must round-trip as data: %+v", got.History)
	}
}

func TestRegistryVersionWithoutStatusIsUnknownAndOtherApprovalsAreNotShown(t *testing.T) {
	objs := &regObjs{}
	objs.put("team-a", "toolserverversions", "vulndb.1", sv("vulndb", "1", "", ""))
	objs.put("team-a", "toolserverversions", "vulndb.2", sv("vulndb", "2", "Approved", hashOK, "mine", "foreign-hash", "foreign-item"))
	ap := func(subject, hash string) map[string]any {
		return map[string]any{"spec": map[string]any{"subject": map[string]any{"kind": "ToolServerVersion", "name": subject, "hash": hash}, "state": "Approved", "approver": map[string]any{"user": "user:alice@example.invalid"}, "reason": "ok"}}
	}
	objs.put("team-a", "registryapprovals", "mine", ap("vulndb.2", hashOK))
	objs.put("team-a", "registryapprovals", "foreign-hash", ap("vulndb.2", hashBad))
	objs.put("team-a", "registryapprovals", "foreign-item", ap("other.2", hashOK))
	r := regRig(t, objs)
	_, b := r.do(t, "GET", "/api/v1/registry/toolservers/team-a/vulndb/versions", nil)
	l := decodeInto[registry.VersionList](t, b)
	states := map[string]string{}
	for _, v := range l.Items {
		states[v.Version] = v.State
	}
	if states["1"] != "unknown" || states["2"] != "Approved" {
		t.Fatalf("%s", b)
	}
	_, b = r.do(t, "GET", "/api/v1/registry/toolservers/team-a/vulndb/versions/1", nil)
	d := decodeInto[registry.VersionDetail](t, b)
	if d.State != "unknown" || d.Accepted != "unknown" || len(d.History) != 0 {
		t.Fatalf("%s", b)
	}
	_, b = r.do(t, "GET", "/api/v1/registry/toolservers/team-a/vulndb/versions/2", nil)
	d = decodeInto[registry.VersionDetail](t, b)
	if len(d.History) != 1 || d.History[0].Name != "mine" || d.Omitted != 2 {
		t.Fatalf("%s", b)
	}
}

func TestRegistryAnswersHoldNoCredentialAndNoSecretName(t *testing.T) {
	objs := &regObjs{}
	objs.put("team-a", "toolservers", "vulndb", map[string]any{"spec": map[string]any{"description": "d"}})
	objs.put("team-a", "toolserverversions", "vulndb.1", sv("vulndb", "1", "Approved", hashOK))
	r := regRig(t, objs)
	for _, p := range []string{"/api/v1/registry/toolservers?namespace=team-a", "/api/v1/registry/toolservers/team-a/vulndb", "/api/v1/registry/toolservers/team-a/vulndb/versions", "/api/v1/registry/toolservers/team-a/vulndb/versions/1"} {
		_, b := r.do(t, "GET", p, nil)
		for _, bad := range []string{"CANARY-CRED", "credential", "Authorization", "toolserver.team-a", "0123456789abcdef", "?key="} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s holds %q: %s", p, bad, b)
			}
		}
	}
}

func TestRegistryUsersAndErrorsKeepUpstreamTextOut(t *testing.T) {
	objs := &regObjs{}
	r := regRig(t, objs)
	resp, b := r.do(t, "GET", "/api/v1/registry/toolservers/team-a/missing", nil)
	if resp.StatusCode != 404 || strings.Contains(string(b), "SECRET-UPSTREAM") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	objs.put("team-a", "toolprofiles", "lookup", map[string]any{"status": map[string]any{"servedVersion": "3"}})
	objs.put("kagent", "agentdefinitions", "a1", map[string]any{"spec": map[string]any{"toolProfileRef": map[string]any{"namespace": "team-a", "name": "lookup", "version": "3"}},
		"status": map[string]any{"conditions": []any{map[string]any{"type": "RegistryCurrent", "status": "True", "reason": "Current", "message": "ok"}}}})
	resp, b = r.do(t, "GET", "/api/v1/registry/toolprofiles/team-a/lookup/versions/3/users", nil)
	u := decodeInto[registry.UserList](t, b)
	if resp.StatusCode != 200 || u.Kind != "agents" || len(u.Items) != 1 || u.Items[0].Name != "a1" || u.Items[0].Current != "True" {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if r.logs.Len() > 0 && strings.Contains(r.logs.String(), "SECRET-UPSTREAM") {
		t.Errorf("upstream text in the log")
	}
}

func TestRegistryViewerModeMayRead(t *testing.T) {
	objs := &regObjs{}
	objs.put("team-a", "toolservers", "x", map[string]any{})
	r := regRig(t, objs, func(o *rigOpt) { o.viewer = true })
	if resp, b := r.do(t, "GET", "/api/v1/registry/toolservers?namespace=team-a", nil); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}
