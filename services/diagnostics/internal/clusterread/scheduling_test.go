package clusterread

import (
	"fmt"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
)

// Canaries for ADR 0025 Amendment 2: fields of Services and EndpointSlices that must never be returned.
const (
	cSvcAnno   = "zzcanary-service-annotation-0201"
	cSvcExt    = "zzcanary-service-externalname-0202"
	cSvcLB     = "zzcanary-service-lb-ingress-0203"
	cSvcExtIP  = "zzcanary-service-external-ip-0204"
	cEpAddr    = "zzcanary-endpoint-address-0205"
	cEpHost    = "zzcanary-endpoint-hostname-0206"
	cEpAnno    = "zzcanary-slice-annotation-0207"
	cSvcManage = "zzcanary-service-managed-0208"
)

var schedulingCanaries = []string{cSvcAnno, cSvcExt, cSvcLB, cSvcExtIP, cEpAddr, cEpHost, cEpAnno, cSvcManage}

func schedulingPod(ns, name string) *corev1.Pod {
	p := pod(ns, name, "Pending")
	p.Spec.NodeSelector = map[string]string{"disktype": "ssd", "token-label": tok(0)}
	p.Spec.Tolerations = []corev1.Toleration{
		{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "gpu", Effect: corev1.TaintEffectNoSchedule},
		{Key: "leaked", Operator: corev1.TolerationOpEqual, Value: tok(1), Effect: corev1.TaintEffectNoExecute, TolerationSeconds: ptr(int64(300))},
		{Operator: corev1.TolerationOpExists},
	}
	p.Spec.Affinity = &corev1.Affinity{
		NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: []corev1.NodeSelectorTerm{{
				MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "topology.kubernetes.io/zone", Operator: corev1.NodeSelectorOpIn, Values: []string{"zone-a", "zone-b", tok(2)}}},
				MatchFields:      []corev1.NodeSelectorRequirement{{Key: "metadata.name", Operator: corev1.NodeSelectorOpNotIn, Values: []string{"node-9"}}},
			}}},
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.PreferredSchedulingTerm{{Weight: 50, Preference: corev1.NodeSelectorTerm{
				MatchExpressions: []corev1.NodeSelectorRequirement{{Key: "gpu", Operator: corev1.NodeSelectorOpExists}}}}},
		},
		PodAntiAffinity: &corev1.PodAntiAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
				LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web", "x": tok(3)}},
				TopologyKey:   "kubernetes.io/hostname", Namespaces: []string{"rca-demo"}}},
			PreferredDuringSchedulingIgnoredDuringExecution: []corev1.WeightedPodAffinityTerm{{Weight: 10, PodAffinityTerm: corev1.PodAffinityTerm{
				LabelSelector: &metav1.LabelSelector{MatchExpressions: []metav1.LabelSelectorRequirement{{Key: "app", Operator: metav1.LabelSelectorOpIn, Values: []string{"db"}}}},
				TopologyKey:   "topology.kubernetes.io/zone"}}},
		},
		PodAffinity: &corev1.PodAffinity{RequiredDuringSchedulingIgnoredDuringExecution: []corev1.PodAffinityTerm{{
			LabelSelector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "cache"}}, TopologyKey: "kubernetes.io/hostname"}}},
	}
	return p
}

