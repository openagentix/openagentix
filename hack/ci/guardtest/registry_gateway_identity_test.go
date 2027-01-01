package guardtest

// ADR 0033 Amendment 8: the identity of a registry tool gateway (the labels and annotations the controller reads to know its own objects) is the controller's
// alone. The policy openagentix-registry-gateway-identity refuses, for every account but the controller, a create of an object of the seven kinds in the tools
// namespace that carries the identity, and an update that sets, changes or removes it. It is executed with the Kubernetes CEL code, like the other policies.
// Each refusal has a control: the same write without the identity, or by the controller, or outside the scope of the policy.

import (
	"fmt"
	"strings"
	"testing"
)

const gwIdentityPolicy = "openagentix-registry-gateway-identity"

var gwKindGroups = map[string]string{
	"virtualmcpservers": "toolhive.stacklok.dev", "mcpgroups": "toolhive.stacklok.dev", "mcpserverentries": "toolhive.stacklok.dev", "mcpexternalauthconfigs": "toolhive.stacklok.dev",
	"serviceaccounts": "", "rolebindings": "rbac.authorization.k8s.io", "networkpolicies": "networking.k8s.io",
}

// plain returns an object of a kind with no identity: no label and no annotation of the controller.
func plain(set map[string]m, plural string) m {
	o := deepCopyM(set[plural])
	md := o["metadata"].(m)
	md["labels"] = m{"team": "x"}
	md["annotations"] = m{"x.example.invalid/owner": "a"}
	delete(md, "ownerReferences")
	return o
}

func deepCopyM(o m) m {
	out := m{}
	for k, v := range o {
		switch x := v.(type) {
		case m:
			out[k] = deepCopyM(x)
		case []any:
			c := make([]any, len(x))
			for i, e := range x {
				if em, ok := e.(m); ok {
					c[i] = deepCopyM(em)
				} else {
					c[i] = e
				}
			}
			out[k] = c
		default:
			out[k] = v
		}
	}
	return out
}

func mdOf(o m) m { return o["metadata"].(m) }

