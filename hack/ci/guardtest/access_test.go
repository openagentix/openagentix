package guardtest

// ADR 0016: the admission guard of AgentAccess. The rendered policies are executed with the Kubernetes CEL code: the access list the controller may write
// (the largest allowed list included, which also measures the cost of the per-value checks), the status of a rule, and the namespace rule for every user.

import (
	"fmt"
	"strings"
	"testing"
)

var accessSets = []string{
	"controlPlane.apiServerCIDRs={172.18.0.0/24}",
	"controlPlane.agentAccess.enabled=true",
	"controlPlane.agentAccess.consolePlayground=true",
	"controlPlane.policy.access.callerNamespaces={ci,teams}",
	"controlPlane.policy.access.allowedMethods={SendMessage,GetTask}",
	"console.enabled=true",
	"console.playground.enabled=true",
	"console.playground.allChartAgents=true",
	"console.playground.stream=true", // the console's chart rule then holds SendStreamingMessage, which allowedMethods does not list
}

const (
	accGate = "openagentix-gateway"
	accList = "a2a-gate-access"
)

// longestEntry is the longest value the guard must allow: a ServiceAccount name of 100 characters, a user id of 128 that starts with its caller, eight methods.
func longestEntry() string {
	sa := strings.Repeat("a", 100)
	p := "access:ci:" + sa + ":"
	return "caller=ci/" + sa + " user=exact:" + p + strings.Repeat("u", 128-len(p)) + " methods=" + strings.TrimSuffix(strings.Repeat("SendMessage,", 8), ",")
}

func accessCM(data m, mod ...func(md m)) m {
	md := m{"name": accList, "namespace": accGate, "labels": m{"app": "a2a-gate"}}
	for _, f := range mod {
		f(md)
	}
	o := m{"apiVersion": "v1", "kind": "ConfigMap", "metadata": md}
	if data != nil {
		o["data"] = data
	}
	return o
}

