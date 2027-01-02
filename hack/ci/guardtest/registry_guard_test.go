package guardtest

// ADR 0033, slice 1: the admission guard of the registry kinds, executed with the Kubernetes CEL code. The guard is two ValidatingAdmissionPolicies
// rendered only when controlPlane.registry.enabled is true:
//   openagentix-registry-guard                  for EVERY user: identities, deletes, the key allowlists, who may write a status
//   openagentix-control-plane-guard-registry    for the controller's ServiceAccount only: its status writes, and nothing else
// Every rule has an accepting case and a refusing case, and a refusal is checked by its message (the sentence a person sees from kubectl).

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const (
	rgTeam     = "security-tools" // a team namespace
	rgPlatform = "openagentix-system"
	rgPlatApp  = "system:serviceaccount:openagentix-system:platform-applier"
	rgBreak    = "break-glass-admin"
	rgNSCtl    = "system:serviceaccount:kube-system:namespace-controller"
)

var registrySets = []string{
	"controlPlane.apiServerCIDRs={172.18.0.0/24}",
	"controlPlane.registry.enabled=true",
	"controlPlane.registry.namespaces={openagentix-system,security-tools}",
	"mcp.virtual.ownServiceAccounts=true",
	"mcp.serversNamespace=mcp-servers",
	"controlPlane.policy.registry.platformApproverIdentities={" + rgPlatApp + "}",
	"controlPlane.policy.registry.breakGlassIdentities={" + rgBreak + "}",
	// With the registry on the chart seeds its tool servers into it, and a seeded server is an image by digest (ADR 0033 Amendment 11): the two default servers, by digest.
	"mcp.servers[0].name=fetch",
	"mcp.servers[0].image=ghcr.io/stackloklabs/gofetch/server@sha256:d56aa500838435127d77b1123648460ca1086b795186d7afc621b1c3ae0dd18c",
	"mcp.servers[0].port=8080",
	"mcp.servers[1].name=osv",
	"mcp.servers[1].image=ghcr.io/stackloklabs/osv-mcp/server@sha256:480569fef607f85bc02217ffbf0c5b87a4cd38e2c20712b5a348a7386d0cfd03",
	"mcp.servers[1].port=8080",
}

type regCase struct {
	req   request
	allow bool
	msg   string // a refusal must say this
	// unmatched: no policy is meant to select the request
	unmatched bool
}

