package clusterread

import (
	"fmt"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// ADR 0025 Amendment 2, last round: list tools shrink instead of refusing, a placeholder for a namespace
// rule that has nothing left, an audit outcome of its own for a result that is too large, and an exact
// redaction count.

func TestNodesListTruncatesInsteadOfRefusing(t *testing.T) {
	var objs []runtime.Object
	for i := 0; i < 200; i++ {
		n := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("node-%03d", i)}}
		for j := 0; j < 8; j++ { // 200 nodes of about 1.7 KB: over the limit, and cheap to scan
			n.Spec.Taints = append(n.Spec.Taints, corev1.Taint{Key: fmt.Sprintf("taint-%02d-%s", j, strings.Repeat("k.", 50)), Value: strings.Repeat("v.", 50), Effect: corev1.TaintEffectNoSchedule})
		}
		objs = append(objs, n)
	}
	rg := newRig(t, nil, objs...)
	res, err := rg.srv.NodesList(ctx())
	if err != nil {
		t.Fatalf("a list that is too large must shrink, not be refused: %v", err)
	}
	if got := len(js(t, res)); got > maxResultBytes {
		t.Fatalf("result is %d bytes, over the limit %d", got, maxResultBytes)
	}
	if res["truncated"] != true {
		t.Errorf("truncated = %v", res["truncated"])
	}
	listed := len(dig(t, res, "nodes").([]any))
	omitted, _ := dig(t, res, "rows_omitted").(float64)
	if listed == 0 || int(omitted) == 0 || listed+int(omitted) != 200 {
		t.Errorf("listed %d + omitted %v must be 200, and both above zero", listed, omitted)
	}
	if !strings.Contains(rg.audit.String(), `"outcome":"ok"`) {
		t.Errorf("audit: %s", rg.audit.String())
	}
}

func TestServicesListTruncatesInsteadOfRefusing(t *testing.T) {
	var objs []runtime.Object
	for i := 0; i < 200; i++ {
		s := svc("rca-demo", fmt.Sprintf("s-%03d", i))
		s.Spec.Ports = nil
		for j := 0; j < 60; j++ {
			s.Spec.Ports = append(s.Spec.Ports, corev1.ServicePort{Name: fmt.Sprintf("p%02d", j), Port: int32(1000 + j)})
		}
		objs = append(objs, s)
	}
	rg := newRig(t, nil, objs...)
	res, err := rg.srv.ServicesList(ctx(), ServicesListArgs{Namespace: "rca-demo"})
	if err != nil {
		t.Fatalf("a list that is too large must shrink, not be refused: %v", err)
	}
	if got := len(js(t, res)); got > maxResultBytes {
		t.Fatalf("result is %d bytes, over the limit %d", got, maxResultBytes)
	}
	listed := len(dig(t, res, "services").([]any))
	omitted, _ := dig(t, res, "rows_omitted").(float64)
	if res["truncated"] != true || listed == 0 || listed+int(omitted) != 200 {
		t.Errorf("truncated %v, listed %d, omitted %v", res["truncated"], listed, omitted)
	}
}

func TestListThatFitsIsNotTouched(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "a"), svc("rca-demo", "b"))
	res := mustResult(rg.srv.ServicesList(ctx(), ServicesListArgs{Namespace: "rca-demo"}))
	if res["truncated"] != false {
		t.Errorf("truncated = %v", res["truncated"])
	}
	if _, ok := res["rows_omitted"]; ok {
		t.Error("rows_omitted is set on a list that fits")
	}
}

func TestEmptiedNamespaceRuleLeavesAPlaceholder(t *testing.T) {
	const canaryNS = "secret-project-ns"
	p := pod("rca-demo", "ph", "Pending")
	p.Spec.Affinity = &corev1.Affinity{PodAffinity: &corev1.PodAffinity{RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
		TopologyKey: "kubernetes.io/hostname",
		NamespaceSelector: &metav1.LabelSelector{
			MatchLabels: map[string]string{"kubernetes.io/metadata.name": canaryNS},
			MatchExpressions: []metav1.LabelSelectorRequirement{
				{Key: "kubernetes.io/metadata.name", Operator: metav1.LabelSelectorOpIn, Values: []string{canaryNS}},
				{Key: "kubernetes.io/metadata.name", Operator: metav1.LabelSelectorOpNotIn, Values: []string{canaryNS, "other-private"}},
			},
		},
	}}}}
	rg := newRig(t, nil, p)
	res := mustResult(rg.srv.PodsGet(ctx(), PodsGetArgs{Namespace: "rca-demo", Name: "ph"}))
	out := js(t, res)
	if strings.Contains(out, canaryNS) || strings.Contains(out, "other-private") {
		t.Fatalf("a namespace that is not listed is shown: %s", out)
	}
	sel, _ := dig(t, res, "pod", "affinity", "pod_affinity", "required", 0, "namespace_selector").(string)
	for _, want := range []string{"kubernetes.io/metadata.name=[not listed]", "kubernetes.io/metadata.name in ([1 not listed])", "kubernetes.io/metadata.name notin ([2 not listed])"} {
		if !strings.Contains(sel, want) {
			t.Errorf("selector %q lacks the placeholder %q: an empty selector would mean every namespace", sel, want)
		}
	}
}

func TestTooLargeHasItsOwnAuditOutcomeAndIsNotRateLimited(t *testing.T) {
	big := pod("rca-demo", "big", "Running")
	for i := 0; i < 280; i++ {
		big.Spec.Containers = append(big.Spec.Containers, corev1.Container{Name: fmt.Sprintf("c%03d", i), Image: "registry.example/" + strings.Repeat("a.", 200),
			Command: []string{strings.Repeat("x ", 200)}})
	}
	rg := newRig(t, func(o *Options) { o.RefusedAuditPerMinute = 1 }, big)
	for i := 0; i < 20; i++ { // use up the bound for refused lines
		_, _ = rg.srv.PodsGet(ctx(), PodsGetArgs{Namespace: "nope", Name: "x"})
	}
	for i := 0; i < 3; i++ {
		if _, err := rg.srv.PodsGet(ctx(), PodsGetArgs{Namespace: "rca-demo", Name: "big"}); err == nil {
			t.Fatal("a result over the limit was served")
		}
	}
	if n := strings.Count(rg.audit.String(), `"outcome":"too_large"`); n != 3 {
		t.Errorf("%d too_large audit lines, want 3: %s", n, rg.audit.String())
	}
}

func TestRedactionCountIsNotInflatedByCollisions(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1", Labels: map[string]string{tok(7): "one", tok(8): "two", "plain": "x"}}}
	rg := newRig(t, nil, node)
	mustResult(rg.srv.NodesGet(ctx(), NodesGetArgs{Name: "node-1"}))
	// two token keys: two redactions, however often a key is looked at while it is made unique
	if !strings.Contains(rg.audit.String(), `"redactions":2`) {
		t.Errorf("audit: %s", rg.audit.String())
	}
}
