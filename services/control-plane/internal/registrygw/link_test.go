package registrygw_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// fakeLink is a runtime's link: one object for each gateway, in the agents namespace.
type fakeLink struct{ timeout string }

var remoteServers = kube.Resource{Group: "example.dev", Version: "v1", Plural: "remoteservers", Kind: "RemoteServer", Namespaced: true}

func (fakeLink) LinkResource() kube.Resource { return remoteServers }
func (f fakeLink) LinkSpec(url, audience string) map[string]any {
	return map[string]any{"url": url, "audience": audience, "timeout": f.timeout}
}

func linkedEnv(t *testing.T) *env {
	t.Helper()
	return newEnvLinked(t, bigCaps, nil, &fakeLink{timeout: "60s"})
}

func (e *env) links() []kubetest.Object { return e.srv.List("remoteservers", agents) }

func (e *env) linkWrites() (real, dry int) {
	for _, r := range e.srv.Requests() {
		if r.Method == "PATCH" && strings.Contains(r.Path, "/remoteservers/") {
			if !strings.Contains(r.Path, "/namespaces/"+agents+"/") {
				e.t.Fatalf("a link written outside the agents namespace: %s", r.Path)
			}
			if r.DryRun() {
				dry++
			} else {
				real++
			}
		}
	}
	return
}

// Each gateway gets one link in the agents namespace, named as the gateway, with the identity of the gateway, no owner, and a URL that names the gateway's
// own Service in the tools namespace.
func TestEachGatewayGetsALinkInTheAgentsNamespace(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the link", func() bool { return len(e.links()) == 1 })
	l := e.links()[0]
	m := l["metadata"].(map[string]any)
	if m["name"] != gw || m["namespace"] != agents {
		t.Fatalf("%v", m)
	}
	lb, an := m["labels"].(map[string]any), m["annotations"].(map[string]any)
	if lb["app.kubernetes.io/managed-by"] != "openagentix-control-plane" || lb["openagentix.io/registry-gateway"] != gw ||
		an["openagentix.io/registry-namespace"] != team || an["openagentix.io/registry-profile"] != "lookup" || an["openagentix.io/registry-version"] != "1" {
		t.Fatalf("identity: %v %v", lb, an)
	}
	if refs, _ := m["ownerReferences"].([]any); len(refs) != 0 {
		t.Fatalf("a link cannot name an owner in another namespace: %v", refs)
	}
	spec := l["spec"].(map[string]any)
	if spec["url"] != "http://vmcp-"+gw+"."+tools+".svc.cluster.local:4483/mcp" || spec["audience"] != gw {
		t.Fatalf("spec %v", spec)
	}
	// the check before the write: a dry run of the link went before its real write
	real, dry := e.linkWrites()
	if dry < 1 || real < 1 {
		t.Fatalf("real %d dry %d", real, dry)
	}
	// what the linker reads: not ready until the gateway reports, then ready with its tool names
	if f, ok := e.rec.Gateway(gw); !ok || f.Ready || f.Profile != "lookup" || f.Version != "1" || f.Namespace != team {
		t.Fatalf("%+v %v", f, ok)
	}
	e.report(gw, true)
	until(t, "ready for the linker", func() bool {
		f, ok := e.rec.Gateway(gw)
		return ok && f.Ready && len(f.Tools) == 1 && strings.HasSuffix(f.Tools[0], "_q") && f.Hash != ""
	})
}

// A gateway that goes takes its link with it; the link is deleted by its uid (it has no owner, so nothing else would remove it).
func TestTheLinkGoesWithItsGateway(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	name := e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the link", func() bool { return len(e.links()) == 1 })
	e.approve(team, "ap-retire", "ToolProfileVersion", name, "", "Retired")
	until(t, "the gateway is gone", func() bool { return !e.has(gw) })
	until(t, "the link is gone", func() bool { return len(e.links()) == 0 })
	dels := e.srv.Matching("DELETE", "/remoteservers/")
	if len(dels) != 1 || !strings.Contains(string(dels[0].Body), "preconditions") {
		t.Fatalf("the link is deleted once, with the uid as a precondition: %+v", dels)
	}
}

