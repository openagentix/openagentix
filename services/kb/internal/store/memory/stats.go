package memory

import (
	"context"
	"sort"

	"github.com/openagentix/openagentix/services/kb/internal/store"
)

var _ store.StatsReader = (*Store)(nil)

// CollectionStats implements store.StatsReader.
func (s *Store) CollectionStats(_ context.Context) ([]store.CollectionStat, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	by := map[string]*store.CollectionStat{}
	for k, e := range s.m {
		c := by[k.collection]
		if c == nil {
			c = &store.CollectionStat{Name: k.collection}
			by[k.collection] = c
		}
		c.Documents++
		c.Chunks += len(e.chunks)
		if e.doc.UpdatedAt.After(c.LastIngest) {
			c.LastIngest = e.doc.UpdatedAt
		}
	}
	out := make([]store.CollectionStat, 0, len(by))
	for _, c := range by {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// GraphShape implements store.StatsReader.
func (s *Store) GraphShape(_ context.Context, collection string) (store.GraphShape, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	et, rt := map[string]int{}, map[string]int{}
	for _, e := range s.g.entities {
		if e.Collection == collection {
			et[e.Type]++
		}
	}
	for _, r := range s.g.relations {
		if r.Collection == collection {
			rt[r.Predicate]++
		}
	}
	return store.GraphShape{EntityTypes: sortedCounts(et), RelationTypes: sortedCounts(rt)}, nil
}

func sortedCounts(m map[string]int) []store.TypeCount {
	out := make([]store.TypeCount, 0, len(m))
	for n, c := range m {
		out = append(out, store.TypeCount{Name: n, Count: c})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Name < out[j].Name
	})
	return out
}
