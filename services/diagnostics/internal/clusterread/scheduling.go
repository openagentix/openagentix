package clusterread

import (
	"sort"

	corev1 "k8s.io/api/core/v1"
	discoveryv1 "k8s.io/api/discovery/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ADR 0025 Amendment 2: scheduling constraints of pods, labels of nodes, Services and EndpointSlices.
// Everything here copies named fields only, and every string goes through the builder's redaction.
const (
	maxTerms          = 20  // affinity terms, tolerations: more are counted, not listed
	maxValues         = 20  // values of one match expression
	maxNodeLabels     = 50  // labels of one node
	maxSliceEndpoints = 100 // endpoints listed for one slice
	maxSlices         = 50  // slices read for one Service
	maxServices       = 200
)

// capN returns how many of n items are listed and how many are left out.
func capN(n, limit int) (show, omitted int) {
	if n > limit {
		return limit, n - limit
	}
	return n, 0
}

func (b *builder) nodeReqs(in []corev1.NodeSelectorRequirement) []map[string]any {
	show, _ := capN(len(in), maxTerms)
	var out []map[string]any
	for _, r := range in[:show] {
		vs, omitted := capN(len(r.Values), maxValues)
		vals := make([]string, 0, vs)
		for _, v := range r.Values[:vs] {
			vals = append(vals, b.short(v))
		}
		m := map[string]any{"key": b.short(r.Key), "operator": b.ident(string(r.Operator))}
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

func (b *builder) podTerm(t corev1.PodAffinityTerm) map[string]any {
	m := map[string]any{"topology_key": b.short(t.TopologyKey)}
	if t.LabelSelector != nil {
		m["label_selector"] = b.s(metav1.FormatLabelSelector(t.LabelSelector), maxText)
	}
	if t.NamespaceSelector != nil {
		m["namespace_selector"] = b.s(metav1.FormatLabelSelector(t.NamespaceSelector), maxText)
	}
	if len(t.Namespaces) > 0 {
		show, _ := capN(len(t.Namespaces), maxValues)
		ns := make([]string, 0, show)
		for _, n := range t.Namespaces[:show] {
			ns = append(ns, b.name(n))
		}
		m["namespaces"] = ns
	}
	return m
}

func (b *builder) podAffinityTerms(required []corev1.PodAffinityTerm, preferred []corev1.WeightedPodAffinityTerm) map[string]any {
	m := map[string]any{}
	if len(required) > 0 {
		show, omitted := capN(len(required), maxTerms)
		var rows []map[string]any
		for _, t := range required[:show] {
			rows = append(rows, b.podTerm(t))
		}
		m["required"] = rows
		if omitted > 0 {
			m["required_omitted"] = omitted
		}
	}
	if len(preferred) > 0 {
		show, omitted := capN(len(preferred), maxTerms)
		var rows []map[string]any
		for _, t := range preferred[:show] {
			row := b.podTerm(t.PodAffinityTerm)
			row["weight"] = t.Weight
			rows = append(rows, row)
		}
		m["preferred"] = rows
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
	out := map[string]any{}
	if na := a.NodeAffinity; na != nil {
		m := map[string]any{}
		if r := na.RequiredDuringSchedulingIgnoredDuringExecution; r != nil && len(r.NodeSelectorTerms) > 0 {
			show, omitted := capN(len(r.NodeSelectorTerms), maxTerms)
			var rows []map[string]any
			for _, t := range r.NodeSelectorTerms[:show] {
				rows = append(rows, b.nodeTerm(t))
			}
			m["required"] = rows
			if omitted > 0 {
				m["required_omitted"] = omitted
			}
		}
		if p := na.PreferredDuringSchedulingIgnoredDuringExecution; len(p) > 0 {
			show, omitted := capN(len(p), maxTerms)
			var rows []map[string]any
			for _, t := range p[:show] {
				row := b.nodeTerm(t.Preference)
				row["weight"] = t.Weight
				rows = append(rows, row)
			}
			m["preferred"] = rows
			if omitted > 0 {
				m["preferred_omitted"] = omitted
			}
		}
		if len(m) > 0 {
			out["node_affinity"] = m
		}
	}
	if pa := a.PodAffinity; pa != nil {
		if m := b.podAffinityTerms(pa.RequiredDuringSchedulingIgnoredDuringExecution, pa.PreferredDuringSchedulingIgnoredDuringExecution); len(m) > 0 {
			out["pod_affinity"] = m
		}
	}
	if pa := a.PodAntiAffinity; pa != nil {
		if m := b.podAffinityTerms(pa.RequiredDuringSchedulingIgnoredDuringExecution, pa.PreferredDuringSchedulingIgnoredDuringExecution); len(m) > 0 {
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
			m["key"] = b.short(t.Key)
		}
		if t.Operator != "" {
			m["operator"] = b.ident(string(t.Operator))
		}
		if t.Value != "" {
			m["value"] = b.short(t.Value)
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
	if m := b.strMap(spec.NodeSelector); m != nil {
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

// nodeLabels lists at most maxNodeLabels labels in name order and counts the rest.
func (b *builder) nodeLabels(labels map[string]string, out map[string]any) {
	if len(labels) == 0 {
		return
	}
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	show, omitted := capN(len(keys), maxNodeLabels)
	m := make(map[string]string, show)
	for _, k := range keys[:show] {
		m[b.short(k)] = b.short(labels[k])
	}
	out["labels"] = m
	if omitted > 0 {
		out["labels_omitted"] = omitted
	}
}

// ---- services ----

func (b *builder) serviceRow(s *corev1.Service) map[string]any {
	m := map[string]any{"name": b.name(s.Name), "type": b.ident(string(s.Spec.Type)), "cluster_ip": b.short(s.Spec.ClusterIP)}
	if sel := b.strMap(s.Spec.Selector); sel != nil {
		m["selector"] = sel
	}
	var ports []map[string]any
	for _, p := range s.Spec.Ports {
		ports = append(ports, map[string]any{"name": b.short(p.Name), "port": p.Port, "target_port": b.short(p.TargetPort.String()), "protocol": b.ident(string(p.Protocol))})
	}
	if ports != nil {
		m["ports"] = ports
	}
	return m
}

// service never returns externalName, externalIPs, load balancer status or annotation values.
func (b *builder) service(s *corev1.Service) map[string]any {
	m := b.serviceRow(s)
	m["namespace"] = b.name(s.Namespace)
	m["labels"] = b.strMap(s.Labels)
	m["annotation_names"] = b.annotationNames(s.Annotations)
	return m
}

// endpoints summarises the EndpointSlices of one Service: counts over all endpoints, and the first
// maxSliceEndpoints of each slice. Addresses and hostnames are not returned. A nil Ready means ready.
func (b *builder) endpoints(slices []discoveryv1.EndpointSlice, truncated bool) map[string]any {
	sort.Slice(slices, func(i, j int) bool { return slices[i].Name < slices[j].Name })
	ready, notReady := 0, 0
	var rows []map[string]any
	for i := range slices {
		sl := &slices[i]
		row := map[string]any{"name": b.name(sl.Name), "address_type": b.ident(string(sl.AddressType))}
		var ports []map[string]any
		for _, p := range sl.Ports {
			pm := map[string]any{}
			if p.Name != nil {
				pm["name"] = b.short(*p.Name)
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
				em["target"] = b.ident(e.TargetRef.Kind) + "/" + b.name(e.TargetRef.Name)
			}
			if e.NodeName != nil {
				em["node"] = b.name(*e.NodeName)
			}
			eps = append(eps, em)
		}
		row["endpoints"] = eps
		if omitted > 0 {
			row["endpoints_omitted"] = omitted
		}
		rows = append(rows, row)
	}
	return map[string]any{"slice_count": len(slices), "ready": ready, "not_ready": notReady, "truncated": truncated, "slices": rows}
}
