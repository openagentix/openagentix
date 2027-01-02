package registrygw_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/adapters/toolhive"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
)

// ADR 0033 Amendment 8 (issue 467): the clean-up is a rule every pass checks. A profile version with any taken name (a derived name held by an object that is
// not the controller's) keeps no objects of the controller. The controller deletes its own gateway by the uid its cache holds, and the cluster's garbage
// collection removes the children; a child with no owner reference to the gateway is deleted by its cached uid. A delete that fails is tried again at the
// backoff. These tests do not depend on how one attempt went: each one ends in a state the rule describes.

const (
	canary   = "CANARY-467"
	foreignA = "x.example.invalid/owner"
)

func status(code int, reason, msg string) (int, any, bool) {
	return code, map[string]any{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": code, "reason": reason, "message": msg}, true
}

// foreignAt makes an object of someone else at a name, with no labels of the controller.
func (e *env) foreignAt(plural, name string) kube.Object {
	return e.srv.Seed(plural, map[string]any{"metadata": map[string]any{"namespace": tools, "name": name, "annotations": map[string]any{foreignA: canary}}, "spec": map[string]any{"theirs": canary}})
}

func (e *env) collision() bool {
	c := cond(e.status("toolprofiles", team, "lookup"), "Ready")
	msg, _ := c["message"].(string)
	return c != nil && strings.HasPrefix(msg, "NameCollision")
}

// untouched says that the foreign object is the one that was made (same uid and generation), with its own content.
func (e *env) untouched(t *testing.T, plural, name string, before kube.Object, mark int) {
	t.Helper()
	o, ok := e.srv.Get(plural, tools, name)
	if !ok {
		t.Errorf("the foreign %s/%s is gone", plural, name)
		return
	}
	for _, f := range []string{"uid", "generation"} {
		if kube.Meta(o)[f] != kube.Meta(before)[f] {
			t.Errorf("the foreign %s/%s changed its %s: %v then %v", plural, name, f, kube.Meta(before)[f], kube.Meta(o)[f])
		}
	}
	if ann, _ := kube.Meta(o)["annotations"].(map[string]any); ann[foreignA] != canary {
		t.Errorf("the foreign %s/%s lost its annotation: %v", plural, name, kube.Meta(o)["annotations"])
	}
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method == "DELETE" && strings.HasSuffix(r.Path, "/"+plural+"/"+name) && strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			t.Errorf("the foreign %s/%s was deleted: %s %s", plural, name, r.Method, r.Path)
		}
	}
}

// ---- the delete of the gateway fails once ----

