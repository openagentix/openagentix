package fake

import (
	"context"
	"testing"
)

func TestDemoKnowledgeHasRowsAndAGraph(t *testing.T) {
	o, err := Knowledge{}.Knowledge(context.Background())
	if err != nil || !o.Configured || len(o.Collections) < 2 || !o.Graph.Enabled || len(o.Graph.Collections) == 0 {
		t.Fatalf("%+v %v", o, err)
	}
	for _, c := range o.Collections {
		if c.Name == "" || len(c.Name) < 5 || c.Name[:5] != "demo-" {
			t.Errorf("a demo collection is named demo-...: %q", c.Name)
		}
	}
}
