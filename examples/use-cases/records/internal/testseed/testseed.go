// Package testseed is for tests only. Seeding a use case store takes about 14,000 inserts, which is
// several seconds under -race, and nearly every test seeded its own store (issue 194: the nightly
// flake sweep, 20 runs with -race, did not finish in 30 minutes). Open seeds one store per test
// binary and per key, and gives each test its own file copy of it.
package testseed

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/openagentix/openagentix/examples/use-cases/records/internal/core"
)

type template struct {
	once sync.Once
	path string
	err  error
}

var (
	mu        sync.Mutex
	templates = map[string]*template{}
	dir       string
)

// Open returns an open store that holds what seed wrote, in a file of its own. seed runs once per key in
// the test binary, on a store that is empty; the key names the seed and what it depends on (the use
// case and the clock), so two seeds that differ never share a key.
func Open(t testing.TB, key string, seed func(db *sql.DB) error) *sql.DB {
	t.Helper()
	mu.Lock()
	if dir == "" {
		d, err := os.MkdirTemp("", "testseed-*")
		if err != nil {
			mu.Unlock()
			t.Fatal(err)
		}
		dir = d
	}
	tpl := templates[key]
	if tpl == nil {
		tpl = &template{}
		templates[key] = tpl
	}
	root := dir
	mu.Unlock()
	sum := sha256.Sum256([]byte(key))
	tpl.once.Do(func() { tpl.path, tpl.err = build(filepath.Join(root, hex.EncodeToString(sum[:8])+".db"), seed) })
	if tpl.err != nil {
		t.Fatalf("seeding the template store %q: %v", key, tpl.err)
	}
	dst := filepath.Join(t.TempDir(), "r.db")
	if err := copyFile(tpl.path, dst); err != nil {
		t.Fatal(err)
	}
	db, err := core.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func build(p string, seed func(db *sql.DB) error) (string, error) {
	db, err := core.Open(p)
	if err != nil {
		return "", err
	}
	if err := seed(db); err != nil {
		_ = db.Close()
		return "", err
	}
	// fold the write-ahead log into the file: only the main file is copied
	if _, err := db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		_ = db.Close()
		return "", err
	}
	return p, db.Close()
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// Run is for TestMain: it runs the tests and removes the template stores.
func Run(m *testing.M) int {
	code := m.Run()
	mu.Lock()
	if dir != "" {
		_ = os.RemoveAll(dir)
	}
	mu.Unlock()
	return code
}
