package storetest

import (
	"context"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/kb/internal/store"
)

// runStats checks the metadata-only reads the console uses (store.StatsReader): counts and times, never text.
func runStats(t *testing.T, f Factory, run func(string, func(*testing.T, store.Store))) {
	ctx := context.Background()
	reader := func(t *testing.T, s store.Store) store.StatsReader {
		t.Helper()
		sr, ok := s.(store.StatsReader)
		if !ok {
			t.Fatal("the store does not implement store.StatsReader")
		}
		return sr
	}

	run("stats: documents, chunks and last ingest per collection", func(t *testing.T, s store.Store) {
		sr := reader(t, s)
		if got, err := sr.CollectionStats(ctx); err != nil || len(got) != 0 {
			t.Fatalf("empty store: %v, %v", got, err)
		}
		before := time.Now().Add(-time.Minute)
		if err := s.UpsertDocument(ctx, doc("b-docs", "x", "X"), ch("one", "two", "three")); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertDocument(ctx, doc("b-docs", "y", "Y"), ch("four")); err != nil {
			t.Fatal(err)
		}
		if err := s.UpsertDocument(ctx, doc("a-docs", "z", "Z"), ch("five", "six")); err != nil {
			t.Fatal(err)
		}
		got, err := sr.CollectionStats(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Name != "a-docs" || got[1].Name != "b-docs" {
			t.Fatalf("want a-docs then b-docs, got %+v", got)
		}
		if got[0].Documents != 1 || got[0].Chunks != 2 || got[1].Documents != 2 || got[1].Chunks != 4 {
			t.Fatalf("counts: %+v", got)
		}
		for _, c := range got {
			if c.LastIngest.Before(before) || c.LastIngest.After(time.Now().Add(time.Minute)) {
				t.Fatalf("last ingest of %s is %v", c.Name, c.LastIngest)
			}
		}
		// a replaced document is still one document and has the new chunk count
		if err := s.UpsertDocument(ctx, doc("a-docs", "z", "Z"), ch("only")); err != nil {
			t.Fatal(err)
		}
		got, _ = sr.CollectionStats(ctx)
		if got[0].Documents != 1 || got[0].Chunks != 1 {
			t.Fatalf("after replace: %+v", got[0])
		}
	})

	if !f.Graph {
		return
	}
	run("stats: graph shape counts types and predicates, no names", func(t *testing.T, s store.Store) {
		sr := reader(t, s)
		g := graphFixture{t: t, ctx: ctx, s: s}
		g.doc("g", "d1", "one")
		a := g.ent("g", "Alpha Secret Name", "service")
		b := g.ent("g", "Beta", "service")
		c := g.ent("g", "Carol", "person")
		g.rel("g", a, b, "depends_on", "d1", 0)
		g.rel("g", c, a, "owns", "d1", 0)
		g.rel("g", c, b, "owns", "d1", 0)
		sh, err := sr.GraphShape(ctx, "g")
		if err != nil {
			t.Fatal(err)
		}
		if len(sh.EntityTypes) != 2 || sh.EntityTypes[0] != (store.TypeCount{Name: "service", Count: 2}) || sh.EntityTypes[1] != (store.TypeCount{Name: "person", Count: 1}) {
			t.Fatalf("entity types: %+v", sh.EntityTypes)
		}
		if len(sh.RelationTypes) != 2 || sh.RelationTypes[0] != (store.TypeCount{Name: "owns", Count: 2}) || sh.RelationTypes[1] != (store.TypeCount{Name: "depends_on", Count: 1}) {
			t.Fatalf("relation types: %+v", sh.RelationTypes)
		}
		if other, err := sr.GraphShape(ctx, "other"); err != nil || len(other.EntityTypes) != 0 || len(other.RelationTypes) != 0 {
			t.Fatalf("other collection: %+v, %v", other, err)
		}
	})
}