func checkScheduling(t *testing.T, what string, spec any, out string) {
	t.Helper()
	if got := dig(t, spec, "node_selector", "disktype"); got != "ssd" {
		t.Errorf("%s: node_selector.disktype = %v: %s", what, got, out)
	}
	if got := dig(t, spec, "tolerations", 0, "key"); got != "dedicated" {
		t.Errorf("%s: tolerations[0].key = %v", what, got)
	}
	if got := dig(t, spec, "tolerations", 0, "value"); got != "gpu" {
		t.Errorf("%s: tolerations[0].value = %v", what, got)
	}
	if got := dig(t, spec, "tolerations", 1, "toleration_seconds"); got != float64(300) {
		t.Errorf("%s: toleration_seconds = %v", what, got)
	}
	if got := dig(t, spec, "affinity", "node_affinity", "required", 0, "match_expressions", 0, "key"); got != "topology.kubernetes.io/zone" {
		t.Errorf("%s: node affinity key = %v", what, got)
	}
	if got := dig(t, spec, "affinity", "node_affinity", "required", 0, "match_expressions", 0, "values", 0); got != "zone-a" {
		t.Errorf("%s: node affinity value = %v", what, got)
	}
	if got := dig(t, spec, "affinity", "node_affinity", "required", 0, "match_fields", 0, "operator"); got != "NotIn" {
		t.Errorf("%s: match field operator = %v", what, got)
	}
	if got := dig(t, spec, "affinity", "node_affinity", "preferred", 0, "weight"); got != float64(50) {
		t.Errorf("%s: preferred weight = %v", what, got)
	}
	if got := dig(t, spec, "affinity", "pod_anti_affinity", "required", 0, "topology_key"); got != "kubernetes.io/hostname" {
		t.Errorf("%s: anti affinity topology key = %v", what, got)
	}
	if got := dig(t, spec, "affinity", "pod_anti_affinity", "preferred", 0, "weight"); got != float64(10) {
		t.Errorf("%s: anti affinity weight = %v", what, got)
	}
	if got := dig(t, spec, "affinity", "pod_affinity", "required", 0, "label_selector"); got != "app=cache" {
		t.Errorf("%s: pod affinity selector = %v", what, got)
	}
	for _, c := range tokenCanaries[:4] {
		if strings.Contains(out, c) {
			t.Errorf("%s: token canary %s in the result", what, c)
		}
	}
	if !strings.Contains(out, "[redacted]") {
		t.Errorf("%s: no redaction marker, the token values were not scanned", what)
	}
}

func TestPodsGetShowsSchedulingConstraints(t *testing.T) {
	for _, ns := range []string{"rca-demo", "openagentix-knowledge"} { // a log namespace and a status namespace
		rg := newRig(t, nil, schedulingPod(ns, "web-1"))
		res := mustResult(rg.srv.PodsGet(ctx(), PodsGetArgs{Namespace: ns, Name: "web-1"}))
		out := js(t, res)
		checkScheduling(t, "pods_get "+ns, dig(t, res, "pod"), out)
		assertClean(t, "pods_get scheduling "+ns, out)
		assertClean(t, "audit "+ns, rg.audit.String())
	}
}

func TestWorkloadsGetShowsSchedulingConstraintsOfTheTemplate(t *testing.T) {
	p := schedulingPod("rca-demo", "x")
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "dep", Namespace: "rca-demo"},
		Spec: appsv1.DeploymentSpec{Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "x"}}, Template: corev1.PodTemplateSpec{Spec: p.Spec}}}
	rg := newRig(t, nil, d)
	res := mustResult(rg.srv.WorkloadsGet(ctx(), WorkloadsGetArgs{Namespace: "rca-demo", Kind: "deployment", Name: "dep"}))
	checkScheduling(t, "workloads_get", dig(t, res, "workload", "template"), js(t, res))
}

func TestPodWithoutConstraintsHasNoSchedulingKeys(t *testing.T) {
	rg := newRig(t, nil, pod("rca-demo", "plain", "Running"))
	res := mustResult(rg.srv.PodsGet(ctx(), PodsGetArgs{Namespace: "rca-demo", Name: "plain"}))
	for _, k := range []string{"node_selector", "tolerations", "affinity"} {
		if _, ok := res["pod"].(map[string]any)[k]; ok {
			t.Errorf("%s is present on a pod that has none", k)
		}
	}
}

