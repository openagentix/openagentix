package stub

import (
	"net/http"
	"strings"
	"testing"
)

func TestBodyOverTheCapGetsEntityTooLarge(t *testing.T) {
	big := `{"messages":[{"role":"user","content":"` + strings.Repeat("a", maxBody) + `"}]}`
	for name, h := range map[string]http.Handler{"built-in": New(), "scenarios": NewWithScenarios(loadSet(t, disputeJSON))} {
		rec, _ := post(t, h, big)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("%s: status %d, want 413", name, rec.Code)
		}
	}
	if maxBody != 256<<10 {
		t.Fatalf("maxBody is %d, want 256 KiB", maxBody)
	}
}

func TestBodyAtTheCapIsServed(t *testing.T) {
	head := `{"messages":[{"role":"user","content":"`
	tail := `"}]}`
	body := head + strings.Repeat("a", maxBody-len(head)-len(tail)) + tail
	if rec, _ := post(t, New(), body); rec.Code != 200 {
		t.Fatalf("status %d for a body of exactly the cap", rec.Code)
	}
}

// A tool result that is JSON and larger than the cap is kept as text (cut), never parsed into a tree.
func TestLargeToolResultIsNotParsed(t *testing.T) {
	big := `[` + strings.Repeat(`{"a":1},`, maxParsedResult/8+10) + `{"a":1}]`
	if len(big) <= maxParsedResult {
		t.Fatal("test input is not over the cap")
	}
	v, ok := parseResult(big).(string)
	if !ok {
		t.Fatalf("a result over %d bytes was parsed (%T)", maxParsedResult, parseResult(big))
	}
	if len(v) > maxParsedResult {
		t.Fatalf("kept %d bytes, want at most %d", len(v), maxParsedResult)
	}
	if _, ok := parseResult(`{"a":1}`).(map[string]any); !ok {
		t.Fatal("a small JSON result must still be parsed")
	}
}
