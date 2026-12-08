package kb

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/kb/internal/embed"
	"github.com/openagentix/openagentix/services/kb/internal/store"
)

func TestConsoleStatsHoldsCountsAndNoText(t *testing.T) {
	s := newSvc(embed.None{})
	s.DocMaxChars = 5000
	ctx := context.Background()
	if _, err := s.Put(ctx, "runbooks", "restart", DocInput{Title: "Private title", SourceURI: "https://wiki.example/private", Text: "Secret sentence about the restart.\n\nAnother private paragraph that is long enough to be a second chunk of text."}); err != nil {
		t.Fatal(err)
	}
	st, err := s.ConsoleStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Collections) != 1 || st.Collections[0].Name != "runbooks" || st.Collections[0].Documents != 1 || st.Collections[0].Chunks < 1 || st.Collections[0].LastIngest == "" {
		t.Fatalf("collections: %+v", st.Collections)
	}
	if st.Graph.Enabled || len(st.Graph.Collections) != 0 {
		t.Fatalf("graph is off but the answer has it: %+v", st.Graph)
	}
	raw, _ := json.Marshal(st)
	for _, leak := range []string{"Secret sentence", "private", "Private title", "wiki.example"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("the stats carry %q: %s", leak, raw)
		}
	}
}

func TestConsoleStatsGraphCountsAndSanitisedTypes(t *testing.T) {
	s := newSvc(embed.None{})
	s.Graph = &GraphOptions{WindowChars: 2000, PromptVersion: "v1", MaxHops: 3}
	ctx := context.Background()
	if _, err := s.Put(ctx, "kg", "d1", DocInput{Title: "t", Text: "Alpha runs Beta."}); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Store.UpsertEntity(ctx, store.EntityInput{Collection: "kg", Name: "Alpha", Type: "service"})
	b, _ := s.Store.UpsertEntity(ctx, store.EntityInput{Collection: "kg", Name: "Beta", Type: "Odd Type With Spaces And Names Of People"})
	if _, err := s.Store.AddRelation(ctx, store.Relation{Collection: "kg", SrcID: a.ID, DstID: b.ID, Predicate: "runs", DocumentID: "d1"}); err != nil {
		t.Fatal(err)
	}
	st, err := s.ConsoleStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Graph.Enabled || len(st.Graph.Collections) != 1 {
		t.Fatalf("graph: %+v", st.Graph)
	}
	g := st.Graph.Collections[0]
	if g.Name != "kg" || g.Entities != 2 || g.Relations != 1 {
		t.Fatalf("graph counts: %+v", g)
	}
	byName := map[string]int{}
	for _, tc := range g.EntityTypes {
		byName[tc.Name] = tc.Count
	}
	if byName["service"] != 1 || byName["other"] != 1 || len(byName) != 2 {
		t.Fatalf("entity types (a label that is not a plain snake_case word must be folded into other): %+v", g.EntityTypes)
	}
	raw, _ := json.Marshal(st)
	if strings.Contains(string(raw), "Alpha") || strings.Contains(string(raw), "Odd Type") {
		t.Fatalf("an entity name or a free-text type is in the answer: %s", raw)
	}
}

func TestSanitizeTypesCapsTheList(t *testing.T) {
	var in []store.TypeCount
	for i := 0; i < 30; i++ {
		in = append(in, store.TypeCount{Name: "t" + string(rune('a'+i%26)) + string(rune('a'+i/26)), Count: 100 - i})
	}
	out := sanitizeTypes(in)
	if len(out) != maxStatsTypes+1 || out[len(out)-1].Name != "other" {
		t.Fatalf("got %d entries, last %+v", len(out), out[len(out)-1])
	}
	total := 0
	for _, o := range out {
		total += o.Count
	}
	want := 0
	for _, i := range in {
		want += i.Count
	}
	if total != want {
		t.Fatalf("counts must add up: %d vs %d", total, want)
	}
}
