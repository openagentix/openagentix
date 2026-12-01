package graph

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/kb/internal/store"
)

// ADR 0030, slice 6: the bank and the equipment use case each ship a graph schema (seed/graph/schema.yaml) and hand-written facts. The facts must fit
// the schema, because install.sh sets the schema first and then loads the facts, and a fact set that does not fit is refused. YAML is read with yq (the
// Python jq wrapper `yq -c .`, as in the other tests that shell out to it); without yq the test skips.
func useCaseJSON(t *testing.T, rel string) []byte {
	t.Helper()
	if _, err := exec.LookPath("yq"); err != nil {
		t.Skip("yq is not installed")
	}
	p := filepath.Join("..", "..", "..", "..", "examples", "use-cases", rel)
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("the use case file %s does not exist: %v", rel, err)
	}
	out, err := exec.Command("yq", "-c", ".", p).Output()
	if err != nil {
		t.Fatalf("yq could not read %s: %v", rel, err)
	}
	return out
}

func useCase(t *testing.T, dir, facts string) (store.GraphSchema, store.FactSet) {
	t.Helper()
	g, _, _, err := ParseSchema(useCaseJSON(t, dir+"/seed/graph/schema.yaml"))
	if err != nil {
		t.Fatalf("%s: the schema is refused: %v", dir, err)
	}
	var fs store.FactSet
	if err := json.Unmarshal(useCaseJSON(t, dir+"/seed/graph/"+facts), &fs); err != nil {
		t.Fatal(err)
	}
	fs.Collection, fs.ID = dir, "seed" // without them Resolve fails and the relations would not be checked
	return g, fs
}

// violations validates the fact set (which resolves the ends of every relation) and checks it against the schema.
func violations(t *testing.T, g store.GraphSchema, fs store.FactSet) []store.Violation {
	t.Helper()
	v, err := ValidateFactSetFor(fs, true)
	if err != nil {
		t.Fatalf("the fact set is not valid: %v", err)
	}
	if _, err := v.Resolve(); err != nil {
		t.Fatalf("the relations do not resolve, so they would not be checked: %v", err)
	}
	return store.CheckFactSet(&g, v)
}

func TestUseCaseFactsFitTheirSchema(t *testing.T) {
	for _, c := range []struct{ dir, facts string }{{"bank", "dispute-facts.yaml"}, {"equipment", "service-facts.yaml"}} {
		g, fs := useCase(t, c.dir, c.facts)
		if len(fs.Entities) == 0 || len(fs.Relations) == 0 {
			t.Fatalf("%s: the control is empty: %d entities, %d relations", c.dir, len(fs.Entities), len(fs.Relations))
		}
		if _, err := ValidateFactSetFor(fs, true); err != nil {
			t.Errorf("%s: the fact set is not valid: %v", c.dir, err)
			continue
		}
		for _, v := range violations(t, g, fs) {
			t.Errorf("%s: %s breaks the schema (%s)", c.dir, v.At, v.Rule)
		}
	}
}

// The schema must refuse what it is there for: an id that has the wrong form, a type that is not declared, a relation whose ends do not fit.
func TestUseCaseSchemasRefuseWhatTheyAreFor(t *testing.T) {
	cases := []struct {
		dir, facts, from, to, rule string
	}{
		{"bank", "dispute-facts.yaml", "Case DSP-2026-0006", "Case DSP-26-6", "key"},
		{"bank", "dispute-facts.yaml", "Device dev-7f3a91c2", "Device dev-7F3A91C2", "key"},
		{"equipment", "service-facts.yaml", "Machine KH4120-00317", "Machine KH4120-317", "key"},
		{"equipment", "service-facts.yaml", "Part P-10361", "Part 10361", "key"},
		{"equipment", "service-facts.yaml", "Fault E-317", "Fault 317", "key"},
		// issue 293: the types that have a real id form in the seed carry a key too (reason code, role, dealer)
		{"bank", "dispute-facts.yaml", "P20 Duplicate processing", "Duplicate processing", "key"},
		{"bank", "dispute-facts.yaml", "Role desk-lead", "Disputes desk lead", "key"},
		{"equipment", "service-facts.yaml", "D-403 Copperton Machinery", "Copperton Machinery", "key"},
		{"equipment", "service-facts.yaml", "Role dealer-manager", "Dealer manager", "key"},
	}
	for _, c := range cases {
		g, fs := useCase(t, c.dir, c.facts)
		raw, _ := json.Marshal(fs)
		var bad store.FactSet
		if err := json.Unmarshal([]byte(strings.ReplaceAll(string(raw), c.from, c.to)), &bad); err != nil {
			t.Fatal(err)
		}
		bad.Collection, bad.ID = fs.Collection, fs.ID
		if string(raw) == strings.ReplaceAll(string(raw), c.from, c.to) {
			t.Fatalf("%s: the control did not change anything: %q is not in the facts", c.dir, c.from)
		}
		found := false
		for _, v := range violations(t, g, bad) {
			if v.Rule == c.rule {
				found = true
			}
		}
		if !found {
			t.Errorf("%s: %q instead of %q was not refused by rule %s", c.dir, c.to, c.from, c.rule)
		}
	}
	// a type that is not declared (a built-in one) and a relation with the wrong ends
	g, fs := useCase(t, "bank", "dispute-facts.yaml")
	fs.Entities[0].Type = "organization"
	found := false
	for _, v := range violations(t, g, fs) {
		if v.Rule == "type" {
			found = true
		}
	}
	if !found {
		t.Errorf("a built-in type was not refused in a collection with the bank schema")
	}
	g, fs = useCase(t, "bank", "dispute-facts.yaml")
	for i := range fs.Relations {
		if fs.Relations[i].Predicate == "seen_on_device" {
			fs.Relations[i].Source, fs.Relations[i].Target = fs.Relations[i].Target, fs.Relations[i].Source
			break
		}
	}
	found = false
	for _, v := range violations(t, g, fs) {
		if v.Rule == "from" || v.Rule == "to" {
			found = true
		}
	}
	if !found {
		t.Errorf("a relation with its ends swapped was not refused: %v", violations(t, g, fs))
	}
}