func TestAccessListGuard(t *testing.T) {
	r := render(t, accessSets...)
	e, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	good := "caller=ci/smoke user=exact:access:ci:smoke:smoke methods=SendMessage"
	upd := func(name string, data m, ok bool, mod ...func(md m)) expectation {
		return expectation{allow: ok, req: request{Name: name, User: controller, Op: "UPDATE", Resource: "configmaps", Namespace: accGate, ObjName: accList,
			Object: accessCM(data, mod...), Old: accessCM(m{"old.agent": good})}}
	}
	one := func(v string) m { return m{"smoke.helper": v} }
	// the largest list: 500 entries, each as long as a value can be (a user id starts with its caller, so a long ServiceAccount name leaves less of the 128 bytes; eight methods)
	big := m{}
	mk := func(i int) string {
		return longestEntry()
	}
	if got := len(mk(0)); got > 512 || got < 300 {
		t.Fatalf("the fixture value is %d bytes, want 300 to 512", got)
	}
	for i := 0; i < 500; i++ {
		big[fmt.Sprintf("r%03d.agent%03d", i, i)] = mk(i)
	}
	over := m{}
	for k, v := range big {
		over[k] = v
	}
	over["one.more"] = good
	cases := []expectation{
		upd("allow the empty list", m{}, allow),
		upd("allow one grant", one(good), allow),
		upd("allow a prefix rule and a fixed rule", m{"a.x": "caller=teams/b user=prefix:access:teams:b:team-b: methods=SendMessage,GetTask", "b.x": "caller=ci/c user=fixed:access:ci:c:bot methods=GetTask"}, allow),
		upd("allow the console's own ServiceAccount (the grantee)", one("caller=openagentix-system/openagentix-console user=prefix:console: methods=SendMessage"), allow),
		upd("allow the largest list: 500 entries of 512 bytes (measures the cost of the per-value checks)", big, allow),
		upd("allow the console's grant with the methods of its own chart rule", one("caller=openagentix-system/openagentix-console user=prefix:console: methods=SendMessage,SendStreamingMessage"), allow),
		upd("deny a method that only the console holds, for another caller", one("caller=ci/smoke user=exact:access:ci:smoke:smoke methods=SendStreamingMessage"), deny),
		upd("deny the console with the id space of another caller", one("caller=openagentix-system/openagentix-console user=prefix:access:ci:smoke: methods=SendMessage"), deny),
		upd("deny the console with an exact user id of a person", one("caller=openagentix-system/openagentix-console user=exact:admin@kagent.dev methods=SendMessage"), deny),
		upd("deny the console with the id space of a chart caller", one("caller=openagentix-system/openagentix-console user=prefix:telegram: methods=SendMessage"), deny),
		upd("deny a method of the operator's list for the console (its chart rule decides)", one("caller=openagentix-system/openagentix-console user=prefix:console: methods=GetTask"), deny),
		upd("deny a user id that does not start with its caller", one("caller=ci/smoke user=exact:smoke methods=SendMessage"), deny),
		upd("deny the user id of another caller", one("caller=ci/smoke user=exact:access:teams:b:x methods=SendMessage"), deny),
		upd("deny a user id of a longer ServiceAccount name", one("caller=ci/smoke user=exact:access:ci:smoke.x:a methods=SendMessage"), deny),
		upd("deny an exact user id with nothing after the caller", one("caller=ci/smoke user=exact:access:ci:smoke: methods=SendMessage"), deny),
		upd("deny a fixed user id with nothing after the caller", one("caller=ci/smoke user=fixed:access:ci:smoke: methods=SendMessage"), deny),
		upd("deny a runtime default user id", one("caller=ci/smoke user=exact:admin@kagent.dev methods=SendMessage"), deny),
		upd("allow a prefix that is exactly the caller's own", one("caller=ci/smoke user=prefix:access:ci:smoke: methods=SendMessage"), allow),
		upd("deny 501 entries", over, deny),
		upd("deny a value of 513 bytes", one(good+strings.Repeat(" ", 0)+strings.Repeat(",SendMessage", 40)), deny),
		upd("deny a caller namespace the operator did not allow", one("caller=prod/smoke user=exact:x methods=SendMessage"), deny),
		upd("deny a chart namespace as a caller", one("caller=openagentix-gateway/smoke user=exact:x methods=SendMessage"), deny),
		upd("deny kube-system as a caller", one("caller=kube-system/smoke user=exact:x methods=SendMessage"), deny),
		upd("deny another ServiceAccount of the console's namespace", one("caller=openagentix-system/other user=prefix:console: methods=SendMessage"), deny),
		upd("deny caller without a namespace", one("caller=/smoke user=exact:x methods=SendMessage"), deny),
		upd("deny a method the operator did not allow (CancelTask)", one("caller=ci/smoke user=exact:x methods=CancelTask"), deny),
		upd("deny ListTasks", one("caller=ci/smoke user=exact:x methods=ListTasks"), deny),
		upd("deny a push notification method", one("caller=ci/smoke user=exact:x methods=CreateTaskPushNotificationConfig"), deny),
		upd("deny a memory method", one("caller=ci/smoke user=exact:x methods=SendMessage,memory"), deny),
		upd("deny nine methods", one("caller=ci/smoke user=exact:x methods="+strings.TrimSuffix(strings.Repeat("SendMessage,", 9), ",")), deny),
		upd("deny a fourth field", one(good+" memory=true"), deny),
		upd("deny a missing field", one("caller=ci/smoke methods=SendMessage"), deny),
		upd("deny two spaces", one("caller=ci/smoke  user=exact:x methods=SendMessage"), deny),
		upd("deny a trailing space", one(good+" "), deny),
		upd("deny a newline", one(good+"\n"), deny),
		upd("deny the fields in another order", one("user=exact:x caller=ci/smoke methods=SendMessage"), deny),
		upd("deny a URL as a user id", one("caller=ci/smoke user=exact:https://evil.example methods=SendMessage"), deny),
		upd("deny an upper case user id", one("caller=ci/smoke user=exact:CI methods=SendMessage"), deny),
		upd("deny an unknown user id kind", one("caller=ci/smoke user=regex:.* methods=SendMessage"), deny),
		upd("deny a user id of 129 characters", one("caller=ci/smoke user=exact:"+strings.Repeat("a", 129)+" methods=SendMessage"), deny),
		upd("deny a key that is not two labels", m{"smoke": good}, deny),
		upd("deny a key with three labels", m{"a.b.c": good}, deny),
		upd("deny an upper case key", m{"Smoke.helper": good}, deny),
		upd("deny a key that is a URL", m{"http://evil.example": good}, deny),
		upd("deny a value that is not a string", m{"smoke.helper": int64(1)}, deny),
		upd("deny a change of the labels", one(good), deny, func(md m) { md["labels"] = m{"app": "other"} }),
		upd("deny an annotation", one(good), deny, func(md m) { md["annotations"] = m{"x": "y"} }),
		upd("deny a finalizer", one(good), deny, func(md m) { md["finalizers"] = []any{"x"} }),
		{allow: deny, req: request{Name: "deny binaryData", User: controller, Op: "UPDATE", Resource: "configmaps", Namespace: accGate, ObjName: accList,
			Object: func() m { o := accessCM(one(good)); o["binaryData"] = m{"x": "eA=="}; return o }(), Old: accessCM(nil)}},
		{allow: deny, req: request{Name: "deny immutable", User: controller, Op: "UPDATE", Resource: "configmaps", Namespace: accGate, ObjName: accList,
			Object: func() m { o := accessCM(one(good)); o["immutable"] = true; return o }(), Old: accessCM(nil)}},
		{allow: deny, req: request{Name: "deny CREATE of the access list", User: controller, Op: "CREATE", Resource: "configmaps", Namespace: accGate, ObjName: accList, Object: accessCM(one(good))}},
		{allow: deny, req: request{Name: "deny DELETE of the access list", User: controller, Op: "DELETE", Resource: "configmaps", Namespace: accGate, ObjName: accList, Old: accessCM(one(good))}},
		{allow: deny, req: request{Name: "deny another ConfigMap at the gate", User: controller, Op: "UPDATE", Resource: "configmaps", Namespace: accGate, ObjName: "a2a-gate-rules",
			Object: m{"apiVersion": "v1", "kind": "ConfigMap", "metadata": m{"name": "a2a-gate-rules", "namespace": accGate}, "data": m{"rules.json": "{}"}},
			Old:    m{"apiVersion": "v1", "kind": "ConfigMap", "metadata": m{"name": "a2a-gate-rules", "namespace": accGate}}}},
		{allow: allow, unmatched: true, req: request{Name: "another user may edit the list (RBAC decides, the guard looks at the controller only)", User: "alice", Op: "UPDATE", Resource: "configmaps", Namespace: accGate, ObjName: accList,
			Object: accessCM(one("anything")), Old: accessCM(nil)}},
	}
	allowedN, deniedN := runCases(t, e, cases)
	t.Logf("access list guard: %d cases (%d allowed, %d refused)", len(cases), allowedN, deniedN)
	if deniedN < 30 {
		t.Errorf("the suite shrank: %d refused cases", deniedN)
	}
}

