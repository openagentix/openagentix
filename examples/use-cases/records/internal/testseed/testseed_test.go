package testseed

import (
	"database/sql"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
)

var reps atomic.Int64

func TestMain(m *testing.M) { os.Exit(Run(m)) }

func TestEveryTestGetsItsOwnCopyAndTheSeedRunsOnce(t *testing.T) {
	runs := 0
	key := fmt.Sprintf("k%d", reps.Add(1)) // new for every repetition of the test (-count)
	seed := func(db *sql.DB) error {
		runs++
		_, err := db.Exec(`CREATE TABLE seeded(v TEXT); INSERT INTO seeded VALUES('a')`)
		return err
	}
	a := Open(t, key, seed)
	b := Open(t, key, seed)
	if runs != 1 {
		t.Fatalf("the seed ran %d times, want 1", runs)
	}
	if _, err := a.Exec(`INSERT INTO seeded VALUES('only in a')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.QueryRow(`SELECT COUNT(*) FROM seeded`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("a write in one copy reached the other: %d rows, %v", n, err)
	}
	other := Open(t, key+" other", func(db *sql.DB) error { runs++; _, err := db.Exec(`CREATE TABLE x(v TEXT)`); return err })
	if runs != 2 {
		t.Fatalf("another key must run its own seed, runs = %d", runs)
	}
	if err := other.QueryRow(`SELECT COUNT(*) FROM seeded`).Scan(&n); err == nil {
		t.Fatal("a store of another key holds the table of the first one")
	}
}
