package api

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func TestAccessFromObjectDecodesAndRefusesAnotherKind(t *testing.T) {
	a, err := AccessFromObject(map[string]any{"apiVersion": APIVersion, "kind": AccessKind,
		"metadata": map[string]any{"name": "x", "namespace": "kagent", "generation": float64(3)},
		"spec": map[string]any{"caller": map[string]any{"serviceAccount": map[string]any{"namespace": "ci", "name": "s"}},
			"agents": []any{map[string]any{"name": "a"}}, "userId": map[string]any{"exact": "ci:s"}, "methods": []any{"SendMessage"}}})
	if err != nil || a.Spec.Caller.ServiceAccount.Name != "s" || a.Metadata.Generation != 3 || a.Spec.UserID.Exact != "ci:s" {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := AccessFromObject(map[string]any{"apiVersion": APIVersion, "kind": Kind}); err == nil {
		t.Fatal("an AgentDefinition is not an AgentAccess")
	}
}

func TestAccessStatusPatchHasEveryListAndKeepsTransitionTime(t *testing.T) {
	var s AccessStatus
	s.SetCondition(Condition{Type: CondAccepted, Status: "True", Reason: "Accepted"}, "2026-12-10T10:00:00Z", 1)
	s.SetCondition(Condition{Type: CondAccepted, Status: "True", Reason: "Accepted", Message: "x"}, "2026-12-10T11:00:00Z", 2)
	if c := s.Condition(CondAccepted); c.LastTransitionTime != "2026-12-10T10:00:00Z" || c.ObservedGeneration != 2 {
		t.Fatalf("a condition whose status did not change keeps its time: %+v", c)
	}
	st := s.Patch()["status"].(map[string]any)
	for _, k := range []string{"agents", "methods", "violations", "conditions"} {
		if v, ok := st[k].([]any); !ok || v == nil {
			t.Errorf("%s must be an empty list, never null: %v", k, st[k])
		}
	}
}

func TestAccessReasonsAreDocumentedAndNoneIsForAnotherKind(t *testing.T) {
	for _, c := range []string{CondAccepted, CondReady, CondSynced} {
		if len(AccessReasonsFor(c)) == 0 {
			t.Errorf("no reasons for %s", c)
		}
	}
	if ValidAccessReason(CondAccepted, "Ready") || ValidAccessReason(CondReady, "PolicyViolation") || ValidAccessReason("Nope", "Accepted") {
		t.Fatal("a reason belongs to one condition")
	}
	if ValidAccessReason(CondAccepted, "KeyFailed") {
		t.Fatal("the reasons of AgentDefinition are not the reasons of AgentAccess")
	}
}

// The generated reference page prints the table; a reason without a row, or a row without a reason, fails here (the page is also
// checked against the generator by hack/docs/tests/run.sh).
func TestReferencePageHasEveryAccessReason(t *testing.T) {
	raw, err := os.ReadFile("../../../../docs/diary/reference/agentaccess.md")
	if err != nil {
		t.Skip("the docs are not next to the module")
	}
	page := string(raw)
	total := 0
	for _, typ := range []string{CondAccepted, CondReady, CondSynced} {
		for _, r := range AccessReasonsFor(typ) {
			total++
			if row := "| `" + typ + "` | `" + r.Reason + "` | " + r.Status + " | "; !strings.Contains(page, row) {
				t.Errorf("the reference page has no row starting %q", row)
			}
		}
	}
	rows := 0
	for _, l := range strings.Split(page, "\n") {
		if regexp.MustCompile("^\\| `(Accepted|Ready|Synced)` \\| `[A-Za-z]+` \\| (True|False|Unknown) \\|").MatchString(l) {
			rows++
		}
	}
	if rows != total {
		t.Errorf("the page has %d reason rows, the code %d", rows, total)
	}
}
