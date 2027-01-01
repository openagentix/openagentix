package guardtest

// A registry gateway's account may write the status of its own VirtualMCPServer and of no other: the shared Role cannot say that (the controller must not create
// Roles), so an admission policy does. The readiness that the status controller reads is that status.

import "testing"

const gwStatusGuard = "openagentix-registry-gateway-status"

func TestARegistryGatewayAccountWritesTheStatusOfItsOwnObjectOnly(t *testing.T) {
	e, tns := gwEngine(t)
	acct := func(n string) string { return "system:serviceaccount:" + tns + ":" + n }
	other := "tp-other-0123456789abcdef"
	status := func(user, name string) verdict {
		o := gwSet(tns)["virtualmcpservers"]
		return e.eval(request{Name: "st", User: user, Op: "UPDATE", Group: "toolhive.stacklok.dev", Resource: "virtualmcpservers", Sub: "status", Namespace: tns, ObjName: name, Object: o, Old: o})
	}
	if v := status(acct(cgw), cgw); !v.Allowed || !contains(v.Matched, gwStatusGuard) {
		t.Errorf("own gateway: allowed=%v matched=%v %v", v.Allowed, v.Matched, v.Why)
	}
	for _, c := range []struct{ what, user, name string }{
		{"another registry gateway", acct(cgw), other},
		{"the chart gateway tools", acct(cgw), "tools"},
		{"the chart gateway tools-lookup", acct(cgw), "tools-lookup"},
		{"a registry account prefix in front of a longer name", acct(cgw), cgw + "-x"},
	} {
		if v := status(c.user, c.name); v.Allowed || !contains(v.Matched, gwStatusGuard) {
			t.Errorf("%s: allowed=%v matched=%v", c.what, v.Allowed, v.Matched)
		}
	}
	// controls: what the policy does not judge stays as it was
	for _, c := range []struct{ what, user string }{
		{"the controller", gwController},
		{"the operator", "system:serviceaccount:toolhive-system:toolhive-operator"},
		{"the chart gateway's own account", acct("tools-lookup")},
		{"an account of another namespace with the same name", "system:serviceaccount:other:" + cgw},
		{"a cluster admin", "kubernetes-admin"},
	} {
		if v := status(c.user, "tools-lookup"); contains(v.Matched, gwStatusGuard) {
			t.Errorf("%s is not judged by the status policy: %v", c.what, v.Matched)
		}
	}
	// only status, only UPDATE, only this kind
	o := gwSet(tns)["virtualmcpservers"]
	for _, sub := range []string{"", "scale"} {
		v := e.eval(request{Name: "st", User: acct(cgw), Op: "UPDATE", Group: "toolhive.stacklok.dev", Resource: "virtualmcpservers", Sub: sub, Namespace: tns, ObjName: other, Object: o, Old: o})
		if contains(v.Matched, gwStatusGuard) {
			t.Errorf("sub=%q is not judged by the status policy", sub)
		}
	}
}

func TestTheStatusPolicyCostsLittle(t *testing.T) {
	e, tns := gwEngine(t)
	o := gwSet(tns)["virtualmcpservers"]
	req := request{Name: "st", User: "system:serviceaccount:" + tns + ":" + cgw, Op: "UPDATE", Group: "toolhive.stacklok.dev", Resource: "virtualmcpservers", Sub: "status", Namespace: tns, ObjName: cgw, Object: o, Old: o}
	saved := costBudget
	defer func() { costBudget = saved }()
	lo, hi := int64(0), int64(100000)
	for lo < hi {
		mid := (lo + hi) / 2
		costBudget = mid
		if e.eval(req).Allowed {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	t.Logf("status policy: allowed with a cost budget of %d (the API server's is %d)", lo, saved)
	if lo >= 100000 || lo > 2000 {
		t.Errorf("cost %d", lo)
	}
}