func TestTheIdentityOfARegistryGatewayBelongsToTheController(t *testing.T) {
	e, tns := gwEngine(t)
	set := gwSet(tns)
	builder := "system:serviceaccount:team-a:builder"
	operator := "system:serviceaccount:toolhive-system:toolhive-operator"
	admin := "kubernetes-admin"
	ev := func(user, op, plural, ns string, obj, old m) verdict {
		return e.eval(request{Name: plural, User: user, Op: op, Group: gwKindGroups[plural], Resource: plural, Namespace: ns, ObjName: cgw, Object: obj, Old: old})
	}
	judged := func(v verdict) bool { return contains(v.Matched, gwIdentityPolicy) }
	refused := func(t *testing.T, what string, v verdict) {
		t.Helper()
		if !judged(v) {
			t.Errorf("%s: the identity policy did not look at the write (matched %v)", what, v.Matched)
		}
		if v.Allowed || !v.Rule {
			t.Errorf("%s: allowed=%v by-rule=%v, want refused by a rule (%v)", what, v.Allowed, v.Rule, v.Why)
		}
		ok := false
		for _, w := range v.Why {
			ok = ok || strings.Contains(w, "belong to the controller")
		}
		if !ok {
			t.Errorf("%s: the refusal does not say why: %v", what, v.Why)
		}
	}
	passed := func(t *testing.T, what string, v verdict) {
		t.Helper()
		if !judged(v) {
			t.Errorf("%s (control): the identity policy did not look at the write (matched %v)", what, v.Matched)
		}
		if !v.Allowed {
			t.Errorf("%s (control): refused: %v", what, v.Why)
		}
	}
	for plural := range gwKindGroups {
		plural := plural
		t.Run(plural, func(t *testing.T) {
			own := set[plural] // carries the full identity
			// a create that copies the identity is refused for every account but the controller, a create without it is not
			for _, u := range []string{builder, operator, admin} {
				refused(t, u+" creates an object that copies the identity", ev(u, "CREATE", plural, tns, own, nil))
				passed(t, u+" creates an object without it", ev(u, "CREATE", plural, tns, plain(set, plural), nil))
			}
			// the controller is not judged by this policy
			if v := ev(gwController, "CREATE", plural, tns, own, nil); judged(v) {
				t.Errorf("the controller is judged by the identity policy: %v", v.Matched)
			}
			if v := ev(gwController, "UPDATE", plural, tns, own, own); judged(v) {
				t.Errorf("the controller is judged by the identity policy on an update: %v", v.Matched)
			}
			// an object that somebody else made gets the identity on an update: refused
			refused(t, "an update that adds the identity to an object of somebody else", ev(builder, "UPDATE", plural, tns, own, plain(set, plural)))
			// the identity of an object of the controller is changed, or removed: refused
			for name, change := range map[string]func(md m){
				"the gateway label changed":     func(md m) { md["labels"].(m)["openagentix.io/registry-gateway"] = "tp-other-0000000000000000" },
				"the gateway label removed":     func(md m) { delete(md["labels"].(m), "openagentix.io/registry-gateway") },
				"the managed-by label removed":  func(md m) { delete(md["labels"].(m), "app.kubernetes.io/managed-by") },
				"the managed-by label changed":  func(md m) { md["labels"].(m)["app.kubernetes.io/managed-by"] = "Helm" },
				"the version annotation":        func(md m) { md["annotations"].(m)["openagentix.io/registry-version"] = "4" },
				"the profile annotation":        func(md m) { md["annotations"].(m)["openagentix.io/registry-profile"] = "other" },
				"the namespace annotation gone": func(md m) { delete(md["annotations"].(m), "openagentix.io/registry-namespace") },
				"a new annotation of the identity": func(md m) {
					md["annotations"].(m)["openagentix.io/registry-extra"] = "x"
				},
			} {
				next := deepCopyM(own)
				change(mdOf(next))
				refused(t, "an update that changes the identity: "+name, ev(builder, "UPDATE", plural, tns, next, own))
			}
			// an update that leaves the identity as it is passes, whoever writes it: a finalizer, a spec change, another label (the operator's own writes)
			next := deepCopyM(own)
			mdOf(next)["finalizers"] = []any{"toolhive.stacklok.dev/finalizer"}
			mdOf(next)["labels"].(m)["team"] = "x"
			mdOf(next)["annotations"].(m)["toolhive.stacklok.dev/x"] = "y"
			for _, u := range []string{operator, builder} {
				passed(t, u+" writes an object of the controller and leaves the identity as it is", ev(u, "UPDATE", plural, tns, next, own))
			}
			// the same two writes in another namespace are not the business of this policy
			for _, ns := range []string{"default", "kagent", "team-a"} {
				if v := ev(builder, "CREATE", plural, ns, own, nil); judged(v) {
					t.Errorf("%s: the identity policy looked at a write in %s", plural, ns)
				}
			}
			// a delete is not judged (a cluster can always remove an object, and the controller makes it again)
			if v := ev(builder, "DELETE", plural, tns, nil, own); judged(v) {
				t.Errorf("a delete is judged by the identity policy")
			}
		})
	}
	// a subresource is not judged (a status write cannot change labels)
	if v := e.eval(request{Name: "s", User: operator, Op: "UPDATE", Group: "toolhive.stacklok.dev", Resource: "virtualmcpservers", Sub: "status", Namespace: tns, ObjName: cgw, Object: set["virtualmcpservers"], Old: set["virtualmcpservers"]}); judged(v) {
		t.Errorf("a status write is judged by the identity policy")
	}
	// a kind that is not one of the seven is not judged: the policy is as wide as the list of kinds and no wider
	if v := e.eval(request{Name: "cm", User: builder, Op: "CREATE", Group: "", Resource: "configmaps", Namespace: tns, ObjName: "x", Object: m{"metadata": mdOf(set["serviceaccounts"])}}); judged(v) {
		t.Errorf("a ConfigMap is judged by the identity policy")
	}
}

// The key sets are exact: one reserved key is enough to refuse, a key that only looks alike is not reserved, and the managed-by label is reserved only for the
// value of the controller (other owners of that label, Helm for one, are not stopped).
func TestTheReservedKeysOfTheIdentityPolicyAreExact(t *testing.T) {
	e, tns := gwEngine(t)
	set := gwSet(tns)
	builder := "system:serviceaccount:team-a:builder"
	for name, c := range map[string]struct {
		labels, annotations m
		allow               bool
	}{
		"the gateway label alone":                     {m{"openagentix.io/registry-gateway": cgw}, nil, false},
		"the version annotation alone":                {nil, m{"openagentix.io/registry-version": "3"}, false},
		"the profile label (a label with the prefix)": {m{"openagentix.io/registry-profile": "x"}, nil, false},
		"managed-by with the controller's value":      {m{"app.kubernetes.io/managed-by": "openagentix-control-plane"}, nil, false},
		"managed-by of Helm":                          {m{"app.kubernetes.io/managed-by": "Helm"}, nil, true},
		"another key of openagentix.io":               {m{"openagentix.io/agent-definition": "a"}, m{"openagentix.io/other": "b"}, true},
		"a key that ends like a reserved one":         {m{"x.example.invalid/openagentix.io/registry-gateway": "a"}, m{"x.example.invalid/openagentix.io/registry-version": "a"}, true},
		"no label and no annotation":                  {nil, nil, true},
	} {
		o := plain(set, "serviceaccounts")
		md := mdOf(o)
		delete(md, "labels")
		delete(md, "annotations")
		if c.labels != nil {
			md["labels"] = c.labels
		}
		if c.annotations != nil {
			md["annotations"] = c.annotations
		}
		v := e.eval(request{Name: name, User: builder, Op: "CREATE", Resource: "serviceaccounts", Namespace: tns, ObjName: cgw, Object: o})
		if !contains(v.Matched, gwIdentityPolicy) {
			t.Errorf("%s: not judged (matched %v)", name, v.Matched)
			continue
		}
		if v.Allowed != c.allow {
			t.Errorf("%s: allowed=%v, want %v (%v)", name, v.Allowed, c.allow, v.Why)
		}
		if !c.allow && !v.Rule {
			t.Errorf("%s: refused only by an evaluation error: %v", name, v.Why)
		}
	}
}