// A link with no gateway (a crash, or a hand delete of the gateway) is found at the start and removed; an object at that name that the controller did not
// make is never deleted.
func TestAnOrphanLinkIsRemovedAtStartAndAForeignOneIsKept(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	orphan := e.gateway("lookup", "9")
	e.srv.Seed("remoteservers", map[string]any{"metadata": map[string]any{"namespace": agents, "name": orphan,
		"labels":      map[string]any{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": orphan},
		"annotations": map[string]any{"openagentix.io/registry-namespace": team, "openagentix.io/registry-profile": "lookup", "openagentix.io/registry-version": "9"}},
		"spec": map[string]any{"url": "http://x"}})
	e.srv.Seed("remoteservers", map[string]any{"metadata": map[string]any{"namespace": agents, "name": "somebody-elses"}, "spec": map[string]any{"url": "http://y"}})
	e.start()
	until(t, "the orphan is gone", func() bool { _, ok := e.srv.Get("remoteservers", agents, orphan); return !ok })
	until(t, "the gateway of version 1 has its link", func() bool { _, ok := e.srv.Get("remoteservers", agents, e.gateway("lookup", "1")); return ok })
	if _, ok := e.srv.Get("remoteservers", agents, "somebody-elses"); !ok {
		t.Fatal("an object the controller did not make was deleted")
	}
}

// A name of a link that is taken by an object the controller did not make: nothing is written over it, and the version is not rendered (NameCollision).
func TestATakenLinkNameIsNeverWrittenOver(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	gw := e.gateway("lookup", "1")
	e.srv.Seed("remoteservers", map[string]any{"metadata": map[string]any{"namespace": agents, "name": gw}, "spec": map[string]any{"url": "http://theirs"}})
	e.start()
	until(t, "the profile says the name is taken", func() bool {
		_, r, m := e.ready("lookup")
		return r == "NotRendered" && strings.Contains(m, "NameCollision")
	})
	o, _ := e.srv.Get("remoteservers", agents, gw)
	if o["spec"].(map[string]any)["url"] != "http://theirs" {
		t.Fatal("the object of another was written over")
	}
	if e.has(gw) {
		t.Fatal("a gateway was written although a name of it is taken")
	}
}

// A version that an agent needs keeps a gateway although the profile serves another; when nobody needs it, it goes.
func TestANeededVersionKeepsItsGateway(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 := e.gateway("lookup", "1")
	until(t, "gateway 1", func() bool { return e.has(g1) })
	e.report(g1, true)
	until(t, "served 1", func() bool { return e.served("lookup") == "1" })
	e.publishApproved("lookup", "2", server, h)
	g2 := e.gateway("lookup", "2")
	until(t, "gateway 2", func() bool { return e.has(g2) })
	e.report(g2, true)
	until(t, "served 2", func() bool { return e.served("lookup") == "2" })
	until(t, "gateway 1 goes: nobody needs it and it is not served", func() bool { return !e.has(g1) })
	until(t, "its link goes", func() bool { _, ok := e.srv.Get("remoteservers", agents, g1); return !ok })
	// an agent needs version 1: its gateway (and link) come back
	e.rec.Need("agents/a1", team, "lookup", "1")
	until(t, "gateway 1 again", func() bool { return e.has(g1) })
	until(t, "link 1 again", func() bool { _, ok := e.srv.Get("remoteservers", agents, g1); return ok })
	e.rec.Release("agents/a1")
	until(t, "gateway 1 goes again", func() bool { return !e.has(g1) })
	until(t, "link 1 goes again", func() bool { _, ok := e.srv.Get("remoteservers", agents, g1); return !ok })
}

// A need never brings back a version that was retired: the need is a request, and the decision logic says whether the version may run.
func TestANeedNeverRendersARetiredVersion(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	name := e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 := e.gateway("lookup", "1")
	until(t, "gateway 1", func() bool { return e.has(g1) })
	e.approve(team, "ap-retire", "ToolProfileVersion", name, "", "Retired")
	until(t, "gateway 1 is gone", func() bool { return !e.has(g1) })
	until(t, "its link is gone", func() bool { return len(e.links()) == 0 })
	e.rec.Need("agents/a1", team, "lookup", "1")
	stays(t, "no gateway for a retired version, whatever an agent says", 400_000_000, func() bool { return !e.has(g1) && len(e.links()) == 0 })
}

// A changed link spec writes the gateway and its link again.
func TestAChangedLinkIsWrittenAgain(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	gw := e.gateway("lookup", "1")
	until(t, "the link", func() bool { return len(e.links()) == 1 })
	e.stop()
	e.link = &fakeLink{timeout: "90s"}
	e.restart(e.cl, nil)
	e.start()
	until(t, "the link says the new timeout", func() bool {
		o, ok := e.srv.Get("remoteservers", agents, gw)
		return ok && o["spec"].(map[string]any)["timeout"] == "90s"
	})
}

var _ registrygw.LinkAdapter = (*fakeLink)(nil)

// The served gateway is deleted by hand (and the cluster's garbage collection takes its children): the gateway is made again with its link in place, and the
// link is not written again with a different uid.
func TestAServedGatewayDeletedByHandComesBackWithItsLink(t *testing.T) {
	e := linkedEnv(t)
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 := e.gateway("lookup", "1")
	until(t, "gateway", func() bool { return e.has(g1) })
	e.report(g1, true)
	until(t, "served", func() bool { return e.served("lookup") == "1" })
	until(t, "its link", func() bool { return len(e.links()) == 1 })
	until(t, "its children", func() bool { return len(e.srv.List("networkpolicies", tools)) == 1 })
	old, _ := e.srv.Get("virtualmcpservers", tools, g1)
	oldUID := kube.Meta(kube.Object(old)).String("uid")
	vm := kube.Resource{Group: "toolhive.stacklok.dev", Version: "v1beta1", Plural: "virtualmcpservers", Kind: "VirtualMCPServer", Namespaced: true}
	if err := e.cl.Delete(context.Background(), vm, tools, g1); err != nil {
		t.Fatal(err)
	}
	// the fake server, like the cluster, removes the children of the deleted gateway
	until(t, "the gateway is made again with a new uid", func() bool {
		o, ok := e.srv.Get("virtualmcpservers", tools, g1)
		return ok && kube.Meta(kube.Object(o)).String("uid") != oldUID
	})
	until(t, "its children are made again", func() bool { return len(e.srv.List("networkpolicies", tools)) == 1 })
	if n := len(e.links()); n != 1 {
		t.Fatalf("%d links", n)
	}
}

// scene2 is a profile that serves version 2 while version 1 keeps its gateway (it is not served, so a need would have to keep it).
func scene2(t *testing.T, e *env) (g1, g2 string) {
	t.Helper()
	server, h := e.scene("lookup")
	e.publishApproved("lookup", "1", server, h)
	e.start()
	g1 = e.gateway("lookup", "1")
	until(t, "gateway 1", func() bool { return e.has(g1) })
	e.report(g1, true)
	until(t, "served 1", func() bool { return e.served("lookup") == "1" })
	e.rec.Need("agents/a1", team, "lookup", "1")
	e.publishApproved("lookup", "2", server, h)
	g2 = e.gateway("lookup", "2")
	until(t, "gateway 2", func() bool { return e.has(g2) })
	e.report(g2, true)
	until(t, "served 2", func() bool { return e.served("lookup") == "2" })
	return g1, g2
}

// Until the core says that the needs are known, a version that is kept by nothing the process knows of is not removed for "nobody needs it" (the restart rule,
// ADR 0033 Amendment 10, point 12). When they are known it goes. Its link goes with it.
func TestNothingIsRemovedForNoNeedUntilTheNeedsAreKnown(t *testing.T) {
	e := linkedEnv(t)
	e.gateClosed = true
	g1, _ := scene2(t, e)
	e.rec.Release("agents/a1") // as after a restart: no need is registered
	stays(t, "the gateway and the link of version 1 stay while the needs are unknown", 800*time.Millisecond, func() bool {
		_, l := e.srv.Get("remoteservers", agents, g1)
		return e.has(g1) && l
	})
	e.rec.NeedsKnown(true)
	until(t, "version 1 goes when the needs are known", func() bool { return !e.has(g1) })
	until(t, "its link goes", func() bool { _, ok := e.srv.Get("remoteservers", agents, g1); return !ok })
	// and the gate closes again when the list fails
	e.rec.NeedsKnown(false)
}

// A definition without an answer may need its profile: no gateway of that profile is removed for "nobody needs it" while the mark stands, even when the needs are
// known. A definite answer (a need, or a release) takes the mark away.
func TestAnUnknownDefinitionKeepsTheGatewaysOfItsProfile(t *testing.T) {
	e := linkedEnv(t)
	g1, _ := scene2(t, e)
	e.rec.SetMayNeed("agents/a2", []registrylink.Mark{{Namespace: team, Profile: "lookup"}})
	e.rec.Release("agents/a1")
	stays(t, "version 1 stays while a definition may need the profile", 800*time.Millisecond, func() bool { return e.has(g1) })
	e.rec.Release("agents/a2")
	until(t, "version 1 goes when the mark is gone", func() bool { return !e.has(g1) })
}

// A definition can hold marks for more than one profile at once (the linker marks the profile of the spec and the one the agent runs), set as one set. A definite
// answer clears all of them.
func TestTwoMarksOfOneDefinitionHoldTheGatewayUntilADefiniteAnswer(t *testing.T) {
	e := linkedEnv(t)
	g1, _ := scene2(t, e)
	e.rec.SetMayNeed("agents/a2", []registrylink.Mark{{Namespace: team, Profile: "lookup"}, {Namespace: team, Profile: "other"}})
	e.rec.Release("agents/a1")
	stays(t, "version 1 stays while the definition may need both profiles", 800*time.Millisecond, func() bool {
		_, l := e.srv.Get("remoteservers", agents, g1)
		return e.has(g1) && l
	})
	e.rec.Release("agents/a2")
	until(t, "version 1 goes when every mark of the definition is gone", func() bool { return !e.has(g1) })
}

// A stop of the decision logic does not wait for the needs: a retired version is removed at once, with the needs unknown.
func TestARetiredVersionIsRemovedEvenWhileTheNeedsAreUnknown(t *testing.T) {
	e := linkedEnv(t)
	e.gateClosed = true
	g1, _ := scene2(t, e)
	e.approve(team, "ap-retire-1", "ToolProfileVersion", "lookup.1", "", "Retired")
	until(t, "a retired version goes whatever the needs are", func() bool { return !e.has(g1) })
}

// The marks of a definition are a set that one call replaces (ADR 0033 Amendment 12): a profile that is not in the new set loses its mark and is looked at again, so
// that what nobody needs goes. The marks do not pile up with every edit of the reference.
func TestReplacingTheMarksDropsTheProfilesThatAreNotInTheNewSet(t *testing.T) {
	e := linkedEnv(t)
	g1, _ := scene2(t, e)
	e.rec.NeedsKnown(true)
	e.rec.Release("agents/a1")
	a, b, c := registrylink.Mark{Namespace: team, Profile: "lookup"}, registrylink.Mark{Namespace: team, Profile: "other"}, registrylink.Mark{Namespace: team, Profile: "third"}
	e.rec.SetMayNeed("agents/a2", []registrylink.Mark{a, b})
	stays(t, "version 1 stays while the set names its profile", 400*time.Millisecond, func() bool { return e.has(g1) })
	for i := 0; i < 50; i++ { // edits of the reference: the set is replaced, never added to
		e.rec.SetMayNeed("agents/a2", []registrylink.Mark{a, {Namespace: team, Profile: fmt.Sprintf("p%d", i)}})
		if n := e.rec.MarkCountForTest("agents/a2"); n > 2 {
			t.Fatalf("after %d edits the definition holds %d marks, want at most 2", i+1, n)
		}
	}
	e.rec.SetMayNeed("agents/a2", []registrylink.Mark{b, c})
	until(t, "the profile that lost its mark is looked at again and its gateway goes", func() bool { return !e.has(g1) })
	e.rec.SetMayNeed("agents/a2", nil)
	if n := e.rec.MarkCountForTest("agents/a2"); n != 0 {
		t.Fatalf("an empty set leaves no mark: %d", n)
	}
	if n := e.rec.MarkIndexSizeForTest(); n != 0 {
		t.Fatalf("the index by profile is empty when no definition has a mark: %d", n)
	}
}

// A mark that stays is never absent in between: while the set is replaced again and again with the same profile in it, the profile is never open to "nobody needs
// it", and its gateway never goes.
func TestAMarkThatStaysIsNeverAbsentWhileTheSetIsReplaced(t *testing.T) {
	e := linkedEnv(t)
	g1, _ := scene2(t, e)
	e.rec.NeedsKnown(true)
	e.rec.Release("agents/a1")
	a := registrylink.Mark{Namespace: team, Profile: "lookup"}
	e.rec.SetMayNeed("agents/a2", []registrylink.Mark{a})
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			e.rec.SetMayNeed("agents/a2", []registrylink.Mark{a, {Namespace: team, Profile: fmt.Sprintf("p%d", i%5)}})
		}
	}()
	stays(t, "the profile is never open while its mark stays, and version 1 stays", 800*time.Millisecond, func() bool {
		return !e.rec.OpenForTest(team, "lookup") && e.has(g1)
	})
	close(stop)
	<-done
}
