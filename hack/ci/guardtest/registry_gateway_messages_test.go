package guardtest

// The control plane repeats the sentence of an admission refusal only when it is one of the chart's own (internal/kube/denials.txt). The list and the chart
// must be the same set, so the sentence that the controller shows is never a sentence that the chart does not have.

import (
	"os"
	"sort"
	"strings"
	"testing"
)

func TestTheControlPlaneListOfRefusalSentencesIsTheChartsOwn(t *testing.T) {
	r := render(t, registrySets...)
	want := map[string]bool{}
	for _, p := range r.Policies {
		if p.Name != gwGuardName && p.Name != gwStatusGuard {
			continue
		}
		for _, v := range p.Spec.Validations {
			want[v.Message] = true
		}
	}
	raw, err := os.ReadFile("../../../services/control-plane/internal/kube/denials.txt")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, l := range strings.Split(strings.TrimRight(string(raw), "\n"), "\n") {
		have[l] = true
	}
	var miss, extra []string
	for k := range want {
		if !have[k] {
			miss = append(miss, k)
		}
	}
	for k := range have {
		if !want[k] {
			extra = append(extra, k)
		}
	}
	sort.Strings(miss)
	sort.Strings(extra)
	if len(want) < 15 {
		t.Errorf("only %d sentences in the chart", len(want))
	}
	for _, k := range miss {
		t.Errorf("the chart has a sentence that internal/kube/denials.txt lacks: %q", k)
	}
	for _, k := range extra {
		t.Errorf("internal/kube/denials.txt has a sentence that the chart does not: %q", k)
	}
	if t.Failed() && os.Getenv("UPDATE_DENIALS") != "" {
		var all []string
		for k := range want {
			all = append(all, k)
		}
		sort.Strings(all)
		_ = os.WriteFile("../../../services/control-plane/internal/kube/denials.txt", []byte(strings.Join(all, "\n")+"\n"), 0o644)
	}
}