// The cost of the per-value checks (ADR 0016, "Admission policies"): the largest list must be judged within 1,000,000 of the cost units the API server counts
// (its own budget per policy is 10,000,000). The ladder below finds the cheapest budget that still allows the list; the test fails above 1,000,000.
func TestAccessListGuardCostOfTheLargestList(t *testing.T) {
	r := render(t, accessSets...)
	e, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	val := longestEntry()
	data := m{}
	for i := 0; i < 500; i++ {
		data[fmt.Sprintf("r%03d.agent%03d", i, i)] = val
	}
	req := request{Name: "largest list", User: controller, Op: "UPDATE", Resource: "configmaps", Namespace: accGate, ObjName: accList, Object: accessCM(data), Old: accessCM(nil)}
	saved := costBudget
	defer func() { costBudget = saved }()
	var found int64
	for _, b := range []int64{50_000, 100_000, 200_000, 300_000, 500_000, 750_000, 1_000_000, 2_000_000, 5_000_000, 10_000_000} {
		costBudget = b
		if v := e.eval(req); v.Allowed {
			found = b
			break
		}
	}
	t.Logf("the largest list (500 entries of %d bytes) is allowed with a cost budget of %d (the API server's budget is %d)", len(val), found, saved)
	if found == 0 || found > 1_000_000 {
		t.Fatalf("the cost of the largest list is above 1,000,000 (first budget that allows it: %d): lower the ceilings of the entries together in the gate, the controller and the policy", found)
	}
}