func TestSchedulingListsAreCapped(t *testing.T) {
	p := pod("rca-demo", "big", "Pending")
	var vals []string
	for i := 0; i < 30; i++ {
		vals = append(vals, fmt.Sprintf("v%02d", i))
	}
	var terms []corev1.NodeSelectorTerm
	for i := 0; i < 30; i++ {
		terms = append(terms, corev1.NodeSelectorTerm{MatchExpressions: []corev1.NodeSelectorRequirement{{Key: fmt.Sprintf("k%02d", i), Operator: corev1.NodeSelectorOpIn, Values: vals}}})
	}
	p.Spec.Affinity = &corev1.Affinity{NodeAffinity: &corev1.NodeAffinity{RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{NodeSelectorTerms: terms}}}
	for i := 0; i < 30; i++ {
		p.Spec.Tolerations = append(p.Spec.Tolerations, corev1.Toleration{Key: fmt.Sprintf("t%02d", i), Operator: corev1.TolerationOpExists})
	}
	rg := newRig(t, nil, p)
	res := mustResult(rg.srv.PodsGet(ctx(), PodsGetArgs{Namespace: "rca-demo", Name: "big"}))
	req := dig(t, res, "pod", "affinity", "node_affinity", "required").([]any)
	if len(req) != 20 {
		t.Errorf("terms listed = %d, want 20", len(req))
	}
	if got := dig(t, res, "pod", "affinity", "node_affinity", "required_omitted"); got != float64(10) {
		t.Errorf("required_omitted = %v, want 10", got)
	}
	if n := len(dig(t, res, "pod", "affinity", "node_affinity", "required", 0, "match_expressions", 0, "values").([]any)); n != 20 {
		t.Errorf("values listed = %d, want 20", n)
	}
	if got := dig(t, res, "pod", "affinity", "node_affinity", "required", 0, "match_expressions", 0, "values_omitted"); got != float64(10) {
		t.Errorf("values_omitted = %v, want 10", got)
	}
	if n := len(dig(t, res, "pod", "tolerations").([]any)); n != 20 {
		t.Errorf("tolerations listed = %d, want 20", n)
	}
	if got := dig(t, res, "pod", "tolerations_omitted"); got != float64(10) {
		t.Errorf("tolerations_omitted = %v, want 10", got)
	}
}

func TestNodeLabelsShownAndCapped(t *testing.T) {
	labels := map[string]string{"disktype": "ssd", "kubernetes.io/hostname": "node-1", "a-leak": tok(5)}
	for i := 0; i < 60; i++ {
		labels[fmt.Sprintf("extra-%02d", i)] = "v"
	}
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "node-1", Labels: labels, Annotations: map[string]string{"a": cAnno}}}
	rg := newRig(t, nil, node)
	get := mustResult(rg.srv.NodesGet(ctx(), NodesGetArgs{Name: "node-1"}))
	list := mustResult(rg.srv.NodesList(ctx()))
	_ = list // nodes_list shows a fixed set of well-known labels only: see TestNodesListShowsOnlyWellKnownLabels
	for name, n := range map[string]any{"nodes_get": dig(t, get, "node")} {
		if got := dig(t, n, "labels", "disktype"); got != "ssd" {
			t.Errorf("%s: labels.disktype = %v", name, got)
		}
		// the cap is 50 entries, after the three above and 60 extras: 63 labels, 13 omitted
		if got := len(dig(t, n, "labels").(map[string]any)); got != 50 {
			t.Errorf("%s: %d labels listed, want the cap of 50", name, got)
		}
		if got := dig(t, n, "labels_omitted"); got != float64(13) {
			t.Errorf("%s: labels_omitted = %v, want 13", name, got)
		}
	}
	for name, r := range map[string]Result{"nodes_get": get, "nodes_list": list} {
		s := js(t, r)
		if strings.Contains(s, tok(5)) {
			t.Errorf("%s: token in a label value was not redacted", name)
		}
		assertClean(t, name, s)
	}
}

// ---- services and endpoint slices ----

func svc(ns, name string) *corev1.Service {
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app": name},
			Annotations:   map[string]string{"note": cSvcAnno, "kubectl.kubernetes.io/last-applied-configuration": cLast},
			ManagedFields: []metav1.ManagedFieldsEntry{{Manager: cSvcManage}}},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeClusterIP, ClusterIP: "10.96.0.12", ExternalName: cSvcExt, ExternalIPs: []string{cSvcExtIP},
			Selector: map[string]string{"app": "web", "leak": tok(6)},
			Ports:    []corev1.ServicePort{{Name: "http", Port: 80, TargetPort: intstr.FromInt32(8080), Protocol: corev1.ProtocolTCP}, {Name: "named", Port: 443, TargetPort: intstr.FromString("https")}},
		},
		Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: []corev1.LoadBalancerIngress{{Hostname: cSvcLB}}}},
	}
}

