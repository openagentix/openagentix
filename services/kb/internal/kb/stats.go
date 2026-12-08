package kb

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/openagentix/openagentix/services/kb/internal/store"
)

// The console's stats (ADR 0007, Amendment 2). Everything here is a count, a collection name, a label the operator declared or a time. No document
// text, no chunk text, no title, no source address, no entity name, no evidence. The JSON field names are the contract with the console.

// maxStatsTypes is how many entity types and how many relation types are listed for one collection; the rest is added up under "other".
const maxStatsTypes = 20

// ErrStatsUnsupported is returned when the store has no store.StatsReader.
var ErrStatsUnsupported = errors.New("the store cannot give statistics")

// TypeCountView is one entity type or one relation predicate and how many there are.
type TypeCountView struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// CollectionView is one row of the collection table.
type CollectionView struct {
	Name       string `json:"name"`
	Documents  int    `json:"documents"`
	Chunks     int    `json:"chunks"`
	LastIngest string `json:"lastIngest"` // RFC 3339 in UTC; empty when unknown
}

// GraphJobsView counts extraction jobs.
type GraphJobsView struct {
	Pending int `json:"pending"`
	Done    int `json:"done"`
	Failed  int `json:"failed"`
}

// GraphView is the graph of one collection. Labels are listed only when the collection has a declared graph schema (ADR 0030); without one the
// entity types and predicates are free text that a model chose and may be a person's name, so only the totals are shown.
type GraphView struct {
	Name          string          `json:"name"`
	Entities      int             `json:"entities"`
	Relations     int             `json:"relations"`
	Jobs          GraphJobsView   `json:"jobs"`
	Schema        bool            `json:"schema"`
	EntityTypes   []TypeCountView `json:"entityTypes"`
	RelationTypes []TypeCountView `json:"relationTypes"`
}

// GraphSection is the graph part of the answer. Enabled is false when the graph is off; then Collections is empty.
type GraphSection struct {
	Enabled     bool        `json:"enabled"`
	Collections []GraphView `json:"collections"`
}

// ConsoleStatsView is the whole answer of GET /v1/stats.
type ConsoleStatsView struct {
	Collections []CollectionView `json:"collections"`
	Graph       GraphSection     `json:"graph"`
}

// schemaLabels returns the entity type and relation type names a collection's schema declares, or ok false when it has no schema.
func (s *Service) schemaLabels(ctx context.Context, collection string) (ent, rel map[string]bool, ok bool, err error) {
	if !s.SchemasEnabled() {
		return nil, nil, false, nil
	}
	x, err := s.Store.GetGraphSchema(ctx, collection)
	if errors.Is(err, store.ErrSchemaNotFound) {
		return nil, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, err
	}
	var g store.GraphSchema
	if err := json.Unmarshal(x.Body, &g); err != nil {
		return nil, nil, false, nil // an unreadable body shows no labels
	}
	ent, rel = map[string]bool{}, map[string]bool{}
	for _, e := range g.EntityTypes {
		ent[e.Name] = true
	}
	for _, r := range g.RelationTypes {
		rel[r.Name] = true
	}
	return ent, rel, true, nil
}

// ConsoleStats reads the metadata the console shows. It is not scoped to a caller: the route that serves it is the console's own.
func (s *Service) ConsoleStats(ctx context.Context) (ConsoleStatsView, error) {
	sr, ok := s.Store.(store.StatsReader)
	if !ok {
		return ConsoleStatsView{}, ErrStatsUnsupported
	}
	cols, err := sr.CollectionStats(ctx)
	if err != nil {
		return ConsoleStatsView{}, err
	}
	out := ConsoleStatsView{Collections: make([]CollectionView, 0, len(cols)), Graph: GraphSection{Collections: []GraphView{}}}
	for _, c := range cols {
		v := CollectionView{Name: c.Name, Documents: c.Documents, Chunks: c.Chunks}
		if !c.LastIngest.IsZero() {
			v.LastIngest = c.LastIngest.UTC().Format(time.RFC3339)
		}
		out.Collections = append(out.Collections, v)
	}
	if !s.GraphEnabled() {
		return out, nil
	}
	out.Graph.Enabled = true
	for _, c := range cols {
		st, err := s.Store.GraphStats(ctx, c.Name)
		if err != nil {
			return ConsoleStatsView{}, err
		}
		gv := GraphView{
			Name: c.Name, Entities: st.Entities, Relations: st.Relations,
			Jobs:        GraphJobsView{Pending: st.JobsPending, Done: st.JobsDone, Failed: st.JobsFailed},
			EntityTypes: []TypeCountView{}, RelationTypes: []TypeCountView{},
		}
		ent, rel, has, err := s.schemaLabels(ctx, c.Name)
		if err != nil {
			return ConsoleStatsView{}, err
		}
		if has {
			sh, err := sr.GraphShape(ctx, c.Name)
			if err != nil {
				return ConsoleStatsView{}, err
			}
			gv.Schema = true
			gv.EntityTypes, gv.RelationTypes = foldTypes(sh.EntityTypes, ent), foldTypes(sh.RelationTypes, rel)
		}
		out.Graph.Collections = append(out.Graph.Collections, gv)
	}
	return out, nil
}

// foldTypes keeps the labels in the allowed set (the labels of the collection's schema), at most maxStatsTypes of them (the input is sorted by count),
// and adds up the rest under "other". The counts always add up to the input's. An empty allowed set gives no list.
func foldTypes(in []store.TypeCount, allowed map[string]bool) []TypeCountView {
	out := make([]TypeCountView, 0, len(in))
	if len(allowed) == 0 {
		return out
	}
	other := 0
	for _, t := range in {
		if allowed[t.Name] && len(out) < maxStatsTypes {
			out = append(out, TypeCountView{Name: t.Name, Count: t.Count})
			continue
		}
		other += t.Count
	}
	if other > 0 {
		out = append(out, TypeCountView{Name: "other", Count: other})
	}
	return out
}
