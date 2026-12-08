package kb

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/openagentix/openagentix/services/kb/internal/store"
)

// The console's stats (ADR 0007, Amendment 2). Everything here is a count, a collection name, a type label or a time. No document text, no chunk
// text, no title, no source address, no entity name, no evidence. The JSON field names are the contract with the console.

// maxStatsTypes is how many entity types and how many relation types are listed for one collection; the rest is added up under "other".
const maxStatsTypes = 20

// typeLabelRe is what a type or a predicate must look like to be shown. Entity types of an unchecked graph are free text that a model chose, so
// anything else is folded into "other" instead of being copied.
var typeLabelRe = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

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

// GraphView is the graph of one collection.
type GraphView struct {
	Name          string          `json:"name"`
	Entities      int             `json:"entities"`
	Relations     int             `json:"relations"`
	Jobs          GraphJobsView   `json:"jobs"`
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
		sh, err := sr.GraphShape(ctx, c.Name)
		if err != nil {
			return ConsoleStatsView{}, err
		}
		out.Graph.Collections = append(out.Graph.Collections, GraphView{
			Name: c.Name, Entities: st.Entities, Relations: st.Relations,
			Jobs:        GraphJobsView{Pending: st.JobsPending, Done: st.JobsDone, Failed: st.JobsFailed},
			EntityTypes: sanitizeTypes(sh.EntityTypes), RelationTypes: sanitizeTypes(sh.RelationTypes),
		})
	}
	return out, nil
}

// sanitizeTypes keeps the labels that look like plain snake_case words, at most maxStatsTypes of them (the input is sorted by count), and adds
// up the rest under "other". The counts always add up to the input's.
func sanitizeTypes(in []store.TypeCount) []TypeCountView {
	out := make([]TypeCountView, 0, len(in))
	other := 0
	for _, t := range in {
		if typeLabelRe.MatchString(t.Name) && len(out) < maxStatsTypes {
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
