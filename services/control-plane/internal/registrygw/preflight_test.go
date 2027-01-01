package registrygw_test

import (
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
)

// Round 3 (ADR 0033 Amendment 7, point 10): nothing is written for a profile version until all of its derived names are known to be free or the controller's own.
// The names are read from the API server by name (not from the label-selected cache). The objects are then written by server-side apply.

var sevenKinds = []string{"virtualmcpservers", "mcpgroups", "mcpserverentries", "mcpexternalauthconfigs", "serviceaccounts", "rolebindings", "networkpolicies"}

// derivedNames returns one derived name of each of the seven kinds for the profile "lookup" version 1 of the test scene.
func derivedNames(t *testing.T) map[string]string {
	t.Helper()
	names := map[string]string{}
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
	for _, p := range sevenKinds {
		l := e.srv.List(p, tools)
		if len(l) == 0 {
			t.Fatalf("no %s in the first run", p)
		}
		names[p] = kube.Meta(l[0]).String("name")
	}
	e.stop()
	return names
}

// toolsWrites lists the requests that change something in the tools namespace, after the first mark requests.
func (e *env) toolsWrites(mark int) []string {
	var out []string
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method != "GET" && strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			out = append(out, r.Method+" "+r.Path)
		}
	}
	return out
}

// nameReads counts the GET requests that read one kind by name (a field selector on metadata.name, no label selector).
func (e *env) nameReads(plural, name string) int {
	n := 0
	for _, r := range e.srv.Requests() {
		if r.Method != "GET" || !strings.HasSuffix(r.Path, "/namespaces/"+tools+"/"+plural) {
			continue
		}
		q, _ := url.ParseQuery(r.Query)
		if q.Get("fieldSelector") == "metadata.name="+name && q.Get("labelSelector") == "" && q.Get("watch") == "" {
			n++
		}
	}
	return n
}

func (e *env) ownedObjects() []string {
	var out []string
	for _, p := range sevenKinds {
		for _, o := range e.srv.List(p, tools) {
			if lb, _ := kube.Meta(o)["labels"].(map[string]any); lb["openagentix.io/registry-gateway"] != nil {
				out = append(out, p+"/"+kube.Meta(o).String("name"))
			}
		}
	}
	return out
}

// A foreign object at any one of the seven derived names: the controller writes nothing at all for the version (no create, no apply, no delete, in any kind),
// so that nothing of its own is left that refers to the foreign object. The name is read again at the backoff only.
func TestNothingIsWrittenForAVersionWhileAnyOfItsSevenNamesIsTaken(t *testing.T) {
	for plural, name := range derivedNames(t) {
		plural, name := plural, name
		t.Run(plural, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			e.srv.Seed(plural, map[string]any{"metadata": map[string]any{"namespace": tools, "name": name, "annotations": map[string]any{"x.example.invalid/owner": "CANARY-re461c"}},
				"spec": map[string]any{"theirs": "CANARY-re461c"}})
			server, h := e.scene("lookup")
			e.publishApproved("lookup", "1", server, h)
			mark := len(e.srv.Requests())
			e.start()
			until(t, "the profile says why", func() bool {
				c := cond(e.status("toolprofiles", team, "lookup"), "Ready")
				msg, _ := c["message"].(string)
				return c != nil && c["reason"] == "NotRendered" && strings.HasPrefix(msg, "NameCollision")
			})
			began := time.Now()
			reads0 := e.nameReads(plural, name)
			time.Sleep(600 * time.Millisecond)
			if w := e.toolsWrites(mark); len(w) != 0 {
				t.Errorf("writes for a version whose name is taken: %v", w)
			}
			if o := e.ownedObjects(); len(o) != 0 {
				t.Errorf("objects of the controller are left: %v", o)
			}
			if e.nameReads(plural, name) == 0 {
				t.Errorf("the name was never read from the API server by name")
			}
			// 600 ms at a 20 ms backoff is about 30 tries: a hot loop would be hundreds
			if n := e.nameReads(plural, name) - reads0; n > 45 {
				t.Errorf("%d reads of the taken name in %v", n, time.Since(began))
			}
			o, _ := e.srv.Get(plural, tools, name)
			if o["spec"].(map[string]any)["theirs"] != "CANARY-re461c" {
				t.Errorf("the foreign object was changed: %v", o)
			}
			if e.served("lookup") != "" {
				t.Errorf("a version was served: %q", e.served("lookup"))
			}
		})
	}
}