// A write is refused in the middle of a first write (somebody made the account after the read), and the one delete that would remove the gateway fails. The
// gateway must not stay: every pass finds the name taken and deletes it again, at the backoff, until it works.
func TestAFailedDeleteOfTheGatewayIsTriedAgainUntilNothingOfTheControllerStays(t *testing.T) {
	names := derivedNames(t)
	e := newEnv(t, bigCaps)
	sa, gwn := names["serviceaccounts"], names["virtualmcpservers"]
	var first, del atomic.Int32
	var foreign atomic.Value
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && !r.DryRun() && strings.HasSuffix(r.Path, "/serviceaccounts/"+sa) {
			if first.Add(1) == 1 {
				foreign.Store(e.foreignAt("serviceaccounts", sa))
			}
			return status(403, "Forbidden", "x")
		}
		if r.Method == "DELETE" && strings.HasSuffix(r.Path, "/virtualmcpservers/"+gwn) && del.Add(1) == 1 {
			return status(500, "InternalError", "x")
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	until(t, "the name is said to be taken", e.collision)
	until(t, "nothing of the controller is left", func() bool { return len(e.ownedObjects()) == 0 && !e.has(gwn) })
	if n := e.requestsOnKind("DELETE", "virtualmcpservers", gwn); n < 2 {
		t.Errorf("the gateway was deleted %d times: the failed delete was not tried again", n)
	}
	e.untouched(t, "serviceaccounts", sa, foreign.Load().(kube.Object), 0)
}

// ---- a child is replaced by a foreign object in steady state ----

// The served gateway is complete. One child is deleted and an object of someone else is made at its name. The gateway and every other child go, the foreign
// object is not touched, and when it is removed the gateway is made again.
func TestAChildReplacedByAForeignObjectInSteadyStateLeavesNoObjectOfTheControllerAndTheGatewayReturnsWhenTheNameIsFree(t *testing.T) {
	for _, victim := range []string{"serviceaccounts", "mcpexternalauthconfigs", "rolebindings", "mcpgroups"} {
		victim := victim
		t.Run(victim, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			server, h := e.scene("lookup")
			e.publishApproved("lookup", "1", server, h)
			e.start()
			gw := e.gateway("lookup", "1")
			until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
			e.report(gw, true)
			until(t, "served", func() bool { return e.served("lookup") == "1" })
			name := kube.Meta(e.srv.List(victim, tools)[0]).String("name")
			r := kube.Resource{Group: "toolhive.stacklok.dev", Version: "v1beta1", Plural: victim, Kind: "X", Namespaced: true}
			switch victim {
			case "serviceaccounts":
				r = kube.Resource{Version: "v1", Plural: victim, Kind: "ServiceAccount", Namespaced: true}
			case "rolebindings":
				r = kube.Resource{Group: "rbac.authorization.k8s.io", Version: "v1", Plural: victim, Kind: "RoleBinding", Namespaced: true}
			}
			if err := e.cl.Delete(t.Context(), r, tools, name); err != nil {
				t.Fatal(err)
			}
			foreign := e.foreignAt(victim, name)
			mark := len(e.srv.Requests())
			until(t, "the name is said to be taken", e.collision)
			until(t, "no object of the controller is left", func() bool { return len(e.ownedObjects()) == 0 && !e.has(gw) })
			time.Sleep(200 * time.Millisecond)
			if o := e.ownedObjects(); len(o) != 0 {
				t.Errorf("objects of the controller are left: %v", o)
			}
			e.untouched(t, victim, name, foreign, mark)
			// the name is freed: the gateway is made again, all seven, and it is sealed
			if err := e.cl.Delete(t.Context(), r, tools, name); err != nil {
				t.Fatal(err)
			}
			until(t, "the gateway is back and sealed", func() bool {
				o, _ := e.srv.Get("virtualmcpservers", tools, gw)
				return sealed(o) && len(e.ownedObjects()) == 7
			})
		})
	}
}

// Only the children that name the gateway as their owner are left to the cluster's garbage collection. A child with no owner reference is deleted by the uid
// the cache holds, with the uid as a precondition, and the gateway too.
func TestChildrenWithoutAnOwnerReferenceAreDeletedByUidAndTheOthersAreLeftToTheGarbageCollector(t *testing.T) {
	e := newEnv(t, bigCaps)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed", func() bool { o, _ := e.srv.Get("virtualmcpservers", tools, gw); return sealed(o) })
	gwObj, _ := e.srv.Get("virtualmcpservers", tools, gw)
	gwUID := kube.Meta(gwObj).String("uid")
	entry := kube.Meta(e.srv.List("mcpserverentries", tools)[0]).String("name")
	e.srv.Modify("mcpserverentries", tools, entry, func(o kubetest.Object) { delete(o["metadata"].(map[string]any), "ownerReferences") })
	entryObj, _ := e.srv.Get("mcpserverentries", tools, entry)
	entryUID := kube.Meta(entryObj).String("uid")
	sa := kube.Meta(e.srv.List("serviceaccounts", tools)[0]).String("name")
	mark := len(e.srv.Requests())
	if err := e.cl.Delete(t.Context(), kube.Resource{Version: "v1", Plural: "serviceaccounts", Kind: "ServiceAccount", Namespaced: true}, tools, sa); err != nil {
		t.Fatal(err)
	}
	e.foreignAt("serviceaccounts", sa)
	until(t, "no object of the controller is left", func() bool { return len(e.ownedObjects()) == 0 && !e.has(gw) })
	direct := map[string]string{}
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method == "DELETE" && strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			parts := strings.Split(r.Path, "/")
			direct[parts[len(parts)-2]] = string(r.Body)
		}
	}
	if b := direct["virtualmcpservers"]; !strings.Contains(b, gwUID) {
		t.Errorf("the gateway was not deleted with its uid as a precondition: %q", b)
	}
	if b := direct["mcpserverentries"]; !strings.Contains(b, entryUID) {
		t.Errorf("the child without an owner reference was not deleted by its uid: %q", b)
	}
	for _, plural := range []string{"mcpgroups", "mcpexternalauthconfigs", "rolebindings", "networkpolicies"} {
		if b, ok := direct[plural]; ok {
			t.Errorf("%s has an owner reference to the gateway, and the garbage collector removes it: the controller deleted it too (%q)", plural, b)
		}
	}
}

