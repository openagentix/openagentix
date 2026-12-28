package registry

import (
	"encoding/json"
	"os"
	"testing"
)

func TestOriginsAreComparedInNormalForm(t *testing.T) {
	b, err := os.ReadFile("testdata/origins.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Cases []struct {
			In  string  `json:"in"`
			Out *string `json:"out"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Cases) < 30 {
		t.Fatal("the table is too short")
	}
	for _, c := range doc.Cases {
		got, ok := normalOrigin(c.In)
		switch {
		case c.Out == nil && ok:
			t.Errorf("%q: want no normal form, got %q", c.In, got)
		case c.Out != nil && (!ok || got != *c.Out):
			t.Errorf("%q: got %q (%v), want %q", c.In, got, ok, *c.Out)
		}
	}
}
