package kb

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/kb/internal/store"
)

// seedGraph writes a document, a team entity, a person entity named like a person and two relations.
func seedGraph(t *testing.T, s *Service) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.Put(ctx, "kg", "d1", DocInput{Title: "t", Text: "Alpha runs Beta."}); err != nil {
		t.Fatal(err)
	}
	a, _ := s.Store.UpsertEntity(ctx, store.EntityInput{Collection: "kg", Name: "Alpha", Type: "team"})
	b, _ := s.Store.UpsertEntity(ctx, store.EntityInput{Collection: "kg", Name: "Beta", Type: "john_smith"})
	c, _ := s.Store.UpsertEntity(ctx, store.EntityInput{Collection: "kg", Name: "Carol", Type: "john_smith"})
	for _, r := range []store.Relation{
		{Collection: "kg", SrcID: a.ID, DstID: b.ID, Predicate: "owns", DocumentID: "d1"},
		{Collection: "kg", SrcID: a.ID, DstID: c.ID, Predicate: "alice_meets_bob", DocumentID: "d1"},
	} {
		if _, err := s.Store.AddRelation(ctx, r); err != nil {
			t.Fatal(err)
		}
	}
}

// With no graph schema the labels are free text that a model chose: only the totals are shown.
func TestConsoleStatsWithoutASchemaShowsTotalsAndNoLabels(t *testing.T) {
	s := graphSvc()
	seedGraph(t, s)
	st, err := s.ConsoleStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !st.Graph.Enabled || len(st.Graph.Collections) != 1 {
		t.Fatalf("graph: %+v", st.Graph)
	}
	g := st.Graph.Collections[0]
	if g.Entities != 3 || g.Relations != 2 || g.Schema {
		t.Fatalf("totals: %+v", g)
	}
	if len(g.EntityTypes) != 0 || len(g.RelationTypes) != 0 {
		t.Fatalf("no labels without a schema: %+v", g)
	}
	raw, _ := json.Marshal(st)
	for _, leak := range []string{"john_smith", "alice_meets_bob", "Alpha", "Carol"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("%q is in the answer: %s", leak, raw)
		}
	}
}

// With a schema only its own labels are shown; any other label (here a person-like type) is added up under other.
func TestConsoleStatsWithASchemaShowsOnlyItsLabels(t *testing.T) {
	s := schemaSvc()
	ctx := context.Background()
	if _, err := s.PutGraphSchema(ctx, "kg", []byte(`{"version":1,"entityTypes":[{"name":"team"}],"relationTypes":[{"name":"owns","from":["team"],"to":["team"]}]}`)); err != nil {
		t.Fatal(err)
	}
	// rows that bypass the load check, as old rows from before the schema would
	seedGraph(t, s)
	st, err := s.ConsoleStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	g := st.Graph.Collections[0]
	if !g.Schema {
		t.Fatalf("the collection has a schema: %+v", g)
	}
	by := map[string]int{}
	for _, tc := range g.EntityTypes {
		by[tc.Name] = tc.Count
	}
	if by["team"] != 1 || by["other"] != 2 || len(by) != 2 {
		t.Fatalf("entity types: %+v", g.EntityTypes)
	}
	rel := map[string]int{}
	for _, tc := range g.RelationTypes {
		rel[tc.Name] = tc.Count
	}
	if rel["owns"] != 1 || rel["other"] != 1 || len(rel) != 2 {
		t.Fatalf("relation types: %+v", g.RelationTypes)
	}
	raw, _ := json.Marshal(st)
	if strings.Contains(string(raw), "john_smith") || strings.Contains(string(raw), "alice_meets_bob") {
		t.Fatalf("a label that is not in the schema is in the answer: %s", raw)
	}
}

func TestFoldTypesCapsTheListAndKeepsTheSum(t *testing.T) {
	var in []store.TypeCount
	allowed := map[string]bool{}
	for i := 0; i < 30; i++ {
		n := "t" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		in = append(in, store.TypeCount{Name: n, Count: 100 - i})
		allowed[n] = true
	}
	out := foldTypes(in, allowed)
	if len(out) != maxStatsTypes+1 || out[len(out)-1].Name != "other" {
		t.Fatalf("got %d entries, last %+v", len(out), out[len(out)-1])
	}
	total, want := 0, 0
	for _, o := range out {
		total += o.Count
	}
	for _, i := range in {
		want += i.Count
	}
	if total != want {
		t.Fatalf("counts must add up: %d vs %d", total, want)
	}
	if got := foldTypes(in, nil); len(got) != 0 {
		t.Fatalf("no allowed set means no labels: %+v", got)
	}
}