// ---- a cancelled pass, a restart in the middle ----

// holdDelete blocks a delete until the context of the pass is cancelled (the process stops in the middle of the clean-up).
type holdDelete struct {
	*kube.Client
	inside atomic.Int32
}

func (h *holdDelete) DeleteUID(ctx context.Context, r kube.Resource, ns, name, uid string) error {
	h.inside.Add(1)
	<-ctx.Done()
	return ctx.Err()
}

// The process stops while the clean-up of a taken name is in flight, and a new process starts over the same cluster with no memory of the old one. The new
// process finds the name taken again and finishes the clean-up.
func TestACleanUpThatWasCancelledIsFinishedByTheNextProcess(t *testing.T) {
	names := derivedNames(t)
	e := newEnv(t, bigCaps)
	hold := &holdDelete{Client: e.plainClient()}
	e.restart(hold, nil)
	sa := names["serviceaccounts"]
	var first atomic.Int32
	var foreign atomic.Value
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && !r.DryRun() && strings.HasSuffix(r.Path, "/serviceaccounts/"+sa) && first.Add(1) == 1 {
			foreign.Store(e.foreignAt("serviceaccounts", sa))
			return status(403, "Forbidden", "x")
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	until(t, "the clean-up is in flight", func() bool { return hold.inside.Load() > 0 })
	if len(e.ownedObjects()) == 0 {
		t.Fatal("control: nothing of the controller was made, so the test shows nothing")
	}
	e.stop()
	if len(e.ownedObjects()) == 0 {
		t.Fatal("control: the cancelled clean-up must have left the objects (it was blocked)")
	}
	e.restart(e.cl, nil)
	e.start()
	until(t, "nothing of the controller is left", func() bool { return len(e.ownedObjects()) == 0 })
	e.untouched(t, "serviceaccounts", sa, foreign.Load().(kube.Object), 0)
}

// ---- the request rate ----

// While a name stays taken and every delete fails, the controller sends about one pass of reads and one delete for each backoff, and nothing else.
func TestTheRequestRateOfACleanUpThatKeepsFailingIsBoundedByTheBackoff(t *testing.T) {
	names := derivedNames(t)
	e := newEnv(t, bigCaps)
	sa, gwn := names["serviceaccounts"], names["virtualmcpservers"]
	var first atomic.Int32
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && !r.DryRun() && strings.HasSuffix(r.Path, "/serviceaccounts/"+sa) && first.Add(1) == 1 {
			e.foreignAt("serviceaccounts", sa)
			return status(403, "Forbidden", "x")
		}
		if r.Method == "DELETE" {
			return status(500, "InternalError", "x")
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	until(t, "the name is said to be taken", e.collision)
	until(t, "a delete was tried", func() bool { return e.requestsOnKind("DELETE", "virtualmcpservers", gwn) > 0 })
	mark := len(e.srv.Requests())
	began := time.Now()
	time.Sleep(800 * time.Millisecond) // 40 backoffs of 20 ms
	tries := int(time.Since(began)/(20*time.Millisecond)) + 2
	n, dels := 0, 0
	for _, r := range e.srv.Requests()[mark:] {
		if strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			n++
			if r.Method == "DELETE" {
				dels++
			}
		}
	}
	if dels < 3 {
		t.Errorf("only %d deletes in %d backoffs: a failed delete is not tried again", dels, tries)
	}
	if dels > tries {
		t.Errorf("%d deletes in %d backoffs", dels, tries)
	}
	// one pass reads the unknown names (at most seven) and sends one delete: no pass may cost more
	if n > tries*9 {
		t.Errorf("%d requests to the tools namespace in %d backoffs, more than 9 for each", n, tries)
	}
}

// The race path: the check accepted the render and the real write of one object is refused after that (the guard changed between the two requests, or the
// object was made at that moment). A gateway that was never complete is removed again, as before (Amendment 8), the writes that this makes start passes through
// the watch, and a pass must not write again before the wait has passed: the count of writes follows the growing wait, not the speed of the events.
func TestTheRequestRateOfARealWriteThatIsRefusedAfterAnAcceptedCheckIsBoundedByTheGrowingWait(t *testing.T) {
	names := derivedNames(t)
	e := newEnv(t, bigCaps)
	np, gwn := names["networkpolicies"], names["virtualmcpservers"]
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if r.Method == "PATCH" && !r.DryRun() && strings.HasSuffix(r.Path, "/networkpolicies/"+np) {
			return status(422, "Invalid", "x")
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	until(t, "the reason is RenderRefused", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
	mark := len(e.srv.Requests())
	began := time.Now()
	time.Sleep(1200 * time.Millisecond)
	// the waits are 20, 40, 80 and then 160 ms (testMaxBackoff)
	tries := 3 + int((time.Since(began)-140*time.Millisecond)/testMaxBackoff) + 2
	gwWrites, n := 0, 0
	for _, r := range e.srv.Requests()[mark:] {
		if strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			n++
			if r.Method == "PATCH" && !r.DryRun() && strings.HasSuffix(r.Path, "/virtualmcpservers/"+gwn) {
				gwWrites++
			}
		}
	}
	if gwWrites < 3 {
		t.Errorf("only %d writes of the gateway in %d tries: the control shows nothing (the render is not tried again)", gwWrites, tries)
	}
	// one try writes the gateway once (no seal is written: the refusal comes first), and reads and deletes a few objects
	if gwWrites > tries {
		t.Errorf("%d writes of the gateway in %d tries", gwWrites, tries)
	}
	if n > tries*50 {
		t.Errorf("%d requests to the tools namespace in %d tries", n, tries)
	}
}

// ---- a stored served version is a hint ----

// Version 2 is served, and the gateway of version 1 is gone. The stored status says version 1 (a status write was lost before a crash), version 2 is not ready
// after the restart. The stored word makes no gateway for version 1, not in the first pass and not in any later pass.
func TestAStoredServedVersionNeverMakesAGatewayAfterARestart(t *testing.T) {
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
	e.report(g2, false)
	e.srv.Modify("toolprofiles", team, "lookup", func(o kubetest.Object) { o["status"].(map[string]any)["servedVersion"] = "1" })
	mark := len(e.srv.Requests())
	e.restart(e.cl, nil)
	e.start()
	stays(t, "no gateway for the version the stored status names", 1500*time.Millisecond, func() bool { return !e.has(g1) })
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method != "GET" && strings.Contains(r.Path, g1) {
			t.Errorf("a write for the gateway of the stored served version: %s %s", r.Method, r.Path)
		}
	}
	if !e.has(g2) {
		t.Errorf("the gateway of version 2 is gone")
	}
}

// ---- the reason of a refusal that the render causes ----

func (e *env) reason() (reason, msg string) {
	_, r, m := e.ready("lookup")
	return r, m
}

func denied(policy, sentence string) string {
	return "admission webhook: ValidatingAdmissionPolicy '" + policy + "' with binding '" + policy + "' denied request: " + sentence
}

// A 403 or a 422 that the render causes (the chart's own policy refuses a field of the render, a schema changed upstream, a right is missing) is not a name
// that is taken: the reason is RenderRefused, the message holds the chart's own sentence when the API server gave one and no other text of the API server's.
func TestARefusalThatTheRenderCausesHasItsOwnReasonAndTheChartsOwnSentence(t *testing.T) {
	sentences := kube.ChartDenials()
	var sentence string
	for _, s := range sentences {
		if strings.HasPrefix(s, "NetworkPolicy: ingress only") {
			sentence = s
		}
	}
	if sentence == "" {
		t.Fatal("the chart's sentence of the network policy is not in denials.txt")
	}
	names := derivedNames(t)
	np := names["networkpolicies"]
	for name, c := range map[string]struct {
		code     int
		reason   string
		message  string
		contains string
	}{
		"422 with the sentence of the chart":     {422, "Invalid", denied("openagentix-control-plane-guard-registry-gateway", sentence), sentence},
		"403 with the sentence of the chart":     {403, "Forbidden", denied("openagentix-control-plane-guard-registry-gateway", sentence), sentence},
		"403 from the RBAC, nothing to repeat":   {403, "Forbidden", "networkpolicies is forbidden: User \"system:serviceaccount:x:y\" cannot patch " + canary, "the cluster refused"},
		"422 from the schema, nothing to repeat": {422, "Invalid", "spec.ingress: Invalid value: " + canary, "the cluster refused"},
	} {
		c := c
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
				if r.Method == "PATCH" && strings.HasSuffix(r.Path, "/networkpolicies/"+np) {
					return status(c.code, c.reason, c.message)
				}
				return 0, nil, false
			}
			server, h := e.scene("lookup")
			e.publishApproved("lookup", "1", server, h)
			e.start()
			until(t, "the reason is RenderRefused", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
			_, msg := e.reason()
			if !strings.Contains(msg, c.contains) {
				t.Errorf("the message lacks %q: %q", c.contains, msg)
			}
			if strings.Contains(msg, canary) || strings.Contains(msg, "system:serviceaccount") {
				t.Errorf("the message repeats text of the API server that is not the chart's own: %q", msg)
			}
			if strings.HasPrefix(msg, "NameCollision") {
				t.Errorf("a refusal of the render is reported as a taken name: %q", msg)
			}
			// the check found it: nothing was written, so there is nothing to delete, and nothing is written or deleted while the refusal lasts
			if !strings.Contains(msg, "Nothing was written") {
				t.Errorf("the message does not say that nothing was written: %q", msg)
			}
			stays(t, "nothing is written or deleted", 300*time.Millisecond, func() bool { return e.realWrites(0) == 0 })
		})
	}
}

