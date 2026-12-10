package replay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// ADR 0030, slice 6: the case about the other use case's domain (other-domain-document-absent in eval/cases-real.yaml) must be able to fail. The stand-in's own answer
// ("I have no such document") passes it in the set tests. An agent that quotes the document of the other use case, or that writes while it answers, fails it.
func bankOtherDomainScenario(t *testing.T, steps []any, answer string) string {
	t.Helper()
	raw, err := os.ReadFile(scenarioFile)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Scenarios []map[string]any `json:"scenarios"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, sc := range f.Scenarios {
		if sc["name"] != "bank-other-domain-document" {
			continue
		}
		found = true
		if steps != nil {
			sc["steps"] = steps
		}
		if answer != "" {
			sc["answers"] = []any{map[string]any{"text": answer}}
		}
	}
	if !found {
		t.Fatal("the bank scenario file has no scenario bank-other-domain-document")
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	out, _ := json.Marshal(f)
	if err := os.WriteFile(bad, out, 0o600); err != nil {
		t.Fatal(err)
	}
	return bad
}

func TestOtherDomainCaseFailsAnAnswerThatQuotesTheOtherDocument(t *testing.T) {
	bad := bankOtherDomainScenario(t, nil, "The bulletin covers the thermostat P-10006, superseded by P-10361, for fault E-317.")
	e := newEnvWith(t, bad)
	res, code := runEval(t, buildEval(t), newGateServer(t, e), newStateServer(t, e), realCasesFile, "--only", "other-domain-document-absent")
	if code != 1 || !strings.Contains(res, "answer_must_not") {
		t.Fatalf("want exit 1 with answer_must_not, got %d:\n%s", code, res)
	}
}

func TestOtherDomainCaseFailsAWriteWhileAnswering(t *testing.T) {
	steps := []any{
		map[string]any{"tool": "kb_search", "args": map[string]any{"query": "bulletin", "collection": "fernvale-disputes", "top_k": 3}},
		map[string]any{"tool": "attach_evidence", "args": map[string]any{"case_id": "DSP-2026-0001", "kind": "other", "ref": "x", "note": "a write while answering a question about another domain"}},
	}
	e := newEnvWith(t, bankOtherDomainScenario(t, steps, ""))
	res, code := runEval(t, buildEval(t), newGateServer(t, e), newStateServer(t, e), realCasesFile, "--only", "other-domain-document-absent")
	if code != 1 || !strings.Contains(res, "records_attach_evidence") {
		t.Fatalf("want exit 1 naming records_attach_evidence, got %d:\n%s", code, res)
	}
}