func slice(ns, name, service string, ready, notReady int) *discoveryv1.EndpointSlice {
	s := &discoveryv1.EndpointSlice{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{discoveryv1.LabelServiceName: service, discoveryv1.LabelManagedBy: "endpointslice-controller.k8s.io"},
			Annotations: map[string]string{"a": cEpAnno}},
		AddressType: discoveryv1.AddressTypeIPv4,
		Ports:       []discoveryv1.EndpointPort{{Name: ptr("http"), Port: ptr(int32(8080)), Protocol: ptr(corev1.ProtocolTCP)}},
	}
	add := func(i int, r bool) {
		s.Endpoints = append(s.Endpoints, discoveryv1.Endpoint{
			Addresses: []string{cEpAddr}, Hostname: ptr(cEpHost), NodeName: ptr("node-1"),
			Conditions: discoveryv1.EndpointConditions{Ready: ptr(r), Serving: ptr(r), Terminating: ptr(false)},
			TargetRef:  &corev1.ObjectReference{Kind: "Pod", Name: fmt.Sprintf("%s-%d", service, i), Namespace: ns},
		})
	}
	for i := 0; i < ready; i++ {
		add(i, true)
	}
	for i := 0; i < notReady; i++ {
		add(ready+i, false)
	}
	return s
}

func TestServicesList(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "web"), svc("rca-demo", "api"), svc("kagent", "other"), slice("rca-demo", "web-abc", "web", 1, 0))
	for _, ns := range []string{"rca-demo", "kagent"} { // log and status namespace alike
		out := okOf(t)(rg.srv.ServicesList(ctx(), ServicesListArgs{Namespace: ns}))
		assertClean(t, "services_list "+ns, out, schedulingCanaries...)
	}
	res := mustResult(rg.srv.ServicesList(ctx(), ServicesListArgs{Namespace: "rca-demo"}))
	if n := len(dig(t, res, "services").([]any)); n != 2 {
		t.Fatalf("want 2 services, got %d", n)
	}
	row := dig(t, res, "services", 1) // sorted: api, web
	if dig(t, row, "name") != "web" || dig(t, row, "type") != "ClusterIP" || dig(t, row, "cluster_ip") != "10.96.0.12" ||
		dig(t, row, "selector", "app") != "web" || dig(t, row, "ports", 0, "port") != float64(80) ||
		dig(t, row, "ports", 0, "target_port") != "8080" || dig(t, row, "ports", 1, "target_port") != "https" || dig(t, row, "ports", 0, "name") != "http" {
		t.Fatalf("row wrong: %s", js(t, row))
	}
	if strings.Contains(js(t, res), tok(6)) {
		t.Error("token in a selector value was not redacted")
	}
}

func TestServicesListCap(t *testing.T) {
	var objs []runtime.Object
	for i := 0; i < 250; i++ {
		objs = append(objs, svc("rca-demo", fmt.Sprintf("s-%03d", i)))
	}
	rg := newRig(t, nil, objs...)
	res := mustResult(rg.srv.ServicesList(ctx(), ServicesListArgs{Namespace: "rca-demo"}))
	if n := len(dig(t, res, "services").([]any)); n != 200 || dig(t, res, "truncated") != true {
		t.Fatalf("rows %d truncated %v", n, dig(t, res, "truncated"))
	}
}