// With no caller namespace and no grantee the list may only be empty.
func TestAccessListGuardClosedWithNoCallerNamespace(t *testing.T) {
	sets := []string{"controlPlane.apiServerCIDRs={172.18.0.0/24}", "controlPlane.agentAccess.enabled=true"}
	r := render(t, sets...)
	e, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	good := "caller=ci/smoke user=exact:access:ci:smoke:smoke methods=SendMessage"
	upd := func(name string, data m, ok bool) expectation {
		return expectation{allow: ok, req: request{Name: name, User: controller, Op: "UPDATE", Resource: "configmaps", Namespace: accGate, ObjName: accList, Object: accessCM(data), Old: accessCM(nil)}}
	}
	runCases(t, e, []expectation{
		upd("allow the empty list with no caller namespace", m{}, allow),
		upd("deny any grant with no caller namespace", m{"a.b": good}, deny),
	})
}

func TestAccessStatusAndNamespaceGuard(t *testing.T) {
	r := render(t, accessSets...)
	e, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	rule := func(mod ...func(o m)) m {
		o := m{"apiVersion": "openagentix.io/v1alpha1", "kind": "AgentAccess",
			"metadata": m{"name": "smoke", "namespace": "kagent", "labels": m{"a": "b"}},
			"spec":     m{"caller": m{"serviceAccount": m{"namespace": "ci", "name": "smoke"}}, "agents": []any{m{"name": "helper"}}, "userId": m{"exact": "ci:smoke"}, "methods": []any{"SendMessage"}},
			"status":   m{"observedGeneration": int64(1), "conditions": []any{}, "caller": "serviceaccount:ci/smoke", "agents": []any{}, "methods": []any{}, "violations": []any{}, "controller": m{"listHash": "abc"}}}
		for _, f := range mod {
			f(o)
		}
		return o
	}
	st := func(name string, ok bool, o, old m) expectation {
		return expectation{allow: ok, req: request{Name: name, User: controller, Op: "UPDATE", Group: "openagentix.io", Resource: "agentaccesses", Sub: "status", Namespace: "kagent", ObjName: "smoke", Object: o, Old: old}}
	}
	cases := []expectation{
		st("allow the controller to patch the status of a rule", allow, rule(), rule(func(o m) { o["status"] = m{} })),
		st("deny a change of the spec through the status", deny, rule(func(o m) { o["spec"].(m)["methods"] = []any{"CancelTask"} }), rule()),
		st("deny a status key the contract does not have", deny, rule(func(o m) { o["status"].(m)["extra"] = "x" }), rule()),
		st("allow the remembered agent objects under status.controller", allow, rule(func(o m) { o["status"].(m)["controller"].(m)["agentUIDs"] = []any{m{"name": "helper", "uid": "u1"}} }), rule()),
		st("deny a controller key that is not listHash", deny, rule(func(o m) { o["status"].(m)["controller"].(m)["x"] = "y" }), rule()),
		st("deny a finalizer", deny, rule(func(o m) { o["metadata"].(m)["finalizers"] = []any{"x"} }), rule()),
		st("deny a change of the labels", deny, rule(func(o m) { o["metadata"].(m)["labels"] = m{"a": "c"} }), rule()),
		{allow: deny, req: request{Name: "deny an UPDATE of the rule itself (not the status)", User: controller, Op: "UPDATE", Group: "openagentix.io", Resource: "agentaccesses", Namespace: "kagent", ObjName: "smoke", Object: rule(), Old: rule()}},
		{allow: deny, req: request{Name: "deny CREATE of a rule", User: controller, Op: "CREATE", Group: "openagentix.io", Resource: "agentaccesses", Namespace: "kagent", ObjName: "smoke", Object: rule()}},
		{allow: deny, req: request{Name: "deny DELETE of a rule", User: controller, Op: "DELETE", Group: "openagentix.io", Resource: "agentaccesses", Namespace: "kagent", ObjName: "smoke", Old: rule()}},
		{allow: deny, req: request{Name: "deny the status of a rule in another namespace", User: controller, Op: "UPDATE", Group: "openagentix.io", Resource: "agentaccesses", Sub: "status", Namespace: "other", ObjName: "smoke", Object: rule(), Old: rule()}},
		// every user: a rule only in the agents namespace
		{allow: allow, unmatched: false, req: request{Name: "allow a user to create a rule in the agents namespace", User: "alice", Op: "CREATE", Group: "openagentix.io", Resource: "agentaccesses", Namespace: "kagent", ObjName: "smoke", Object: rule()}},
		{allow: deny, req: request{Name: "deny a user creating a rule in another namespace", User: "alice", Op: "CREATE", Group: "openagentix.io", Resource: "agentaccesses", Namespace: "team-a", ObjName: "smoke", Object: rule(func(o m) { o["metadata"].(m)["namespace"] = "team-a" })}},
		{allow: deny, req: request{Name: "deny cluster-admin creating a rule in kube-system", User: "kubernetes-admin", Op: "CREATE", Group: "openagentix.io", Resource: "agentaccesses", Namespace: "kube-system", ObjName: "smoke", Object: rule()}},
		{allow: deny, req: request{Name: "deny moving a rule by update to another namespace", User: "alice", Op: "UPDATE", Group: "openagentix.io", Resource: "agentaccesses", Namespace: "team-a", ObjName: "smoke", Object: rule(), Old: rule()}},
		// the definitions of the controller are still judged as before
		{allow: allow, unmatched: true, req: request{Name: "allow the controller to patch a definition's status (unchanged by this feature)", User: controller, Op: "UPDATE", Group: "openagentix.io", Resource: "agentdefinitions", Sub: "status", Namespace: "kagent", ObjName: "researcher",
			Object: m{"metadata": m{"name": "researcher"}}, Old: m{"metadata": m{"name": "researcher"}}}},
	}
	allowedN, deniedN := runCases(t, e, cases)
	t.Logf("access status and namespace guard: %d cases (%d allowed, %d refused)", len(cases), allowedN, deniedN)
}

// The access list policy must not widen what the key ConfigMap policy refuses: with the feature on, the key ConfigMap is still judged by its own policy only.
func TestAccessGuardLeavesTheKeyConfigMapAlone(t *testing.T) {
	r := render(t, accessSets...)
	e, err := newEngine(r.Policies)
	if err != nil {
		t.Fatal(err)
	}
	bad := expectation{allow: deny, req: request{Name: "deny a foreign entry in the key ConfigMap (still judged by guard-configmaps)", User: controller, Op: "UPDATE", Resource: "configmaps", Namespace: "agentgateway-system", ObjName: "llm-api-keys-control-plane",
		Object: m{"apiVersion": "v1", "kind": "ConfigMap", "metadata": m{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}, "data": m{"caller=ci/x": "y"}},
		Old:    m{"apiVersion": "v1", "kind": "ConfigMap", "metadata": m{"name": "llm-api-keys-control-plane", "namespace": "agentgateway-system"}}}}
	runCases(t, e, []expectation{bad})
}