func TestTheIdentityPolicyIsNotRenderedWithTheRegistryOff(t *testing.T) {
	for _, p := range render(t).Policies {
		if p.Name == gwIdentityPolicy {
			t.Fatalf("the identity policy is rendered with the registry off")
		}
	}
	found := false
	for _, p := range render(t, registrySets...).Policies {
		found = found || p.Name == gwIdentityPolicy
	}
	if !found {
		t.Fatal("the identity policy is not rendered with the registry on")
	}
}

// The policy fails closed: an evaluation error refuses the write, it never lets it through.
func TestTheIdentityPolicyFailsClosed(t *testing.T) {
	r := render(t, registrySets...)
	for _, p := range r.Policies {
		if p.Name != gwIdentityPolicy {
			continue
		}
		if p.Spec.FailurePolicy == nil || string(*p.Spec.FailurePolicy) != "Fail" {
			t.Errorf("failurePolicy: %v", p.Spec.FailurePolicy)
		}
		return
	}
	t.Fatal("no policy")
}

// costBoundIdentity is the runtime cost, in CEL units, that the identity policy may spend on a worst-case write. The number was measured (the log line shows it).
const costBoundIdentity = 60_000

// An account that is judged can send a very large map: the cost of the policy grows with its size, and the largest metadata the API server admits must stay well
// under the budget of one request (1,000,000 units).
func TestTheIdentityPolicyCostOfTheLargestWritesIsUnderTheBudgetWithAMargin(t *testing.T) {
	e, tns := gwEngine(t)
	set := gwSet(tns)
	big := func(n int) (m, m) {
		l, a := m{}, m{}
		for i := 0; i < n; i++ {
			l[fmt.Sprintf("x.example.invalid/label-%04d", i)] = "v"
			a[fmt.Sprintf("x.example.invalid/annotation-%04d", i)] = strings.Repeat("a", 64)
		}
		return l, a
	}
	own := set["serviceaccounts"]
	for name, c := range map[string]struct {
		n    int
		copy bool // the identity is there on both sides (an update that leaves it): the policy compares every key
	}{
		"an update of a gateway object as the controller makes it": {0, true},
		"a create with 500 labels and 500 annotations":             {500, false},
		"an update with 500 labels and 500 annotations, reserved":  {500, true},
	} {
		l, a := big(c.n)
		obj, old := deepCopyM(own), m(nil)
		mdOf(obj)["labels"], mdOf(obj)["annotations"] = l, a
		op := "CREATE"
		if c.copy {
			for k, v := range mdOf(own)["labels"].(m) {
				l[k] = v
			}
			for k, v := range mdOf(own)["annotations"].(m) {
				a[k] = v
			}
			old = deepCopyM(obj)
			op = "UPDATE"
		} else {
			obj = plain(set, "serviceaccounts")
			mdOf(obj)["labels"], mdOf(obj)["annotations"] = l, a
		}
		req := request{Name: name, User: "system:serviceaccount:team-a:builder", Op: op, Resource: "serviceaccounts", Namespace: tns, ObjName: cgw, Object: obj, Old: old}
		if v := e.eval(req); !v.Allowed || !contains(v.Matched, gwIdentityPolicy) {
			t.Fatalf("%s: allowed=%v matched=%v %v", name, v.Allowed, v.Matched, v.Why)
		}
		saved := costBudget
		lo, hi := int64(0), int64(1_000_000)
		for lo < hi {
			mid := (lo + hi) / 2
			costBudget = mid
			if e.eval(req).Allowed {
				hi = mid
			} else {
				lo = mid + 1
			}
		}
		costBudget = saved
		t.Logf("identity policy, %s: allowed with a cost budget of %d (the API server's is %d)", name, lo, saved)
		if lo > costBoundIdentity {
			t.Errorf("%s: cost %d, above the bound of %d", name, lo, costBoundIdentity)
		}
	}
}
