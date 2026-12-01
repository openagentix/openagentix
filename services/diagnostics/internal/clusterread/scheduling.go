package clusterread

import (
	"regexp"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ADR 0025 Amendment 2: scheduling constraints of pods, labels of nodes, Services and EndpointSlices.
// Everything here copies named fields only. Fields that a person writes (labels, selectors, keys,
// values, names, operators) are shown only when they have the shape Kubernetes allows for them,
// anything else becomes "[invalid]", and what is shown goes through the builder's redaction.
const (
	maxTerms          = 20  // affinity terms, tolerations: more are counted, not listed
	maxValues         = 20  // values of one match expression
	maxNodeLabels     = 50  // labels of one node (nodes_get)
	maxSliceEndpoints = 100 // endpoints listed for one slice
	maxSlices         = 50  // slices read for one Service
	maxServices       = 200

	// totals per pod and per result
	maxTotalTerms   = 20        // affinity terms of all kinds in one pod spec
	maxRequirements = 40        // match expressions and match fields of all node terms in one pod spec
	maxResultBytes  = 192 << 10 // one tool result, as JSON

	invalid = "[invalid]"

	// the slices the endpoint slice controller writes for a Service
	controllerManagedBy = "endpointslice-controller.k8s.io"
)

// wellKnownNodeLabels are the only labels nodes_list shows (nodes_get shows up to maxNodeLabels).
var wellKnownNodeLabels = map[string]bool{
	"topology.kubernetes.io/zone":           true,
	"topology.kubernetes.io/region":         true,
	"node.kubernetes.io/instance-type":      true,
	"kubernetes.io/arch":                    true,
	"kubernetes.io/os":                      true,
	"kubernetes.io/hostname":                true,
	"node-role.kubernetes.io/control-plane": true,
	// node pools of the large providers
	"cloud.google.com/gke-nodepool":   true,
	"eks.amazonaws.com/nodegroup":     true,
	"kubernetes.azure.com/agentpool":  true,
	"karpenter.sh/nodepool":           true,
	"doks.digitalocean.com/node-pool": true,
}

var (
	labelNameRe  = regexp.MustCompile(`^[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$`)
	labelValueRe = regexp.MustCompile(`^([A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?)?$`)
	ipRe         = regexp.MustCompile(`^([0-9a-fA-F:.]{2,45}|None)$`)
)

// ---- shape checks: validate first, then redact what is shown ----

// lk is a label key: an optional DNS prefix, a slash and a name.
func (b *builder) lk(k string) string {
	name, prefix := k, ""
	if i := strings.LastIndex(k, "/"); i >= 0 {
		prefix, name = k[:i], k[i+1:]
		if len(prefix) > 253 || !dnsSubdomain.MatchString(prefix) {
			return invalid
		}
	}
	if !labelNameRe.MatchString(name) {
		return invalid
	}
	return b.s(k, maxName)
}

// lv is a label value (at most 63 characters of letters, digits, '-', '_' and '.').
func (b *builder) lv(v string) string {
	if !labelValueRe.MatchString(v) {
		return invalid
	}
	return b.s(v, maxShort)
}

// dns is an object name of the shape of a DNS subdomain.
func (b *builder) dns(v string) string {
	if !dnsSubdomain.MatchString(v) {
		return invalid
	}
	return b.s(v, maxName)
}

// portName is a port name or a named target port (a DNS label), or a port number.
func (b *builder) portName(v string) string {
	if v == "" {
		return ""
	}
	if !dnsLabel.MatchString(v) {
		return invalid
	}
	return b.s(v, maxShort)
}

func (b *builder) ip(v string) string {
	if v == "" {
		return ""
	}
	if !ipRe.MatchString(v) {
		return invalid
	}
	return b.s(v, maxShort)
}

// labelMap lists up to limit entries in key order. Both keys and values are shape checked; two keys that
// end up the same after that (two redacted keys, two invalid ones) both stay, the second with "#2".
func (b *builder) labelMap(m map[string]string, limit int) (map[string]string, int) {
	if len(m) == 0 {
		return nil, 0
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	show, omitted := capN(len(keys), limit)
	out := make(map[string]string, show)
	for _, k := range keys[:show] {
		base := b.lk(k) // once: every call counts redactions
		nk := base
		for i := 2; ; i++ {
			if _, taken := out[nk]; !taken {
				break
			}
			nk = base + "#" + itoa(i)
		}
		out[nk] = b.lv(m[k])
	}
	return out, omitted
}

func itoa(i int) string {
	const digits = "0123456789"
	if i < 10 {
		return string(digits[i])
	}
	return itoa(i/10) + string(digits[i%10])
}

// capN returns how many of n items are listed and how many are left out.
func capN(n, limit int) (show, omitted int) {
	if n > limit {
		return limit, n - limit
	}
	return n, 0
}

// ---- affinity ----

// affBudget is what is left of the per pod totals while one affinity is built.
type affBudget struct{ terms, reqs int }

func (b *builder) nodeReqs(in []corev1.NodeSelectorRequirement) []map[string]any {
	show, _ := capN(len(in), maxTerms)
	var out []map[string]any
	for _, r := range in[:show] {
		vs, omitted := capN(len(r.Values), maxValues)
		vals := make([]string, 0, vs)
		for _, v := range r.Values[:vs] {
			vals = append(vals, b.lv(v))
		}
		m := map[string]any{"key": b.lk(r.Key), "operator": b.ident(string(r.Operator))}
		if len(vals) > 0 {
			m["values"] = vals
		}
		if omitted > 0 {
			m["values_omitted"] = omitted
		}
		out = append(out, m)
	}
	return out
}

func (b *builder) nodeTerm(t corev1.NodeSelectorTerm) map[string]any {
	m := map[string]any{}
	if x := b.nodeReqs(t.MatchExpressions); x != nil {
		m["match_expressions"] = x
	}
	if x := b.nodeReqs(t.MatchFields); x != nil {
		m["match_fields"] = x
	}
	return m
}

// termCost is the number of requirements of a node term that is listed.
func termCost(t corev1.NodeSelectorTerm) int {
	a, _ := capN(len(t.MatchExpressions), maxTerms)
	f, _ := capN(len(t.MatchFields), maxTerms)
	return a + f
}

// selector writes a label selector as text, built from checked parts. With ns set, a requirement on
// kubernetes.io/metadata.name shows only namespaces on the server's list and the rest is counted.
func (b *builder) selector(ls *metav1.LabelSelector, ns bool) (string, int) {
	var parts []string
	omittedNS := 0
	keys := make([]string, 0, len(ls.MatchLabels))
	for k := range ls.MatchLabels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := ls.MatchLabels[k]
		if ns && k == "kubernetes.io/metadata.name" && !b.listedNS(v) {
			// a rule that vanished would leave a broader selector than the real one
			omittedNS++
			parts = append(parts, k+"=[not listed]")
			continue
		}
		parts = append(parts, b.lk(k)+"="+b.lv(v))
	}
	for _, r := range ls.MatchExpressions {
		op := string(r.Operator)
		var vals []string
		show, _ := capN(len(r.Values), maxValues)
		hidden := 0
		for _, v := range r.Values[:show] {
			if ns && r.Key == "kubernetes.io/metadata.name" && !b.listedNS(v) {
				omittedNS++
				hidden++
				continue
			}
			vals = append(vals, b.lv(v))
		}
		if hidden > 0 && len(vals) == 0 {
			// every value is outside the lists: say so, because a missing rule would mean all namespaces
			vals = append(vals, "["+itoa(hidden)+" not listed]")
		}
		switch metav1.LabelSelectorOperator(op) {
		case metav1.LabelSelectorOpIn:
			parts = append(parts, b.lk(r.Key)+" in ("+strings.Join(vals, ",")+")")
		case metav1.LabelSelectorOpNotIn:
			parts = append(parts, b.lk(r.Key)+" notin ("+strings.Join(vals, ",")+")")
		case metav1.LabelSelectorOpExists:
			parts = append(parts, b.lk(r.Key))
		case metav1.LabelSelectorOpDoesNotExist:
			parts = append(parts, "!"+b.lk(r.Key))
		default:
			parts = append(parts, invalid)
		}
	}
	s := strings.Join(parts, ",")
	if len(s) > maxText {
		s = s[:maxText]
	}
	return s, omittedNS
}

// listedNS says whether a namespace is on the server's lists.
func (b *builder) listedNS(n string) bool {
	return dnsLabel.MatchString(n) && b.allowNS != nil && b.allowNS(n)
}

func (b *builder) podTerm(t corev1.PodAffinityTerm) map[string]any {
	m := map[string]any{"topology_key": b.lk(t.TopologyKey)}
	if t.LabelSelector != nil {
		s, _ := b.selector(t.LabelSelector, false)
		m["label_selector"] = s
	}
	if t.NamespaceSelector != nil {
		s, omitted := b.selector(t.NamespaceSelector, true)
		m["namespace_selector"] = s
		if omitted > 0 {
			m["namespace_selector_omitted"] = omitted
		}
	}
	if len(t.Namespaces) > 0 {
		var ns []string
		omitted := 0
		for _, n := range t.Namespaces {
			if b.listedNS(n) && len(ns) < maxValues {
				ns = append(ns, b.s(n, maxName))
			} else {
				omitted++
			}
		}
		if ns != nil {
			m["namespaces"] = ns
		}
		if omitted > 0 {
			m["namespaces_omitted"] = omitted
		}
	}
	return m
}

func (b *builder) podAffinityTerms(required []corev1.PodAffinityTerm, preferred []corev1.WeightedPodAffinityTerm, bud *affBudget) map[string]any {
	m := map[string]any{}
	if len(required) > 0 {
		var rows []map[string]any
		omitted := 0
		for _, t := range required {
			if bud.terms == 0 || len(rows) >= maxTerms {
				omitted++
				continue
			}
			bud.terms--
			rows = append(rows, b.podTerm(t))
		}
		if rows != nil {
			m["required"] = rows
		}
		if omitted > 0 {
			m["required_omitted"] = omitted
		}
	}
	if len(preferred) > 0 {
		var rows []map[string]any
		omitted := 0
		for _, t := range preferred {
			if bud.terms == 0 || len(rows) >= maxTerms {
				omitted++
				continue
			}
			bud.terms--
			row := b.podTerm(t.PodAffinityTerm)
			row["weight"] = t.Weight
			rows = append(rows, row)
		}
		if rows != nil {
			m["preferred"] = rows
		}
		if omitted > 0 {
			m["preferred_omitted"] = omitted
		}
	}
	return m
}

func (b *builder) affinity(a *corev1.Affinity) map[string]any {
	if a == nil {
		return nil
	}
	bud := &affBudget{terms: maxTotalTerms, reqs: maxRequirements}
	out := map[string]any{}
	if na := a.NodeAffinity; na != nil {
		m := map[string]any{}
		if r := na.RequiredDuringSchedulingIgnoredDuringExecution; r != nil && len(r.NodeSelectorTerms) > 0 {
			var rows []map[string]any
			omitted, full := 0, false
			for _, t := range r.NodeSelectorTerms {
				c := termCost(t)
				if full || bud.terms == 0 || c > bud.reqs || len(rows) >= maxTerms {
					full = true
					omitted++
					continue
				}
				bud.terms--
				bud.reqs -= c
				rows = append(rows, b.nodeTerm(t))
			}
			if rows != nil {
				m["required"] = rows
			}
			if omitted > 0 {
				m["required_omitted"] = omitted
			}
		}
		if p := na.PreferredDuringSchedulingIgnoredDuringExecution; len(p) > 0 {
			var rows []map[string]any
			omitted, full := 0, false
			for _, t := range p {
				c := termCost(t.Preference)
				if full || bud.terms == 0 || c > bud.reqs || len(rows) >= maxTerms {
					full = true
					omitted++
					continue
				}
				bud.terms--
				bud.reqs -= c
				row := b.nodeTerm(t.Preference)
				row["weight"] = t.Weight
				rows = append(rows, row)
			}
			if rows != nil {
				m["preferred"] = rows
			}
			if omitted > 0 {
				m["preferred_omitted"] = omitted
			}
		}
		if len(m) > 0 {
			out["node_affinity"] = m
		}
	}
	if pa := a.PodAffinity; pa != nil {
		if m := b.podAffinityTerms(pa.RequiredDuringSchedulingIgnoredDuringExecution, pa.PreferredDuringSchedulingIgnoredDuringExecution, bud); len(m) > 0 {
			out["pod_affinity"] = m
		}
	}
	if pa := a.PodAntiAffinity; pa != nil {
		if m := b.podAffinityTerms(pa.RequiredDuringSchedulingIgnoredDuringExecution, pa.PreferredDuringSchedulingIgnoredDuringExecution, bud); len(m) > 0 {
			out["pod_anti_affinity"] = m
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func (b *builder) tolerations(in []corev1.Toleration) ([]map[string]any, int) {
	show, omitted := capN(len(in), maxTerms)
	var out []map[string]any
	for _, t := range in[:show] {
		m := map[string]any{}
		if t.Key != "" {
			m["key"] = b.lk(t.Key)
		}
		if t.Operator != "" {
			m["operator"] = b.ident(string(t.Operator))
		}
		if t.Value != "" {
			m["value"] = b.lv(t.Value)
		}
		if t.Effect != "" {
			m["effect"] = b.ident(string(t.Effect))
		}
		if t.TolerationSeconds != nil {
			m["toleration_seconds"] = *t.TolerationSeconds
		}
		out = append(out, m)
	}
	return out, omitted
}

// scheduling adds nodeSelector, tolerations and affinity of a pod spec to out, when the spec has them.
func (b *builder) scheduling(spec *corev1.PodSpec, out map[string]any) {
	if m, _ := b.labelMap(spec.NodeSelector, maxTerms*5); m != nil {
		out["node_selector"] = m
	}
	if t, omitted := b.tolerations(spec.Tolerations); t != nil {
		out["tolerations"] = t
		if omitted > 0 {
			out["tolerations_omitted"] = omitted
		}
	}
	if a := b.affinity(spec.Affinity); a != nil {
		out["affinity"] = a
	}
}

// nodeLabels lists labels of a node. With wellKnown set (nodes_list) only the fixed set is listed;
// otherwise at most maxNodeLabels in key order. What is not listed is counted.
func (b *builder) nodeLabels(labels map[string]string, wellKnown bool, out map[string]any) {
	if len(labels) == 0 {
		return
	}
	pick := labels
	if wellKnown {
		pick = map[string]string{}
		for k, v := range labels {
			if wellKnownNodeLabels[k] {
				pick[k] = v
			}
		}
	}
	m, omitted := b.labelMap(pick, maxNodeLabels)
	omitted += len(labels) - len(pick)
	if m != nil {
		out["labels"] = m
	}
	if omitted > 0 {
		out["labels_omitted"] = omitted
	}
}

// ---- services ----

func (b *builder) serviceRow(s *corev1.Service) map[string]any {
	m := map[string]any{"name": b.dns(s.Name), "type": b.ident(string(s.Spec.Type)), "cluster_ip": b.ip(s.Spec.ClusterIP)}
	if sel, _ := b.labelMap(s.Spec.Selector, maxTerms*5); sel != nil {
		m["selector"] = sel
	}
	var ports []map[string]any
	for _, p := range s.Spec.Ports {
		ports = append(ports, map[string]any{"name": b.portName(p.Name), "port": p.Port, "target_port": b.portName(p.TargetPort.String()), "protocol": b.ident(string(p.Protocol))})
	}
	if ports != nil {
		m["ports"] = ports
	}
	return m
}

// service never returns externalName, externalIPs, load balancer status or annotation values.
func (b *builder) service(s *corev1.Service) map[string]any {
	m := b.serviceRow(s)
	m["namespace"] = b.dns(s.Namespace)
	m["labels"], _ = b.labelMap(s.Labels, maxTerms*5)
	m["annotation_names"] = b.annotationNames(s.Annotations)
	return m
}

// endpoints summarises the EndpointSlices of one Service that the endpoint slice controller manages:
// counts over all their endpoints, and the first maxSliceEndpoints of each slice. Slices of another
// manager (or with no manager label) are only counted in other_slices: anyone who can create a slice
// can label it for a Service. Addresses and hostnames are not returned. A nil Ready means ready.
func (b *builder) endpoints(all []discoveryv1.EndpointSlice, truncated bool) map[string]any {
	var slices []discoveryv1.EndpointSlice
	other := 0
	for _, sl := range all {
		if sl.Labels[discoveryv1.LabelManagedBy] == controllerManagedBy {
			slices = append(slices, sl)
		} else {
			other++
		}
	}
	sort.Slice(slices, func(i, j int) bool { return slices[i].Name < slices[j].Name })
	ready, notReady := 0, 0
	var rows []map[string]any
	for i := range slices {
		sl := &slices[i]
		row := map[string]any{"name": b.dns(sl.Name), "address_type": b.ident(string(sl.AddressType))}
		var ports []map[string]any
		for _, p := range sl.Ports {
			pm := map[string]any{}
			if p.Name != nil {
				pm["name"] = b.portName(*p.Name)
			}
			if p.Port != nil {
				pm["port"] = *p.Port
			}
			if p.Protocol != nil {
				pm["protocol"] = b.ident(string(*p.Protocol))
			}
			ports = append(ports, pm)
		}
		if ports != nil {
			row["ports"] = ports
		}
		show, omitted := capN(len(sl.Endpoints), maxSliceEndpoints)
		eps := make([]map[string]any, 0, show)
		for j, e := range sl.Endpoints {
			isReady := e.Conditions.Ready == nil || *e.Conditions.Ready
			if isReady {
				ready++
			} else {
				notReady++
			}
			if j >= show {
				continue
			}
			em := map[string]any{"ready": isReady}
			if e.Conditions.Serving != nil {
				em["serving"] = *e.Conditions.Serving
			}
			if e.Conditions.Terminating != nil {
				em["terminating"] = *e.Conditions.Terminating
			}
			if e.TargetRef != nil {
				em["target"] = b.ident(e.TargetRef.Kind) + "/" + b.dns(e.TargetRef.Name)
			}
			if e.NodeName != nil {
				em["node"] = b.dns(*e.NodeName)
			}
			eps = append(eps, em)
		}
		row["endpoints"] = eps
		if omitted > 0 {
			row["endpoints_omitted"] = omitted
		}
		rows = append(rows, row)
	}
	res := map[string]any{"slice_count": len(slices), "ready": ready, "not_ready": notReady, "truncated": truncated, "slices": rows}
	if other > 0 {
		res["other_slices"] = other
	}
	return res
}