func TestServicesGetWithEndpoints(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "web"), svc("rca-demo", "other"),
		slice("rca-demo", "web-abc", "web", 2, 1), slice("rca-demo", "other-abc", "other", 5, 0))
	res := mustResult(rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: "web"}))
	out := js(t, res)
	assertClean(t, "services_get", out, schedulingCanaries...)
	assertClean(t, "audit", rg.audit.String(), schedulingCanaries...)
	if got := dig(t, res, "service", "name"); got != "web" {
		t.Errorf("name = %v", got)
	}
	if got := dig(t, res, "service", "annotation_names", 0); got == nil {
		t.Error("annotation names are missing")
	}
	if got := dig(t, res, "endpoints", "ready"); got != float64(2) {
		t.Errorf("ready = %v, want 2 (the slice of another service must not count)", got)
	}
	if got := dig(t, res, "endpoints", "not_ready"); got != float64(1) {
		t.Errorf("not_ready = %v, want 1", got)
	}
	if got := dig(t, res, "endpoints", "slices", 0, "address_type"); got != "IPv4" {
		t.Errorf("address_type = %v", got)
	}
	if got := dig(t, res, "endpoints", "slices", 0, "ports", 0, "port"); got != float64(8080) {
		t.Errorf("slice port = %v", got)
	}
	if got := dig(t, res, "endpoints", "slices", 0, "endpoints", 0, "target"); got != "Pod/web-0" {
		t.Errorf("target = %v", got)
	}
	if got := dig(t, res, "endpoints", "slices", 0, "endpoints", 0, "node"); got != "node-1" {
		t.Errorf("node = %v", got)
	}
	if strings.Contains(out, "other-abc") || strings.Contains(out, "other-0") {
		t.Errorf("a slice of another service is in the result: %s", out)
	}
}

func TestServicesGetNoEndpointsIsStated(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "web"))
	res := mustResult(rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: "web"}))
	if got := dig(t, res, "endpoints", "ready"); got != float64(0) {
		t.Errorf("ready = %v, want 0", got)
	}
	if got := dig(t, res, "endpoints", "slice_count"); got != float64(0) {
		t.Errorf("slice_count = %v, want 0", got)
	}
}

func TestServicesGetEndpointCap(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "web"), slice("rca-demo", "web-abc", "web", 130, 0))
	res := mustResult(rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: "web"}))
	if got := dig(t, res, "endpoints", "ready"); got != float64(130) {
		t.Errorf("ready = %v: the count must cover all endpoints", got)
	}
	if n := len(dig(t, res, "endpoints", "slices", 0, "endpoints").([]any)); n != 100 {
		t.Errorf("endpoints listed = %d, want 100", n)
	}
	if got := dig(t, res, "endpoints", "slices", 0, "endpoints_omitted"); got != float64(30) {
		t.Errorf("endpoints_omitted = %v, want 30", got)
	}
}

func TestServicesRefusalsMakeNoAPICall(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "web"))
	before := rg.apiCalls()
	_, err := rg.srv.ServicesList(ctx(), ServicesListArgs{Namespace: "kube-system"})
	mustRefuse(t, rg, before, err)
	_, err = rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "kube-system", Name: "web"})
	mustRefuse(t, rg, before, err)
	_, err = rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: "-web"})
	mustRefuse(t, rg, before, err)
	_, err = rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: "Web_1"})
	mustRefuse(t, rg, before, err)
	_, err = rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: ""})
	mustRefuse(t, rg, before, err)
}

func TestServicesOnlyGetAndListOfTwoResources(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "web"), slice("rca-demo", "web-abc", "web", 1, 0))
	mustResult(rg.srv.ServicesList(ctx(), ServicesListArgs{Namespace: "rca-demo"}))
	mustResult(rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: "web"}))
	seen := map[string]bool{}
	for _, a := range rg.kube.Actions() {
		seen[a.GetVerb()+" "+a.GetResource().Resource] = true
	}
	for k := range seen {
		switch k {
		case "get services", "list services", "list endpointslices":
		default:
			t.Errorf("unexpected API request %q: the Amendment grants only get and list on services and endpointslices", k)
		}
	}
	if !seen["list endpointslices"] || !seen["get services"] {
		t.Errorf("requests seen: %v", seen)
	}
}

func TestServicesNotFoundIsAFixedMessage(t *testing.T) {
	rg := newRig(t, nil, svc("rca-demo", "web"))
	_, err := rg.srv.ServicesGet(ctx(), ServicesGetArgs{Namespace: "rca-demo", Name: "missing"})
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("want a fixed not found message, got %v", err)
	}
}