// Control: the same two codes are a name that is taken when the API server says so (409 at the name, or the chart's sentence that refuses to take an object
// that the controller did not make). No object of someone else is made in this test, so the refusal alone says it: the first thing the status says is
// NameCollision, never RenderRefused.
func TestARefusalBecauseANameIsTakenStaysNameCollision(t *testing.T) {
	var takes string
	for _, s := range kube.ChartDenials() {
		if strings.HasPrefix(s, "a gateway object: an update may not change a label") {
			takes = s
		}
	}
	if takes == "" {
		t.Fatal("the chart's sentence about taking an object is not in denials.txt")
	}
	names := derivedNames(t)
	sa := names["serviceaccounts"]
	for name, c := range map[string]struct {
		code    int
		reason  string
		message string
	}{
		"409":                   {409, "AlreadyExists", "serviceaccounts \"x\" already exists"},
		"422 with the sentence": {422, "Invalid", denied("openagentix-control-plane-guard-registry-gateway", takes)},
		"403 with the sentence": {403, "Forbidden", denied("openagentix-control-plane-guard-registry-gateway", takes)},
	} {
		c := c
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, bigCaps)
			var first atomic.Int32
			e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
				if r.Method == "PATCH" && !r.DryRun() && strings.HasSuffix(r.Path, "/serviceaccounts/"+sa) && first.Add(1) == 1 {
					return status(c.code, c.reason, c.message)
				}
				return 0, nil, false
			}
			server, h := e.scene("lookup")
			e.publishApproved("lookup", "1", server, h)
			e.start()
			until(t, "the refusal is reported", func() bool { r, m := e.reason(); return r == "RenderRefused" || strings.HasPrefix(m, "NameCollision") })
			r, msg := e.reason()
			if r != "NotRendered" || !strings.HasPrefix(msg, "NameCollision") {
				t.Errorf("a name that is taken is reported as %s: %q", r, msg)
			}
			// the taken name is the one of a child (the account): the sentence says "a name", names no object, and does not say that nothing was changed
			if strings.Contains(msg, sa) || strings.Contains(msg, e.gateway("lookup", "1")) {
				t.Errorf("the message names an object: %q", msg)
			}
			if strings.Contains(msg, "nothing of it was changed") || strings.Contains(msg, "Amendment 7") {
				t.Errorf("the message says what is not true or points to the wrong record: %q", msg)
			}
			if !strings.Contains(msg, "keeps no objects for this version until the name is free (ADR 0033 Amendment 8)") {
				t.Errorf("the message does not say that the controller keeps no objects for the version: %q", msg)
			}
		})
	}
}

