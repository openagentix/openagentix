package guardtest

// The control plane repeats the sentence of an admission refusal only when it is one of the chart's own (internal/kube/denials.txt). The list and the chart
// must be the same set, so the sentence that the controller shows is never a sentence that the chart does not have.

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestTheControlPlaneListOfRefusalSentencesIsTheChartsOwn(t *testing.T) {
	r := render(t, registrySets...)
	want := map[string]bool{}
	for _, p := range r.Policies {
		if p.Name != gwGuardName && p.Name != gwStatusGuard && p.Name != linkPolicy {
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

// The controller tells a taken name from a refusal of its own render by one sentence of the chart (ADR 0033 Amendment 8): the guard's refusal to take an object that
// does not carry the labels. The sentence is a constant of the reconciler; it must be a message of the chart's gateway guard, word for word.
func TestTheSentenceThatMeansATakenNameIsTheChartsOwn(t *testing.T) {
	src, err := os.ReadFile("../../../services/control-plane/internal/registrygw/reconciler.go")
	if err != nil {
		t.Fatal(err)
	}
	const key = "const denialTakesObject = "
	i := strings.Index(string(src), key)
	if i < 0 {
		t.Fatal("the reconciler has no denialTakesObject")
	}
	line := string(src)[i+len(key):]
	line = line[:strings.IndexByte(line, '\n')]
	sentence, err := strconv.Unquote(line)
	if err != nil {
		t.Fatalf("the constant is not a plain string: %v", err)
	}
	r := render(t, registrySets...)
	for _, p := range r.Policies {
		if p.Name != gwGuardName {
			continue
		}
		for _, v := range p.Spec.Validations {
			if v.Message == sentence {
				return
			}
		}
	}
	t.Errorf("no validation of %s has the message %q", gwGuardName, sentence)
}
