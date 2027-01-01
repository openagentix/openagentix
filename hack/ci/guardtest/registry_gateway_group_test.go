package guardtest

// The step-aside of the other guards is made from the same (group, resource) list as the gateway guard's resourceRules. A labelled object of a same-named
// resource in another API group was judged by no policy in the first version (allowed with no policy matched).

import "testing"

const gwGuardName = "openagentix-control-plane-guard-registry-gateway"

var sevenResources = []string{"virtualmcpservers", "mcpgroups", "mcpserverentries", "mcpexternalauthconfigs", "serviceaccounts", "rolebindings", "networkpolicies"}

func TestASameNamedResourceOfAnotherGroupIsNeverReleasedFromEveryGuard(t *testing.T) {
	e, tns := gwEngine(t)
	real := map[string]string{"virtualmcpservers": "toolhive.stacklok.dev", "mcpgroups": "toolhive.stacklok.dev", "mcpserverentries": "toolhive.stacklok.dev",
		"mcpexternalauthconfigs": "toolhive.stacklok.dev", "serviceaccounts": "", "rolebindings": "rbac.authorization.k8s.io", "networkpolicies": "networking.k8s.io"}
	groups := []string{"crd.projectcalico.org", "projectcalico.org", "example.invalid", "toolhive.stacklok.dev", "rbac.authorization.k8s.io", "networking.k8s.io", "", "toolhive.stacklok.dev.example.invalid"}
	n, foreign := 0, 0
	for _, res := range sevenResources {
		for _, g := range groups {
			obj := m{"apiVersion": g + "/v1", "kind": "X", "metadata": gwSet(tns)["networkpolicies"]["metadata"], "spec": m{"anything": "x"}}
			for _, op := range []string{"CREATE", "UPDATE", "DELETE"} {
				req := request{Name: "grp", User: gwController, Op: op, Group: g, Resource: res, Namespace: tns, ObjName: cgw, Object: obj}
				switch op {
				case "UPDATE":
					req.Old = obj
				case "DELETE":
					req.Object, req.Old = nil, obj
				}
				v := e.eval(req)
				n++
				// the invariant: some guard matches every request of the controller in the tools namespace, and a request that the gateway guard does not
				// match is matched by another guard
				if len(v.Matched) == 0 {
					t.Errorf("%s/%s %s: no guard matches (allowed=%v)", g, res, op, v.Allowed)
				}
				if g != real[res] {
					foreign++
					if v.Allowed || contains(v.Matched, gwGuardName) {
						t.Errorf("%s/%s %s is another group's resource: allowed=%v matched=%v, want refused by the other guards", g, res, op, v.Allowed, v.Matched)
					}
				}
			}
		}
	}
	t.Logf("%d requests judged, %d of another group's resources", n, foreign)
}

// Every request that the other guards release is matched by the gateway guard (the step-aside never outruns the guard's own rules), and a subresource is not released.
func TestEveryRequestTheOtherGuardsReleaseIsMatchedByTheGatewayGuard(t *testing.T) {
	e, tns := gwEngine(t)
	for _, res := range sevenResources {
		g := groupOf(res)
		for _, sub := range []string{"", "status", "token", "scale", "finalizers"} {
			for _, op := range []string{"CREATE", "UPDATE", "DELETE"} {
				o := gwSet(tns)[res]
				req := request{Name: "r", User: gwController, Op: op, Group: g, Resource: res, Sub: sub, Namespace: tns, ObjName: cgw, Object: o}
				switch op {
				case "UPDATE":
					req.Old = gwSet(tns)[res]
				case "DELETE":
					req.Object, req.Old = nil, o
				}
				v := e.eval(req)
				released := !contains(v.Matched, "openagentix-control-plane-guard-other") && !contains(v.Matched, "openagentix-control-plane-guard-workload-serviceaccounts") && !contains(v.Matched, "openagentix-control-plane-guard-workload")
				if released && !contains(v.Matched, gwGuardName) {
					t.Errorf("%s/%s sub=%q %s: released by the others and not matched by the gateway guard: %v", g, res, sub, op, v.Matched)
				}
				if sub != "" && contains(v.Matched, gwGuardName) {
					t.Errorf("%s/%s sub=%q %s: a subresource is matched by the gateway guard", g, res, sub, op)
				}
			}
		}
	}
}

// Round 3: the step-aside is paired with the operations the gateway guard matches. An operation that the gateway guard does not match (a CONNECT, or any name
// that is not CREATE, UPDATE or DELETE) on a labelled object of the seven kinds is judged by another guard, never released by both.
func TestAnOperationTheGatewayGuardDoesNotMatchIsJudgedByAnotherGuardOnALabelledObject(t *testing.T) {
	e, tns := gwEngine(t)
	for _, res := range sevenResources {
		for _, op := range []string{"CONNECT", "PATCH", "GET", "LIST", "WATCH"} {
			o := gwSet(tns)[res]
			req := request{Name: "r", User: gwController, Op: op, Group: groupOf(res), Resource: res, Namespace: tns, ObjName: cgw, Object: o}
			v := e.eval(req)
			if contains(v.Matched, gwGuardName) {
				t.Errorf("%s %s: matched by the gateway guard, so the test does not test what it says: %v", res, op, v.Matched)
			}
			if len(v.Matched) == 0 {
				t.Errorf("%s %s on a labelled object: judged by no guard at all (allowed=%v)", res, op, v.Allowed)
			}
		}
	}
}
