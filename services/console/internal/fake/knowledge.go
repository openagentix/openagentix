package fake

import (
	"context"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/knowledge"
)

// Knowledge is the demo mode's overview of the knowledge base: invented, like the rest of the demo data. The server marks the answer as demo.
type Knowledge struct{}

func (Knowledge) Knowledge(context.Context) (knowledge.Overview, error) {
	now := time.Now().UTC()
	at := func(h int) string { return now.Add(-time.Duration(h) * time.Hour).Format(time.RFC3339) }
	return knowledge.Overview{
		Configured: true,
		Collections: []knowledge.Collection{
			{Name: "demo-policies", Documents: 4, Chunks: 31, LastIngest: at(2)},
			{Name: "demo-runbooks", Documents: 12, Chunks: 148, LastIngest: at(30)},
			{Name: "demo-empty", Documents: 0, Chunks: 0},
		},
		Graph: knowledge.Graph{Enabled: true, Collections: []knowledge.GraphCollection{
			{Name: "demo-runbooks", Entities: 57, Relations: 83, Jobs: knowledge.Jobs{Pending: 2, Done: 31, Failed: 1},
				EntityTypes:   []knowledge.TypeCount{{Name: "service", Count: 24}, {Name: "team", Count: 9}, {Name: "system", Count: 7}, {Name: "other", Count: 17}},
				RelationTypes: []knowledge.TypeCount{{Name: "depends_on", Count: 41}, {Name: "owned_by", Count: 29}, {Name: "other", Count: 13}}},
			{Name: "demo-policies", Entities: 0, Relations: 0, EntityTypes: []knowledge.TypeCount{}, RelationTypes: []knowledge.TypeCount{}},
		}},
	}, nil
}