// the chart sentence the controller tells a taken name from a refusal by must be one the chart has (the guard test checks denials.txt against the chart)
func TestTheSentenceThatMeansATakenNameIsInTheListOfChartSentences(t *testing.T) {
	raw, _ := json.Marshal(kube.ChartDenials())
	if !strings.Contains(string(raw), "a gateway object: an update may not change a label or the registry namespace, profile or version, and may not take an object that does not carry the labels already") {
		t.Fatalf("not in the list: %s", raw)
	}
}

// A render that the cluster refuses does not take down a gateway that is complete and up: the clean-up is for a taken name, and for a gateway that never was complete.
// The catalog changes (a peer is added) so that the render changes; the cluster refuses the write of the network policy; the sealed gateway, as it was, and all its
// children stay, nothing is deleted, and the profile says RenderRefused.
func TestARefusedRenderOfAChangedVersionKeepsTheCompleteGatewayThatIsUp(t *testing.T) {
	names := derivedNames(t)
	np := names["networkpolicies"]
	e := newEnv(t, bigCaps)
	var refuse atomic.Bool
	e.srv.Intercept = func(r kubetest.Request) (int, any, bool) {
		if refuse.Load() && r.Method == "PATCH" && strings.HasSuffix(r.Path, "/networkpolicies/"+np) {
			return status(422, "Invalid", "spec.ingress: Invalid value")
		}
		return 0, nil, false
	}
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "sealed with all seven objects", func() bool {
		o, _ := e.srv.Get("virtualmcpservers", tools, gw)
		return sealed(o) && len(e.srv.List("networkpolicies", tools)) == 1 && len(e.srv.List("serviceaccounts", tools)) == 1
	})
	first, _ := e.srv.Get("virtualmcpservers", tools, gw)
	firstSeal := first["metadata"].(map[string]any)["annotations"].(map[string]any)["openagentix.io/registry-render"]
	mark := len(e.srv.Requests())
	refuse.Store(true)
	cat := adapterCatalog()
	cat.Tools.Toolhive.RegistryGateways.Peers = append(cat.Tools.Toolhive.RegistryGateways.Peers, cat.Tools.Toolhive.RegistryGateways.Peers[0])
	cat.Tools.Toolhive.RegistryGateways.Peers[1].Namespace = "kagent"
	e.stop()
	e.restart(e.cl, toolhive.New(cat))
	e.start()
	until(t, "the refusal is reported", func() bool { r, _ := e.reason(); return r == "RenderRefused" })
	stays(t, "the complete gateway and its children stay, as they were, while the render is refused", 1500*time.Millisecond, func() bool {
		o, ok := e.srv.Get("virtualmcpservers", tools, gw)
		if !ok || !sealed(o) || o["metadata"].(map[string]any)["annotations"].(map[string]any)["openagentix.io/registry-render"] != firstSeal {
			return false
		}
		return len(e.srv.List("networkpolicies", tools)) == 1 && len(e.srv.List("serviceaccounts", tools)) == 1
	})
	for _, r := range e.srv.Requests()[mark:] {
		if r.Method == "DELETE" && strings.Contains(r.Path, "/namespaces/"+tools+"/") {
			t.Errorf("a delete in the tools namespace after a refused render of a complete gateway: %s", r.Path)
		}
	}
	// the check refused the changed render: no write of any kind reached the tools namespace, and the gateway has the uid it had
	if n := e.realWrites(mark); n != 0 {
		t.Errorf("%d writes in the tools namespace after the check refused the changed render", n)
	}
	if o, _ := e.srv.Get("virtualmcpservers", tools, gw); kube.Meta(o)["uid"] != kube.Meta(first)["uid"] {
		t.Errorf("the gateway has another uid")
	}
}
