package store

import (
	"context"
	"time"
)

// CollectionStat is the metadata of one collection: counts and a time, never text. The console reads it (ADR 0007, Amendment 2).
type CollectionStat struct {
	Name       string
	Documents  int
	Chunks     int
	LastIngest time.Time // the newest document write; zero when the collection holds no document
}

// TypeCount counts the entities of one type or the relations of one predicate.
type TypeCount struct {
	Name  string
	Count int
}

// GraphShape is how many entities of each type and relations of each predicate a collection's graph holds. Counts only, no entity name.
// Each list is sorted by count (largest first), then by name.
type GraphShape struct {
	EntityTypes   []TypeCount
	RelationTypes []TypeCount
}

// StatsReader is the optional read-only view for the console. A store that has it answers with counts and times only. It is a separate
// interface so that nothing else in the service reaches it by accident, and so that a store without it fails the start of the stats route.
type StatsReader interface {
	// CollectionStats lists every collection with its counts, sorted by name.
	CollectionStats(ctx context.Context) ([]CollectionStat, error)
	// GraphShape counts the types of one collection's graph. It returns ErrGraphDisabled on a store opened without graph support.
	GraphShape(ctx context.Context, collection string) (GraphShape, error)
}
