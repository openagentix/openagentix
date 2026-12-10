package postgres

import (
	"context"

	"github.com/openagentix/openagentix/services/kb/internal/store"
)

var _ store.StatsReader = (*Store)(nil)

// CollectionStats implements store.StatsReader: counts and the newest write time per collection, no text column is read.
func (s *Store) CollectionStats(ctx context.Context) ([]store.CollectionStat, error) {
	rows, err := s.pool.Query(ctx, s.q(`
		SELECT d.collection, d.documents, coalesce(c.chunks, 0), d.last_ingest
		FROM (SELECT collection, count(*) AS documents, max(updated_at) AS last_ingest
		      FROM {{schema}}.documents GROUP BY collection) d
		LEFT JOIN (SELECT collection, count(*) AS chunks FROM {{schema}}.chunks GROUP BY collection) c USING (collection)
		ORDER BY d.collection`))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.CollectionStat
	for rows.Next() {
		var c store.CollectionStat
		if err := rows.Scan(&c.Name, &c.Documents, &c.Chunks, &c.LastIngest); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GraphShape implements store.StatsReader: the type and predicate columns are grouped and counted, no entity name or evidence is read.
func (s *Store) GraphShape(ctx context.Context, collection string) (store.GraphShape, error) {
	if err := s.needGraph(); err != nil {
		return store.GraphShape{}, err
	}
	var sh store.GraphShape
	var err error
	if sh.EntityTypes, err = s.typeCounts(ctx, `SELECT type, count(*) FROM {{schema}}.entities WHERE collection = $1 GROUP BY type ORDER BY count(*) DESC, type`, collection); err != nil {
		return store.GraphShape{}, err
	}
	if sh.RelationTypes, err = s.typeCounts(ctx, `SELECT predicate, count(*) FROM {{schema}}.relations WHERE collection = $1 GROUP BY predicate ORDER BY count(*) DESC, predicate`, collection); err != nil {
		return store.GraphShape{}, err
	}
	return sh, nil
}

func (s *Store) typeCounts(ctx context.Context, query, collection string) ([]store.TypeCount, error) {
	rows, err := s.pool.Query(ctx, s.q(query), collection)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []store.TypeCount
	for rows.Next() {
		var t store.TypeCount
		if err := rows.Scan(&t.Name, &t.Count); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}