// On a clear run every one of the seven names is read by name before the first write, and the objects are made by apply (a PATCH with the apply content type
// under the controller's field manager), never by a create: a field that a create wrote is never removed by a later apply.
func TestEverySevenNamesAreReadBeforeTheFirstWriteAndTheObjectsAreMadeByApply(t *testing.T) {
	names := derivedNames(t)
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
	reqs := e.srv.Requests()
	first := -1
	for i, r := range reqs {
		if r.Method != "GET" && strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			first = i
			break
		}
	}
	if first < 0 {
		t.Fatal("no write")
	}
	for plural, name := range names {
		read := -1
		for i, r := range reqs[:first] {
			q, _ := url.ParseQuery(r.Query)
			if r.Method == "GET" && strings.HasSuffix(r.Path, "/namespaces/"+tools+"/"+plural) && q.Get("fieldSelector") == "metadata.name="+name && q.Get("labelSelector") == "" {
				read = i
			}
		}
		if read < 0 {
			t.Errorf("%s/%s was not read by name before the first write (request %d)", plural, name, first)
		}
	}
	for _, r := range reqs {
		if !strings.Contains(r.Path, "/namespaces/"+tools+"/") || r.Method == "GET" {
			continue
		}
		q, _ := url.ParseQuery(r.Query)
		if r.Method != "PATCH" || !strings.HasPrefix(r.ContentType, "application/apply-patch") || q.Get("fieldManager") != "openagentix-control-plane" {
			t.Errorf("a write that is not a server-side apply of the controller: %s %s %s", r.Method, r.Path, r.ContentType)
		}
	}
}

// A write that is refused in the middle of a first write (the name was taken after the read): what this pass made is deleted, by uid, and nothing of the
// controller's stays linked to the foreign object. The foreign object is never written. Each of the seven kinds is the one that is refused in turn.
func TestARefusedWriteInTheMiddleRemovesWhatThePassMadeForEachOfTheSevenKinds(t *testing.T) {
	for plural, name := range derivedNames(t) {
		plural, name := plural, name
		t.Run(plural, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			var refused atomic.Int32
			e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
				if r.Method == "PATCH" && strings.HasSuffix(r.Path, "/namespaces/"+tools+"/"+plural+"/"+name) && refused.Add(1) == 1 {
					// somebody made the object between the read and the write
					e.srv.Seed(plural, map[string]any{"metadata": map[string]any{"namespace": tools, "name": name}, "spec": map[string]any{"theirs": "CANARY-re461c"}})
					return 422, map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": 422, "reason": "Invalid", "message": "a refusal"}, true
				}
				return 0, nil, false
			}
			server, h := e.scene("lookup")
			e.publishApproved("lookup", "1", server, h)
			e.start()
			until(t, "the profile says why", func() bool {
				c := cond(e.status("toolprofiles", team, "lookup"), "Ready")
				msg, _ := c["message"].(string)
				return c != nil && c["reason"] == "NotRendered" && strings.HasPrefix(msg, "NameCollision")
			})
			until(t, "what the pass made is gone", func() bool { return len(e.ownedObjects()) == 0 })
			time.Sleep(300 * time.Millisecond)
			if o := e.ownedObjects(); len(o) != 0 {
				t.Errorf("objects of the controller are left: %v", o)
			}
			if n := e.requestsOnKind("PATCH", plural, name); n != 1 {
				t.Errorf("%d writes to the name that was refused: only the one that was refused is allowed", n)
			}
			for _, m := range []string{"PUT", "DELETE", "POST"} {
				if n := e.requestsOnKind(m, plural, name); n != 0 {
					t.Errorf("%s of the foreign object: %d", m, n)
				}
			}
			if o, _ := e.srv.Get(plural, tools, name); o["spec"].(map[string]any)["theirs"] != "CANARY-re461c" {
				t.Errorf("the foreign object was changed: %v", o)
			}
		})
	}
}

// A sealed gateway whose child is gone and whose name is now taken: the name is read before the child is written again, and nothing is written over it.
func TestAMissingChildOfASealedGatewayIsReadByNameAndNeverWrittenOverAForeignObject(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
	sa := kube.Meta(e.srv.List("serviceaccounts", tools)[0]).String("name")
	e.cl.Delete(t.Context(), kube.Resource{Version: "v1", Plural: "serviceaccounts", Kind: "ServiceAccount", Namespaced: true}, tools, sa)
	e.srv.Seed("serviceaccounts", map[string]any{"metadata": map[string]any{"namespace": tools, "name": sa}, "automountServiceAccountToken": true})
	mark := len(e.srv.Requests())
	until(t, "the name was read", func() bool { return e.nameReads("serviceaccounts", sa) > 0 })
	time.Sleep(400 * time.Millisecond)
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method != "GET" && strings.HasSuffix(r.Path, "/serviceaccounts/"+sa) {
			t.Errorf("a write to the foreign account: %s %s", r.Method, r.Path)
		}
	}
	if o, _ := e.srv.Get("serviceaccounts", tools, sa); o["automountServiceAccountToken"] != true {
		t.Errorf("the foreign account was changed: %v", o)
	}
}