func regEngine(t *testing.T, extra ...string) *engine {
	t.Helper()
	r := render(t, append(append([]string{}, registrySets...), extra...)...)
	e, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func runReg(t *testing.T, e *engine, cases []regCase) (allowed, denied int) {
	t.Helper()
	for _, c := range cases {
		c := c
		if c.allow {
			allowed++
		} else {
			denied++
		}
		t.Run(c.req.Name, func(t *testing.T) {
			v := e.eval(c.req)
			if c.allow && !v.Allowed {
				t.Fatalf("the guard REFUSED a write it must allow: %v", v.Why)
			}
			if !c.allow {
				if v.Allowed {
					t.Fatalf("the guard ALLOWED a write it must refuse (matched: %v)", v.Matched)
				}
				if !v.Rule {
					t.Fatalf("refused only by an evaluation error, no rule said no: %v", v.Why)
				}
				if c.msg != "" && !strings.Contains(strings.Join(v.Why, "\n"), c.msg) {
					t.Fatalf("refused, but the message does not say %q:\n%s", c.msg, strings.Join(v.Why, "\n"))
				}
			}
			if !c.unmatched && len(v.Matched) == 0 {
				t.Errorf("no policy looked at this write: it is not covered")
			}
		})
	}
	return
}

func rq(name, user, op, resource, ns string, obj, old map[string]any) request {
	n := ""
	for _, o := range []map[string]any{obj, old} {
		if o != nil {
			n = o["metadata"].(m)["name"].(string)
		}
	}
	return request{Name: name, User: user, Op: op, Group: "openagentix.io", Resource: resource, Namespace: ns, ObjName: n, Object: obj, Old: old}
}

func withNS(o map[string]any, ns string) map[string]any {
	o = deepCopy(o)
	o["metadata"].(m)["namespace"] = ns
	return o
}

func withUser(o map[string]any, user string) map[string]any {
	return edit(o, func(s m) { s["publishedBy"] = user })
}

func tsvBy(user string) map[string]any { return withUser(tsvObj("vulndb.1.4.0"), user) }
func tpvBy(user string) map[string]any { return withUser(tpvObj("lookup.3"), user) }

func image(ref string) m {
	return m{"image": m{"reference": ref, "port": int64(8080)}}
}

func status(kind string) m {
	switch kind {
	case "toolservers":
		return m{"observedGeneration": int64(1), "conditions": []any{}, "versions": m{"approved": int64(1)}, "usedBy": m{"agents": int64(2)}, "controller": m{"x": "y"}}
	case "toolserverversions":
		return m{"observedGeneration": int64(1), "conditions": []any{}, "hash": hashB, "state": "Approved", "approvals": []any{"ok"}, "credentialSecret": "x", "reachable": "unknown", "controller": m{"x": "y"}}
	case "toolprofiles":
		return m{"observedGeneration": int64(1), "conditions": []any{}, "servedVersion": "3", "usedBy": m{"agents": int64(2)}, "controller": m{"x": "y"}}
	case "toolprofileversions":
		return m{"observedGeneration": int64(1), "conditions": []any{}, "hash": hashB, "state": "Approved", "approvals": []any{"ok"}, "tools": []any{"a_b"}, "gateway": "tp-x", "controller": m{"x": "y"}}
	}
	return m{"observedGeneration": int64(1), "conditions": []any{}, "evaluatedMode": "self", "approvedVia": "GitOps", "controller": m{"x": "y"}}
}

func baseOf(resource string) map[string]any {
	switch resource {
	case "toolservers":
		return itemObj("ToolServer", "vulndb")
	case "toolserverversions":
		return tsvBy("alice")
	case "toolprofiles":
		return itemObj("ToolProfile", "lookup")
	case "toolprofileversions":
		return tpvBy("alice")
	}
	return approvalObj("vulndb-1-4-0-ok")
}

func withStatus(o map[string]any, st m) map[string]any {
	o = deepCopy(o)
	o["status"] = st
	return o
}

var registryResources = []string{"toolservers", "toolserverversions", "toolprofiles", "toolprofileversions", "registryapprovals"}

func TestRegistryGuardIdentities(t *testing.T) {
	e := regEngine(t)
	cases := []regCase{
		// publishedBy must equal the requesting user
		{allow: allow, req: rq("allow: a user publishes a server version in their own name", "alice", "CREATE", "toolserverversions", rgTeam, tsvBy("alice"), nil)},
		{allow: deny, msg: "publishedBy must be the name of the user who publishes the version", req: rq("deny: a server version published in another user's name", "mallory", "CREATE", "toolserverversions", rgTeam, tsvBy("alice"), nil)},
		{allow: allow, req: rq("allow: a user publishes a profile version in their own name", "alice", "CREATE", "toolprofileversions", rgTeam, tpvBy("alice"), nil)},
		{allow: deny, msg: "publishedBy must be the name of the user who publishes the version", req: rq("deny: a profile version published in another user's name", "mallory", "CREATE", "toolprofileversions", rgTeam, tpvBy("alice"), nil)},
		{allow: allow, req: rq("allow: a ServiceAccount publishes in its own name (a GitOps applier)", "system:serviceaccount:ci:applier", "CREATE", "toolserverversions", rgTeam, tsvBy("system:serviceaccount:ci:applier"), nil)},
		{allow: deny, msg: "publishedBy must be the name of the user who publishes", req: rq("deny: a user that publishes as a ServiceAccount", "alice", "CREATE", "toolserverversions", rgTeam, tsvBy("system:serviceaccount:ci:applier"), nil)},
		// approver.user must equal the requesting user
		{allow: allow, req: rq("allow: a user approves in their own name", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"user": "bob"} }), nil)},
		{allow: deny, msg: "approver.user must be the name of the user who decides", req: rq("deny: an approval in another user's name", "mallory", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"user": "bob"} }), nil)},
		{allow: deny, msg: "the control plane may only write the status of a registry object", req: rq("deny: the controller creating an approval in its own name (it creates none in slice 1)", controller, "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"user": controller} }), nil)},
		{allow: deny, msg: "set exactly one of user and platform", req: rq("deny: an approver with both members", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"user": "bob", "platform": m{}} }), nil)},
		{allow: deny, msg: "set exactly one of user and platform", req: rq("deny: an approver with no member", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{} }), nil)},
		// approver.platform only from the listed platform identities, in the platform namespace; break-glass anywhere
		{allow: allow, req: rq("allow: a platform approval from a platform approver identity in the platform namespace", rgPlatApp, "CREATE", "registryapprovals", rgPlatform, approvalObj("ok", func(s m) { s["approver"] = m{"platform": m{}} }), nil)},
		{allow: deny, msg: "approver.platform is accepted only from the platform approver identities", req: rq("deny: a platform approval from a user who is not listed", "bob", "CREATE", "registryapprovals", rgPlatform, approvalObj("ok", func(s m) { s["approver"] = m{"platform": m{}} }), nil)},
		{allow: deny, msg: "approver.platform is accepted only from the platform approver identities", req: rq("deny: a platform approval from a listed applier in a team namespace", rgPlatApp, "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"platform": m{}} }), nil)},
		{allow: allow, req: rq("allow: a platform approval from a break-glass identity in a team namespace", rgBreak, "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"platform": m{}} }), nil)},
		{allow: deny, msg: "approver.platform is accepted only from the platform approver identities", req: rq("deny: a platform approval from the controller's ServiceAccount", controller, "CREATE", "registryapprovals", rgPlatform, approvalObj("ok", func(s m) { s["approver"] = m{"platform": m{}} }), nil)},
		// subject.hash: required for Approved, refused for Deprecated and Retired
		{allow: allow, req: rq("allow: Approved with a hash", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok"), nil)},
		{allow: deny, msg: "an Approved decision must carry subject.hash", req: rq("deny: Approved without a hash", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { delete(s["subject"].(m), "hash") }), nil)},
		{allow: allow, req: rq("allow: Retired without a hash", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["state"] = "Retired"; delete(s["subject"].(m), "hash") }), nil)},
		{allow: deny, msg: "subject.hash is only for an Approved decision", req: rq("deny: Retired with a hash", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["state"] = "Retired" }), nil)},
		{allow: deny, msg: "subject.hash is only for an Approved decision", req: rq("deny: Deprecated with a hash", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["state"] = "Deprecated" }), nil)},
		{allow: allow, req: rq("allow: Deprecated without a hash, by the author of the version (a stop never needs a second person)", "alice", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) {
			s["state"] = "Deprecated"
			s["approver"] = m{"user": "alice"}
			delete(s["subject"].(m), "hash")
		}), nil)},
		// the slice 2 approver is not known yet
		{allow: deny, msg: "only the documented fields are allowed", req: rq("deny: an automatic approver (release 0.5)", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"automatic": m{"checks": []any{}}} }), nil)},
	}
	a, d := runReg(t, e, cases)
	t.Logf("identities: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

func TestRegistryGuardImmutability(t *testing.T) {
	e := regEngine(t)
	cases := []regCase{
		{allow: allow, req: rq("allow: an update that keeps a server version's spec (a label)", "alice", "UPDATE", "toolserverversions", rgTeam,
			func() map[string]any { o := tsvBy("alice"); o["metadata"].(m)["labels"] = m{"a": "b"}; return o }(), tsvBy("alice"))},
		{allow: deny, msg: "a version cannot be changed: publish a new version", req: rq("deny: a changed server version", "alice", "UPDATE", "toolserverversions", rgTeam,
			edit(tsvBy("alice"), func(s m) { s["tools"] = []any{m{"name": "other", "effect": "write"}} }), tsvBy("alice"))},
		{allow: deny, msg: "a version cannot be changed: publish a new version", req: rq("deny: a server version whose publishedBy is rewritten", "mallory", "UPDATE", "toolserverversions", rgTeam, tsvBy("mallory"), tsvBy("alice"))},
		{allow: deny, msg: "a version cannot be changed: publish a new version", req: rq("deny: a changed profile version", "alice", "UPDATE", "toolprofileversions", rgTeam,
			edit(tpvBy("alice"), func(s m) { s["codeMode"] = true }), tpvBy("alice"))},
		{allow: allow, req: rq("allow: an update that keeps a profile version's spec", "alice", "UPDATE", "toolprofileversions", rgTeam, tpvBy("alice"), tpvBy("alice"))},
		// approvals are append-only
		{allow: allow, req: rq("allow: an approval written again with the same spec", "bob", "UPDATE", "registryapprovals", rgTeam, approvalObj("ok"), approvalObj("ok"))},
		{allow: deny, msg: "a RegistryApproval cannot be changed", req: rq("deny: an approval whose reason is changed", "bob", "UPDATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["reason"] = "x" }), approvalObj("ok"))},
		{allow: deny, msg: "a RegistryApproval cannot be changed", req: rq("deny: an approval edited from Retired into Approved", "bob", "UPDATE", "registryapprovals", rgTeam, approvalObj("ok"),
			approvalObj("ok", func(s m) { s["state"] = "Retired"; delete(s["subject"].(m), "hash") }))},
		{allow: deny, msg: "a RegistryApproval cannot be changed", req: rq("deny: an approval whose approver is changed", "bob", "UPDATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["approver"] = m{"user": "carol"} }), approvalObj("ok"))},
		// an item may change
		{allow: allow, req: rq("allow: a change of an item's description", "alice", "UPDATE", "toolservers", rgTeam, edit(itemObj("ToolServer", "vulndb"), func(s m) { s["description"] = "new" }), itemObj("ToolServer", "vulndb"))},
		{allow: allow, req: rq("allow: a change of a profile's owner", "alice", "UPDATE", "toolprofiles", rgTeam, edit(itemObj("ToolProfile", "lookup"), func(s m) { s["owner"] = m{"team": "x"} }), itemObj("ToolProfile", "lookup"))},
	}
	a, d := runReg(t, e, cases)
	t.Logf("immutability: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

func TestRegistryGuardDeletes(t *testing.T) {
	e := regEngine(t)
	users := []string{"alice (a publisher)", "bob (an approver)", "wildcard-owner (every verb in the namespace)", "system:serviceaccount:openagentix-system:platform-applier", controller}
	var cases []regCase
	for _, res := range registryResources {
		for _, u := range users {
			user := strings.Fields(u)[0]
			cases = append(cases, regCase{allow: deny, msg: "registry objects cannot be deleted", req: func() request {
				r := rq("deny: "+res+" deleted by "+u, user, "DELETE", res, rgTeam, nil, baseOf(res))
				return r
			}()})
		}
		cases = append(cases,
			regCase{allow: allow, req: func() request {
				r := rq("allow: "+res+" deleted when the namespace is being deleted (the namespace controller)", rgNSCtl, "DELETE", res, rgTeam, nil, baseOf(res))
				r.Terminating = true
				return r
			}()},
			regCase{allow: allow, req: func() request {
				r := rq("allow: "+res+" deleted when the namespace is being deleted, whatever identity the cluster's namespace controller has", "some-other-namespace-controller", "DELETE", res, rgTeam, nil, baseOf(res))
				r.Terminating = true
				return r
			}()},
			regCase{allow: allow, req: rq("allow: "+res+" deleted by a break-glass identity", rgBreak, "DELETE", res, rgTeam, nil, baseOf(res))},
			regCase{allow: deny, msg: "registry objects cannot be deleted", req: rq("deny: "+res+" deleted by the namespace controller's identity while the namespace is NOT being deleted", rgNSCtl, "DELETE", res, rgTeam, nil, baseOf(res))},
		)
	}
	a, d := runReg(t, e, cases)
	t.Logf("deletes: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

func TestRegistryGuardKeyAllowlists(t *testing.T) {
	e := regEngine(t)
	cr := func(name, res string, o map[string]any, ok bool, msg string) regCase {
		user := "alice"
		if res == "registryapprovals" {
			user = "bob"
		}
		return regCase{allow: ok, msg: msg, req: rq(name, user, "CREATE", res, rgTeam, o, nil)}
	}
	set := func(o map[string]any, f func(md m)) map[string]any { o = deepCopy(o); f(o["metadata"].(m)); return o }
	top := func(o map[string]any, k string, v any) map[string]any { o = deepCopy(o); o[k] = v; return o }
	sp := func(o map[string]any, f func(s m)) map[string]any { return edit(o, f) }
	const al = "only the documented fields are allowed"
	cases := []regCase{
		cr("allow: a plain server item", "toolservers", itemObj("ToolServer", "vulndb"), allow, ""),
		cr("deny: an item with sharing, even empty (reserved)", "toolservers", sp(itemObj("ToolServer", "vulndb"), func(s m) { s["sharing"] = m{} }), deny, "spec.sharing is not available yet"),
		cr("deny: a profile item with sharing (reserved)", "toolprofiles", sp(itemObj("ToolProfile", "lookup"), func(s m) { s["sharing"] = m{"namespaces": []any{"team-b"}} }), deny, "spec.sharing is not available yet"),
		cr("deny: an item with a field the kind does not have", "toolservers", sp(itemObj("ToolServer", "vulndb"), func(s m) { s["image"] = "x" }), deny, al),
		cr("deny: an item owner with a field the kind does not have", "toolprofiles", sp(itemObj("ToolProfile", "lookup"), func(s m) { s["owner"].(m)["email"] = "x@example.com" }), deny, al),
		cr("deny: a server version with a field the kind does not have", "toolserverversions", sp(tsvBy("alice"), func(s m) { s["env"] = m{"A": "b"} }), deny, al),
		cr("deny: a remote source with a header value", "toolserverversions", sp(tsvBy("alice"), func(s m) { s["source"].(m)["remote"].(m)["headers"] = m{"Authorization": "Bearer x"} }), deny, al),
		cr("deny: a credential with a value", "toolserverversions", sp(tsvBy("alice"), func(s m) { s["source"].(m)["remote"].(m)["credential"].(m)["value"] = "x" }), deny, al),
		cr("deny: a tool entry with a field the kind does not have", "toolserverversions", sp(tsvBy("alice"), func(s m) { s["tools"].([]any)[0].(m)["schema"] = m{} }), deny, al),
		cr("deny: a source member the kind does not have", "toolserverversions", sp(tsvBy("alice"), func(s m) { s["source"].(m)["npm"] = m{"package": "x"} }), deny, al),
		cr("deny: a profile version with a field the kind does not have", "toolprofileversions", sp(tpvBy("alice"), func(s m) { s["egress"] = []any{"https://x"} }), deny, al),
		cr("deny: a server reference with a field the kind does not have", "toolprofileversions", sp(tpvBy("alice"), func(s m) { s["servers"].([]any)[0].(m)["credential"] = "x" }), deny, al),
		cr("deny: a server version reference with a field the kind does not have", "toolprofileversions", sp(tpvBy("alice"), func(s m) { s["servers"].([]any)[0].(m)["toolServerVersion"].(m)["url"] = "x" }), deny, al),
		cr("deny: an approval with a field the kind does not have", "registryapprovals", sp(approvalObj("ok"), func(s m) { s["scope"] = m{"namespaces": []any{"x"}} }), deny, al),
		cr("deny: an approval subject with a field the kind does not have", "registryapprovals", sp(approvalObj("ok"), func(s m) { s["subject"].(m)["namespace"] = "other" }), deny, al),
		cr("deny: a top-level key the API does not have", "toolservers", top(itemObj("ToolServer", "vulndb"), "data", m{"a": "b"}), deny, al),
		cr("deny: a finalizer", "toolserverversions", set(tsvBy("alice"), func(md m) { md["finalizers"] = []any{"x"} }), deny, "registry objects carry no finalizers and no owner references"),
		cr("deny: an owner reference", "toolprofiles", set(itemObj("ToolProfile", "lookup"), func(md m) {
			md["ownerReferences"] = []any{m{"apiVersion": "v1", "kind": "ConfigMap", "name": "x", "uid": "u"}}
		}), deny, "registry objects carry no finalizers and no owner references"),
		// generateName: the API server keeps it next to the generated name. Allowed for an approval only (an item or a version has a name that carries meaning)
		cr("allow: an approval made with generateName (the name is set, generateName stays)", "registryapprovals", set(approvalObj("ok-x7k2p"), func(md m) { md["generateName"] = "ok-" }), allow, ""),
		cr("deny: a server item with generateName", "toolservers", set(itemObj("ToolServer", "vulndb"), func(md m) { md["generateName"] = "vulndb-" }), deny, al),
		cr("deny: a profile item with generateName", "toolprofiles", set(itemObj("ToolProfile", "lookup"), func(md m) { md["generateName"] = "lookup-" }), deny, al),
		cr("deny: a server version with generateName", "toolserverversions", set(tsvBy("alice"), func(md m) { md["generateName"] = "vulndb." }), deny, al),
		cr("deny: a profile version with generateName", "toolprofileversions", set(tpvBy("alice"), func(md m) { md["generateName"] = "lookup." }), deny, al),
		cr("deny: a metadata key the API server does not set", "toolservers", set(itemObj("ToolServer", "vulndb"), func(md m) { md["clusterName"] = "x" }), deny, al),
		cr("allow: labels, annotations and the keys the API server sets", "toolservers", set(itemObj("ToolServer", "vulndb"), func(md m) {
			md["labels"] = m{"openagentix.io/team": "security"}
			md["annotations"] = m{"argocd.argoproj.io/sync-options": "Prune=false"}
			md["uid"] = "u"
			md["resourceVersion"] = "1"
			md["generation"] = int64(1)
			md["creationTimestamp"] = "2026-12-28T10:00:00Z"
			md["managedFields"] = []any{}
		}), allow, ""),
		// the largest objects stay within the cost budget of the policy
		cr("allow: a server version with 256 tools of 64 characters (the allowlists stay within the cost budget)", "toolserverversions", sp(tsvBy("alice"), func(s m) {
			var l []any
			for _, n := range toolNames(256, strings.Repeat("n", 61)) {
				l = append(l, m{"name": n, "effect": "read"})
			}
			s["tools"] = l
			s["source"].(m)["remote"].(m)["url"] = "https://mcp.example/" + strings.Repeat("a", 988)
		}), allow, ""),
		cr("allow: a profile version with 16 servers and 256 tools", "toolprofileversions", sp(tpvBy("alice"), func(s m) {
			var l []any
			for i := 0; i < 16; i++ {
				l = append(l, m{"toolServerVersion": m{"namespace": rgTeam, "name": fmt.Sprintf("s%02d.1", i), "hash": hashB}, "tools": toolNames(16, "t")})
			}
			s["servers"] = l
		}), allow, ""),
		cr("deny: a profile version with a stray key in the 16th server (the allowlist reaches every entry)", "toolprofileversions", sp(tpvBy("alice"), func(s m) {
			var l []any
			for i := 0; i < 16; i++ {
				l = append(l, m{"toolServerVersion": m{"namespace": rgTeam, "name": fmt.Sprintf("s%02d.1", i), "hash": hashB}, "tools": toolNames(16, "t")})
			}
			l[15].(m)["toolServerVersion"].(m)["x"] = "y"
			s["servers"] = l
		}), deny, al),
	}
	a, d := runReg(t, e, cases)
	t.Logf("key allowlists: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

func TestRegistryGuardSourceImageAndProfileNamespaces(t *testing.T) {
	e := regEngine(t)
	ref := "ghcr.io/example/osv-mcp@sha256:" + strings.Repeat("a", 64)
	seeded := func(user string) map[string]any {
		return edit(withUser(tsvObj("vulndb.1.4.0"), user), func(s m) { s["source"] = image(ref) })
	}
	const imgMsg = "source.image is accepted only from the platform approver identities"
	nsRef := func(ns string) map[string]any {
		return edit(tpvBy("alice"), func(s m) { s["servers"].([]any)[0].(m)["toolServerVersion"].(m)["namespace"] = ns })
	}
	const nsMsg = "a profile version may name server versions only in its own namespace or in the platform namespace"
	cases := []regCase{
		{allow: allow, req: rq("allow: a remote source from a team", "alice", "CREATE", "toolserverversions", rgTeam, tsvBy("alice"), nil)},
		{allow: deny, msg: imgMsg, req: rq("deny: an image source from a team user", "alice", "CREATE", "toolserverversions", rgTeam, seeded("alice"), nil)},
		{allow: deny, msg: imgMsg, req: rq("deny: an image source from a team user in the platform namespace", "alice", "CREATE", "toolserverversions", rgPlatform, seeded("alice"), nil)},
		{allow: deny, msg: imgMsg, req: rq("deny: an image source from the listed applier in a TEAM namespace", rgPlatApp, "CREATE", "toolserverversions", rgTeam, seeded(rgPlatApp), nil)},
		{allow: allow, req: rq("allow: an image source from the listed applier in the platform namespace (chart seeding)", rgPlatApp, "CREATE", "toolserverversions", rgPlatform, seeded(rgPlatApp), nil)},
		{allow: deny, msg: imgMsg, req: rq("deny: an image source from a break-glass identity (it may delete, not seed)", rgBreak, "CREATE", "toolserverversions", rgPlatform, seeded(rgBreak), nil)},
		{allow: deny, msg: imgMsg, req: rq("deny: an image source from the controller", controller, "CREATE", "toolserverversions", rgPlatform, seeded(controller), nil)},
		// a profile version names server versions in its own namespace or the platform namespace only
		{allow: allow, req: rq("allow: a server version in the profile's own namespace", "alice", "CREATE", "toolprofileversions", rgTeam, nsRef(rgTeam), nil)},
		{allow: allow, req: rq("allow: a server version in the platform namespace", "alice", "CREATE", "toolprofileversions", rgTeam, nsRef(rgPlatform), nil)},
		{allow: deny, msg: nsMsg, req: rq("deny: a server version in another team's namespace", "alice", "CREATE", "toolprofileversions", rgTeam, nsRef("team-b"), nil)},
		{allow: deny, msg: nsMsg, req: rq("deny: a server version in kube-system", "alice", "CREATE", "toolprofileversions", rgTeam, nsRef("kube-system"), nil)},
		{allow: deny, msg: nsMsg, req: rq("deny: two references, the second in another team's namespace", "alice", "CREATE", "toolprofileversions", rgTeam,
			edit(tpvBy("alice"), func(s m) {
				s["servers"] = append(s["servers"].([]any), m{"toolServerVersion": m{"namespace": "team-b", "name": "x.1", "hash": hashB}, "tools": []any{"t"}})
			}), nil)},
		{allow: allow, req: rq("allow: a profile version in the platform namespace naming the platform namespace", "alice", "CREATE", "toolprofileversions", rgPlatform, nsRef(rgPlatform), nil)},
		{allow: deny, msg: nsMsg, req: rq("deny: a profile version in the platform namespace naming a team namespace", "alice", "CREATE", "toolprofileversions", rgPlatform, nsRef(rgTeam), nil)},
	}
	a, d := runReg(t, e, cases)
	t.Logf("image source and profile namespaces: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

// Version strings that start with chart- are the platform's: seeded by the chart from the platform approver identities in the platform namespace.
func TestRegistryGuardChartVersionsAreReserved(t *testing.T) {
	e := regEngine(t)
	const msg = "version strings that start with chart- are reserved to the platform approver identities"
	chartTSV := func(user string) map[string]any {
		o := tsvBy(user)
		o["metadata"].(m)["name"] = "vulndb.chart-1a2b3c4d"
		o["spec"].(m)["version"] = "chart-1a2b3c4d"
		return o
	}
	chartTPV := func(user string) map[string]any {
		o := tpvBy(user)
		o["metadata"].(m)["name"] = "lookup.chart-1a2b3c4d"
		o["spec"].(m)["version"] = "chart-1a2b3c4d"
		return o
	}
	cases := []regCase{
		{allow: allow, req: rq("allow: a server version 1.4.0 from a team user (control)", "alice", "CREATE", "toolserverversions", rgTeam, tsvBy("alice"), nil)},
		{allow: allow, req: rq("allow: a server version named chartreuse from a team user (only the prefix chart- is reserved)", "alice", "CREATE", "toolserverversions", rgTeam,
			func() map[string]any {
				o := tsvBy("alice")
				o["metadata"].(m)["name"] = "vulndb.chartreuse"
				o["spec"].(m)["version"] = "chartreuse"
				return o
			}(), nil)},
		{allow: deny, msg: msg, req: rq("deny: a server version chart-1a2b3c4d from a team user", "alice", "CREATE", "toolserverversions", rgTeam, chartTSV("alice"), nil)},
		{allow: deny, msg: msg, req: rq("deny: a server version chart-1a2b3c4d from a user in the platform namespace", "alice", "CREATE", "toolserverversions", rgPlatform, chartTSV("alice"), nil)},
		{allow: deny, msg: msg, req: rq("deny: a server version chart-1a2b3c4d from the platform applier in a team namespace", rgPlatApp, "CREATE", "toolserverversions", rgTeam, chartTSV(rgPlatApp), nil)},
		{allow: deny, msg: msg, req: rq("deny: a server version chart-1a2b3c4d from a break-glass identity", rgBreak, "CREATE", "toolserverversions", rgPlatform, chartTSV(rgBreak), nil)},
		{allow: allow, req: rq("allow: a server version chart-1a2b3c4d from the platform applier in the platform namespace", rgPlatApp, "CREATE", "toolserverversions", rgPlatform, chartTSV(rgPlatApp), nil)},
		{allow: deny, msg: msg, req: rq("deny: a profile version chart-1a2b3c4d from a team user", "alice", "CREATE", "toolprofileversions", rgTeam, chartTPV("alice"), nil)},
		{allow: deny, msg: msg, req: rq("deny: a profile version chart-1a2b3c4d from a user in the platform namespace", "alice", "CREATE", "toolprofileversions", rgPlatform,
			edit(chartTPV("alice"), func(s m) { s["servers"].([]any)[0].(m)["toolServerVersion"].(m)["namespace"] = rgPlatform }), nil)},
		{allow: allow, req: rq("allow: a profile version chart-1a2b3c4d from the platform applier in the platform namespace", rgPlatApp, "CREATE", "toolprofileversions", rgPlatform,
			edit(chartTPV(rgPlatApp), func(s m) { s["servers"].([]any)[0].(m)["toolServerVersion"].(m)["namespace"] = rgPlatform }), nil)},
	}
	a, d := runReg(t, e, cases)
	t.Logf("chart- versions: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

// A secret shape in the reason of an approval is refused. The shapes are the ones the platform already scans for (policy.go, memory-expiry.sh); they are built
// at run time so this file holds no literal that looks like a credential.
func TestRegistryGuardRefusesSecretShapesInAReason(t *testing.T) {
	e := regEngine(t)
	const msg = "reason contains something shaped like a secret"
	shapes := map[string]string{
		"aws_access_key_id":    "AK" + "IA" + "ABCDEFGHIJKLMNOP",
		"bearer_token":         "Bearer " + strings.Repeat("a1", 14),
		"github_token":         "gh" + "p_" + strings.Repeat("A", 36),
		"google_api_key":       "AI" + "za" + strings.Repeat("b", 35),
		"jwt":                  "ey" + "J" + strings.Repeat("a", 12) + ".ey" + "J" + strings.Repeat("b", 12) + "." + strings.Repeat("c", 12),
		"private_key_header":   "-----BEGIN RSA " + "PRIVATE KEY-----",
		"provider_secret_key":  "s" + "k-" + strings.Repeat("Z", 40),
		"slack_token":          "xo" + "xb-" + strings.Repeat("1", 12),
		"stripe_secret_key":    "s" + "k_live_" + strings.Repeat("9", 20),
		"telegram_bot_token":   "123456789:" + strings.Repeat("A", 35),
		"platform_virtual_key": "v" + "k-" + strings.Repeat("0a", 16),
	}
	var cases []regCase
	for name, sh := range shapes {
		sh := sh
		cases = append(cases, regCase{allow: deny, msg: msg, req: rq("deny: a reason with a "+name, "bob", "CREATE", "registryapprovals", rgTeam,
			approvalObj("ok", func(s m) { s["reason"] = "Checked the tool list, token " + sh + " was in the ticket" }), nil)})
	}
	for _, ok := range []string{"Use sk-short and AKIA alone.", "Send the bearer of this message a friendly answer.", strings.Repeat("word ", 200), "Endpoint owner and tool list reviewed"} {
		ok := ok
		cases = append(cases, regCase{allow: allow, req: rq("allow: a plain reason ("+ok[:12]+")", "bob", "CREATE", "registryapprovals", rgTeam, approvalObj("ok", func(s m) { s["reason"] = ok }), nil)})
	}
	// the shapes are those of policy.go: the rendered rule holds every one of its patterns
	src, err := os.ReadFile("../../../services/control-plane/internal/policy/policy.go")
	if err != nil {
		t.Fatal(err)
	}
	rendered := ""
	for _, p := range e.policies {
		if p.pol.Name == "openagentix-registry-guard" {
			for _, v := range p.pol.Spec.Validations {
				rendered += v.Expression + "\n"
			}
		}
	}
	n := 0
	for _, mm := range regexp.MustCompile("(?m)^\\t\\{\"[a-z_]+\", regexp\\.MustCompile\\(`([^`]+)`\\)\\}").FindAllStringSubmatch(string(src), -1) {
		n++
		if !strings.Contains(rendered, mm[1]) {
			t.Errorf("the pattern %q of policy.go is not in the rendered guard", mm[1])
		}
	}
	if n != 11 {
		t.Errorf("expected the 11 secret shapes of policy.go, found %d", n)
	}
	a, d := runReg(t, e, cases)
	t.Logf("secret shapes in a reason: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

func TestRegistryGuardStatusAndTheControllersRights(t *testing.T) {
	e := regEngine(t)
	var cases []regCase
	const statusMsg = "only the control plane may write the status of a registry object"
	const onlyStatus = "the control plane may only write the status of a registry object"
	const onlyChange = "the control plane may only change the status of a registry object"
	for _, res := range registryResources {
		base := baseOf(res)
		st := func(name, user string, o map[string]any) regCase {
			r := rq(name, user, "UPDATE", res, rgTeam, o, base)
			r.Sub = "status"
			return regCase{allow: allow, req: r}
		}
		okc := st("allow: the controller writes the status of "+res, controller, withStatus(base, status(res)))
		cases = append(cases, okc)
		for _, u := range []string{"alice", "bob", "wildcard-owner", rgPlatApp, rgBreak, rgNSCtl} {
			c := st("deny: "+u+" writes the status of "+res, u, withStatus(base, status(res)))
			c.allow, c.msg = deny, statusMsg
			cases = append(cases, c)
		}
		c := st("deny: the controller writes a status key the contract does not have ("+res+")", controller, withStatus(base, func() m { s := status(res); s["extra"] = "x"; return s }()))
		c.allow, c.msg = deny, "status.conditions"
		cases = append(cases, c)
		// the controller changes nothing but the status
		c = st("deny: the controller changes the spec through the status of "+res, controller, func() map[string]any {
			o := withStatus(base, status(res))
			o["spec"].(m)["reason"] = "changed"
			if res == "toolservers" || res == "toolprofiles" {
				o["spec"].(m)["description"] = "changed"
			}
			if strings.HasSuffix(res, "versions") {
				o["spec"].(m)["version"] = "9"
			}
			return o
		}())
		c.allow, c.msg = deny, onlyChange
		cases = append(cases, c)
		c = st("deny: the controller adds a finalizer to "+res, controller, func() map[string]any {
			o := withStatus(base, status(res))
			o["metadata"].(m)["finalizers"] = []any{"openagentix.io/x"}
			return o
		}())
		c.allow, c.msg = deny, onlyChange
		cases = append(cases, c)
		// labels and annotations stay as they are on a status write (a rule of its own: the API server also copies them, the guard does not rely on it)
		c = st("deny: the controller changes a label of "+res+" through the status", controller, func() map[string]any {
			o := withStatus(base, status(res))
			o["metadata"].(m)["labels"] = m{"openagentix.io/x": "y"}
			return o
		}())
		c.allow, c.msg = deny, onlyChange
		cases = append(cases, c)
		c = st("deny: the controller changes an annotation of "+res+" through the status", controller, func() map[string]any {
			o := withStatus(base, status(res))
			o["metadata"].(m)["annotations"] = m{"openagentix.io/x": "y"}
			return o
		}())
		c.allow, c.msg = deny, onlyChange
		cases = append(cases, c)
		// no write of the main resource, no create, no delete
		cases = append(cases,
			regCase{allow: deny, msg: onlyStatus, req: rq("deny: the controller updates "+res+" itself (not its status)", controller, "UPDATE", res, rgTeam, base, base)},
			regCase{allow: deny, msg: onlyStatus, req: rq("deny: the controller creates "+res, controller, "CREATE", res, rgTeam, base, nil)},
			regCase{allow: deny, msg: onlyStatus, req: rq("deny: the controller deletes "+res, controller, "DELETE", res, rgTeam, nil, base)},
		)
	}
	// the controller creates no RegistryApproval in slice 1, whatever the approver says
	for name, ap := range map[string]m{"a platform approval": {"platform": m{}}, "an approval in its own name": {"user": controller}} {
		cases = append(cases, regCase{allow: deny, msg: onlyStatus, req: rq("deny: the controller creates "+name, controller, "CREATE", "registryapprovals", rgPlatform, approvalObj("ok", func(s m) { s["approver"] = ap }), nil)})
	}
	// every public status field of every kind is allowed (the guard and the CRDs agree), the private block is limited in size
	big := m{}
	for i := 0; i < 33; i++ {
		big[fmt.Sprintf("k%02d", i)] = "v"
	}
	r := rq("deny: a private block of 33 keys", controller, "UPDATE", "toolservers", rgTeam, withStatus(itemObj("ToolServer", "vulndb"), func() m { s := status("toolservers"); s["controller"] = big; return s }()), itemObj("ToolServer", "vulndb"))
	r.Sub = "status"
	cases = append(cases, regCase{allow: deny, msg: "status.controller", req: r})
	r = rq("allow: a private block of 32 keys", controller, "UPDATE", "toolservers", rgTeam, withStatus(itemObj("ToolServer", "vulndb"), func() m {
		s := status("toolservers")
		c := m{}
		for i := 0; i < 32; i++ {
			c[fmt.Sprintf("k%02d", i)] = "v"
		}
		s["controller"] = c
		return s
	}()), itemObj("ToolServer", "vulndb"))
	r.Sub = "status"
	cases = append(cases, regCase{allow: allow, req: r})
	// the same user may write an object of another kind: the guard does not look at it
	cases = append(cases, regCase{allow: allow, unmatched: true, req: request{Name: "allow: another kind is not judged (AgentDefinition status by the controller is judged by the other policies)", User: "alice", Op: "CREATE", Group: "openagentix.io", Resource: "agentdefinitions", Namespace: "kagent", ObjName: "x", Object: m{"metadata": m{"name": "x"}}}})
	a, d := runReg(t, e, cases)
	t.Logf("status and the controller's rights: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

// Every status field the CRDs name is allowed by the guard and no other: the guard's list and the schema cannot drift apart.
func TestRegistryGuardStatusAllowlistEqualsTheCRDs(t *testing.T) {
	e := regEngine(t)
	for _, tc := range []struct{ res, file string }{
		{"toolservers", "toolserver"}, {"toolserverversions", "toolserverversion"}, {"toolprofiles", "toolprofile"}, {"toolprofileversions", "toolprofileversion"}, {"registryapprovals", "registryapproval"},
	} {
		crd := loadCRDFile(t, "services/control-plane/crd/"+tc.file+".yaml")
		props := crd.schema.Properties["status"].Properties
		base := baseOf(tc.res)
		for name := range props {
			st := m{name: "x"}
			r := rq(tc.res+": status."+name, controller, "UPDATE", tc.res, rgTeam, withStatus(base, st), base)
			r.Sub = "status"
			v := e.eval(r)
			// whatever the value, the key itself must not be refused by the key allowlist
			for _, w := range v.Why {
				if strings.Contains(w, "status.conditions, observedGeneration") {
					t.Errorf("%s: the CRD has status.%s but the guard refuses it as an unknown key", tc.res, name)
				}
			}
		}
		st := m{"notInTheSchema": "x"}
		r := rq(tc.res+": status.notInTheSchema", controller, "UPDATE", tc.res, rgTeam, withStatus(base, st), base)
		r.Sub = "status"
		if v := e.eval(r); v.Allowed {
			t.Errorf("%s: the guard allowed a status key that is not in the CRD", tc.res)
		}
	}
}

// The cost of the guard on objects built at the schema maxima (the longest names, the most entries, the longest strings the schemas allow). The policies must
// stay far below the API server's budget: the bound asserted here is 5,000 units, measured by lowering the budget until the write is allowed.
const costBound = 5_000

func maxName(n int, fill string) string { return strings.Repeat(fill, n) }

func TestRegistryGuardCostOfTheLargestObjects(t *testing.T) {
	e := regEngine(t)
	long := func(n int) string { return strings.Repeat("a", n) }
	// a server version: names of 40, a user of 256, a URL of 1008, 256 tools of 64 characters, the longest credential header and key
	var l []any
	for i := 0; i < 256; i++ {
		l = append(l, m{"name": fmt.Sprintf("%s%03d", long(61), i), "effect": "read"})
	}
	item := long(40)
	ver := long(40)
	tsv := edit(tsvBy(long(256)), func(s m) {
		s["toolServer"], s["version"] = item, ver
		s["tools"] = l
		s["source"] = m{"remote": m{"url": "https://mcp.example/" + long(1008-len("https://mcp.example/")), "transport": "streamable-http",
			"credential": m{"header": "A" + long(63), "key": long(253)}}}
	})
	tsv["metadata"] = m{"name": item + "." + ver, "namespace": long(63)}
	// a profile version: 16 servers with names of 81 characters, namespaces of 63, 16 tools of 64 characters each (256 in all, the schema's total)
	var servers []any
	for i := 0; i < 16; i++ {
		var tl []any
		for j := 0; j < 16; j++ {
			tl = append(tl, fmt.Sprintf("%s%02d%02d", long(60), i, j))
		}
		servers = append(servers, m{"toolServerVersion": m{"namespace": long(63), "name": fmt.Sprintf("%s.%s%02d", long(40), long(38), i), "hash": hashB}, "tools": tl})
	}
	tpv := edit(tpvBy(long(256)), func(s m) { s["toolProfile"], s["version"], s["servers"] = item, ver, servers })
	tpv["metadata"] = m{"name": item + "." + ver, "namespace": long(63)}
	// an approval: a subject name of 81, a user of 256, a reason of 1024 characters
	ra := approvalObj("x", func(s m) {
		s["subject"].(m)["name"] = long(40) + "." + long(40)
		s["approver"] = m{"user": long(256)}
		s["reason"] = strings.Repeat("a reason of plain words. ", 41)[:1024]
	})
	ra["metadata"] = m{"name": long(63), "namespace": long(63)}
	// the worst case of the reason rule: every literal that starts a secret shape is in the reason (so every pattern runs), and no complete secret is
	raTrig := approvalObj("x", func(s m) {
		s["subject"].(m)["name"] = long(40) + "." + long(40)
		s["approver"] = m{"user": long(256)}
		s["reason"] = (strings.Join([]string{"AKIA", "ASIA", "earer", "ghp_", "gho_", "ghu_", "ghs_", "ghr_", "github_pat_", "AIza", "eyJ", "-----BEGIN", "sk-", "xox", "sk_", "rk_", ":", "vk-"}, " ") + " ") + strings.Repeat("a ", 512)
		s["reason"] = s["reason"].(string)[:1024]
	})
	raTrig["metadata"] = m{"name": long(63), "namespace": long(63)}
	big := func(name, user, op, res string, o, old map[string]any) request {
		r := rq(name, user, op, res, long(63), o, old)
		return r
	}
	st := func(o map[string]any, status m) map[string]any { return withStatus(o, status) }
	var tools256 []any
	for i := 0; i < 256; i++ {
		tools256 = append(tools256, long(160))
	}
	tpvStatus := st(tpv, m{"observedGeneration": int64(1), "conditions": []any{}, "hash": hashB, "state": "Approved", "approvals": []any{}, "tools": tools256, "gateway": "g", "controller": m{"a": "b"}})
	sreq := big("big tpv status", controller, "UPDATE", "toolprofileversions", tpvStatus, tpv)
	sreq.Sub = "status"
	cases := map[string]request{
		"the largest server version, create":  big("big tsv create", long(256), "CREATE", "toolserverversions", tsv, nil),
		"the largest server version, update":  big("big tsv update", long(256), "UPDATE", "toolserverversions", tsv, tsv),
		"the largest profile version, create": big("big tpv create", long(256), "CREATE", "toolprofileversions", tpv, nil),
		"the largest profile version, update": big("big tpv update", long(256), "UPDATE", "toolprofileversions", tpv, tpv),
		"the largest approval, create":        big("big ra create", long(256), "CREATE", "registryapprovals", ra, nil),
		"the largest profile status write":    sreq,
	}
	// bound of its own: with every literal present the regex of every shape runs over 1,024 characters, still far below the API server's budget
	const costBoundTriggered = 25_000
	bounds := map[string]int64{}
	cases["the largest approval with every secret literal in the reason, create"] = rq("big ra triggers", long(256), "CREATE", "registryapprovals", long(63), raTrig, nil)
	bounds["the largest approval with every secret literal in the reason, create"] = costBoundTriggered
	for name, req := range cases {
		saved := costBudget
		var found int64
		for _, b := range []int64{100, 200, 500, 1_000, 2_000, 3_000, 4_000, 5_000, 7_500, 10_000, 15_000, 20_000, 25_000, 50_000, 100_000, 1_000_000} {
			costBudget = b
			if v := e.eval(req); v.Allowed {
				found = b
				break
			}
		}
		costBudget = saved
		t.Logf("%s: allowed with a cost budget of %d (the API server's is %d)", name, found, saved)
		bound := int64(costBound)
		if b, ok := bounds[name]; ok {
			bound = b
		}
		if found == 0 || found > bound {
			t.Errorf("%s: first budget that allows it: %d, above the bound of %d units", name, found, bound)
		}
	}
}

// Wiring: both policies fail closed, have a Deny binding and a message on each validation; the one for every user has no match condition, the other
// is limited to the controller's ServiceAccount.
func TestRegistryPoliciesAreWiredSafely(t *testing.T) {
	r := render(t, registrySets...)
	bound := map[string]bool{}
	for _, b := range r.Bindings {
		if len(b.Spec.ValidationActions) != 1 || string(b.Spec.ValidationActions[0]) != "Deny" {
			t.Errorf("binding %s must have exactly the action Deny", b.Name)
		}
		bound[b.Spec.PolicyName] = true
	}
	found := map[string]bool{}
	for _, p := range r.Policies {
		if !strings.Contains(p.Name, "registry") {
			continue
		}
		found[p.Name] = true
		if !bound[p.Name] {
			t.Errorf("policy %s has no binding", p.Name)
		}
		if p.Spec.FailurePolicy == nil || string(*p.Spec.FailurePolicy) != "Fail" {
			t.Errorf("policy %s must have failurePolicy Fail", p.Name)
		}
		for _, v := range p.Spec.Validations {
			if v.Message == "" {
				t.Errorf("policy %s: a validation has no message", p.Name)
			}
		}
		for _, rr := range p.Spec.MatchConstraints.ResourceRules {
			for _, op := range rr.Operations {
				if op == "CONNECT" {
					t.Errorf("policy %s matches CONNECT", p.Name)
				}
			}
		}
		everyone := p.Name == "openagentix-registry-guard"
		if p.Name == gwStatusGuard {
			continue // it judges the gateways' own accounts, not the controller: see registry_gateway_status_test.go
		}
		if p.Name == gwIdentityPolicy {
			// it judges every account but the controller (ADR 0033 Amendment 8): see registry_gateway_identity_test.go
			ok := false
			for _, mc := range p.Spec.MatchConditions {
				ok = ok || strings.Contains(mc.Expression, `!= "system:serviceaccount:`+releaseNamespace+`:openagentix-control-plane"`)
			}
			if !ok {
				t.Errorf("%s must leave the controller's ServiceAccount to the gateway guard", p.Name)
			}
			continue
		}
		if everyone && len(p.Spec.MatchConditions) != 0 {
			t.Errorf("%s is for every user: no match condition", p.Name)
		}
		if !everyone && (len(p.Spec.MatchConditions) == 0 || !strings.Contains(p.Spec.MatchConditions[0].Expression, "system:serviceaccount:"+releaseNamespace+":openagentix-control-plane")) {
			t.Errorf("%s must be limited to the controller's ServiceAccount", p.Name)
		}
	}
	// the two of slice 1, the output guard of the tool gateways (ADR 0033 Amendment 7), the status policy and the identity policy (Amendment 8)
	if len(found) != 6 || !found["openagentix-control-plane-guard-registry-gateway"] || !found[gwStatusGuard] || !found[gwIdentityPolicy] || !found["openagentix-control-plane-guard-registry-link"] {
		t.Fatalf("want the two registry policies, the gateway policy, the gateway status policy, the identity policy and the link policy (Amendment 10), got %v", found)
	}
	// the registry kinds are left to the policies above: the controller's catch-all policy excludes them
	for _, p := range r.Policies {
		if p.Name != "openagentix-control-plane-guard-other" {
			continue
		}
		ex := false
		for _, rr := range p.Spec.MatchConstraints.ExcludeResourceRules {
			for _, res := range rr.Resources {
				ex = ex || res == "registryapprovals"
			}
		}
		if !ex {
			t.Error("guard-other must exclude the registry kinds (they have their own policy)")
		}
	}
}

// With the registry off the chart renders none of it: no policy, no CRD.
func TestRegistryOffRendersNoRegistryPolicy(t *testing.T) {
	r := render(t)
	for _, p := range r.Policies {
		if strings.Contains(p.Name, "registry") {
			t.Errorf("the default render has the policy %s", p.Name)
		}
		for _, rr := range p.Spec.MatchConstraints.ExcludeResourceRules {
			for _, res := range rr.Resources {
				if strings.Contains(res, "registry") {
					t.Errorf("the default render's %s excludes %s", p.Name, res)
				}
			}
		}
	}
}

// guard-other keeps refusing the controller's writes of anything else, with the registry on: the exclusion is for the five kinds only.
func TestRegistryOnGuardOtherStillRefusesAnythingElse(t *testing.T) {
	e := regEngine(t)
	runReg(t, e, []regCase{
		{allow: deny, msg: "the control plane may only write", req: request{Name: "deny: the controller creates a ToolHive object", User: controller, Op: "CREATE", Group: "toolhive.stacklok.dev", Resource: "virtualmcpservers", Namespace: "other-team", ObjName: "x", Object: m{"metadata": m{"name": "x"}}}},
		{allow: deny, msg: "the control plane may only write", req: request{Name: "deny: the controller creates a toolservers object of ANOTHER group", User: controller, Op: "CREATE", Group: "example.com", Resource: "toolservers", Namespace: "kagent", ObjName: "x", Object: m{"metadata": m{"name": "x"}}}},
	})
}

// The status of each kind as the controller really writes it (the files are written by the controller's own test, internal/registryctl): the controller's
// ServiceAccount may patch it, nobody else may, and the same patch with another spec is refused. The guard is tried with what the controller sends.
func TestRegistryGuardAcceptsTheStatusTheControllerWrites(t *testing.T) {
	e := regEngine(t)
	var cases []regCase
	// the scene where everything is approved, and one directory per other scene (retired, blocked, a list of approvals at its cap)
	const root = "../../../services/control-plane/internal/registryctl/testdata"
	scenes := []string{root}
	more, _ := filepath.Glob(root + "/scenes/*")
	if len(more) < 3 {
		t.Fatalf("the controller's test writes at least three more scenes under %s/scenes, found %v", root, more)
	}
	scenes = append(scenes, more...)
	for _, sc := range scenes {
		for _, res := range registryResources {
			b, err := os.ReadFile(sc + "/status-" + res + ".json")
			if err != nil {
				t.Fatal(err)
			}
			var st m
			if err := json.Unmarshal(b, &st); err != nil {
				t.Fatal(err)
			}
			base := baseOf(res)
			mk := func(name, user string, o map[string]any) regCase {
				r := rq(name, user, "UPDATE", res, rgTeam, o, base)
				r.Sub = "status"
				return regCase{allow: allow, req: r}
			}
			scene := filepath.Base(sc)
			cases = append(cases, mk("allow: the controller writes the status it really writes for "+res+" ("+scene+")", controller, withStatus(base, st)))
			for _, u := range []string{"alice", rgBreak} {
				c := mk("deny: "+u+" writes the same status of "+res+" ("+scene+")", u, withStatus(base, st))
				c.allow, c.msg = deny, "only the control plane may write the status of a registry object"
				cases = append(cases, c)
			}
			changed := withStatus(edit(base, func(s m) { s["description"], s["publishedBy"], s["reason"] = "x", "x", "x" }), st)
			c := mk("deny: the controller writes that status and changes the spec of "+res+" ("+scene+")", controller, changed)
			c.allow, c.msg = deny, "the control plane may only change the status of a registry object"
			cases = append(cases, c)
		}
	}
	a, d := runReg(t, e, cases)
	t.Logf("the controller's real status: %d cases (%d allowed, %d refused)", len(cases), a, d)
}

// A seeded version is made by Helm or a GitOps applier: whoever runs the installer, a name that the chart cannot know when it renders. So a chart- version in
// the platform namespace from a platform approver identity may carry the fixed publishedBy "platform:chart" (ADR 0033 Amendment 11), and nothing else may.
// Without this the content hash (which holds publishedBy) would change with the person who installs.
func TestRegistryGuardSeededVersionsMayCarryThePlatformPublisher(t *testing.T) {
	e := regEngine(t)
	const msgBy = "publishedBy must be the name of the user who publishes the version"
	const msgChart = "version strings that start with chart- are reserved to the platform approver identities"
	chartTSV := func(by string) map[string]any {
		o := tsvBy(by)
		o["metadata"].(m)["name"] = "vulndb.chart-1a2b3c4d"
		o["spec"].(m)["version"] = "chart-1a2b3c4d"
		return o
	}
	chartTPV := func(by string) map[string]any {
		o := edit(tpvBy(by), func(s m) { s["servers"].([]any)[0].(m)["toolServerVersion"].(m)["namespace"] = rgPlatform })
		o["metadata"].(m)["name"] = "lookup.chart-1a2b3c4d"
		o["spec"].(m)["version"] = "chart-1a2b3c4d"
		return o
	}
	plainTSV := func(by string) map[string]any { return tsvBy(by) }
	cases := []regCase{
		{allow: allow, req: rq("allow: a chart- server version with publishedBy platform:chart from the platform applier in the platform namespace", rgPlatApp, "CREATE", "toolserverversions", rgPlatform, chartTSV("platform:chart"), nil)},
		{allow: allow, req: rq("allow: a chart- profile version with publishedBy platform:chart from the platform applier in the platform namespace", rgPlatApp, "CREATE", "toolprofileversions", rgPlatform, chartTPV("platform:chart"), nil)},
		{allow: deny, msg: msgBy, req: rq("deny: a chart- server version that names another person as publisher, from the platform applier", rgPlatApp, "CREATE", "toolserverversions", rgPlatform, chartTSV("alice"), nil)},
		{allow: deny, msg: msgBy, req: rq("deny: a server version that is not chart- with publishedBy platform:chart, from the platform applier", rgPlatApp, "CREATE", "toolserverversions", rgPlatform, plainTSV("platform:chart"), nil)},
		{allow: deny, msg: msgBy, req: rq("deny: a server version that is not chart- with publishedBy platform:chart, from a team user", "alice", "CREATE", "toolserverversions", rgTeam, plainTSV("platform:chart"), nil)},
		{allow: deny, msg: msgChart, req: rq("deny: a chart- server version with publishedBy platform:chart from a team user in the platform namespace", "alice", "CREATE", "toolserverversions", rgPlatform, chartTSV("platform:chart"), nil)},
		{allow: deny, msg: msgChart, req: rq("deny: a chart- server version with publishedBy platform:chart from the platform applier in a team namespace", rgPlatApp, "CREATE", "toolserverversions", rgTeam, chartTSV("platform:chart"), nil)},
		{allow: deny, msg: msgChart, req: rq("deny: a chart- server version with publishedBy platform:chart from a break-glass identity (it is not a platform approver identity)", rgBreak, "CREATE", "toolserverversions", rgPlatform, chartTSV("platform:chart"), nil)},
		{allow: deny, msg: msgBy, req: rq("deny: a chart- profile version that names another person as publisher, from the platform applier", rgPlatApp, "CREATE", "toolprofileversions", rgPlatform, chartTPV("mallory"), nil)},
	}
	a, d := runReg(t, e, cases)
	t.Logf("seeded publisher: %d cases (%d allowed, %d refused)", len(cases), a, d)
}
