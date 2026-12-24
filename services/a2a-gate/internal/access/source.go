package access

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/openagentix/openagentix/services/a2a-gate/internal/rules"
)

// DefaultPoll is how often the directory is checked.
const DefaultPoll = 10 * time.Second

// Source is the current access list of a directory. It never calls the API server.
type Source struct {
	dir  string
	cfg  Config
	log  *slog.Logger
	cur  atomic.Pointer[Snapshot]
	last atomic.Pointer[string] // the last problem logged, so an unchanged fault is logged once
}

// NewSource builds a Source. dir empty: no grants, ever.
func NewSource(dir string, c Config, log *slog.Logger) *Source {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	s := &Source{dir: dir, cfg: c, log: log}
	s.cur.Store(&Snapshot{})
	return s
}

// Identity returns the caller of a ServiceAccount that has grants in the current list, or nil.
func (s *Source) Identity(ns, name string) *rules.Caller { return s.cur.Load().Identity(ns, name) }

// Len is the number of grants in the current list.
func (s *Source) Len() int { return s.cur.Load().Len() }

// Run reloads every poll until ctx is done.
func (s *Source) Run(ctx context.Context, poll time.Duration) {
	if poll <= 0 {
		poll = DefaultPoll
	}
	t := time.NewTicker(poll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.Reload()
		}
	}
}

// Reload reads the directory once. A list that is missing or refused gives no resource grants at all (never the old list:
// an old list can keep a revoked grant alive). The reason is logged once per change, never the content.
func (s *Source) Reload() {
	if s.dir == "" {
		return
	}
	files, err := readDir(s.dir)
	var snap *Snapshot
	if err == nil {
		snap, err = Parse(files, s.cfg)
	}
	if err != nil {
		s.cur.Store(&Snapshot{})
		msg := err.Error()
		if p := s.last.Load(); p == nil || *p != msg {
			s.last.Store(&msg)
			s.log.Warn("access list refused: no resource grants are in force, chart callers are unaffected", "reason", msg)
		}
		return
	}
	s.cur.Store(snap)
	if s.last.Swap(nil) != nil {
		s.log.Info("access list accepted again", "grants", snap.Len())
	}
}

// readDir reads every key of the mounted ConfigMap. The kubelet swaps the "..data" link atomically, so it is resolved once
// and the whole list is read from that one version. Entries that start with a dot are the kubelet's own and are skipped.
// A directory without that link (a plain directory in a test) is read as it is.
func readDir(dir string) (map[string]string, error) {
	base := dir
	if t, err := os.Readlink(filepath.Join(dir, "..data")); err == nil {
		base = filepath.Join(dir, t)
	}
	ents, err := os.ReadDir(base) // names and content come from the same version
	if err != nil {
		return nil, errors.New("access list refused: the directory cannot be read")
	}
	out := map[string]string{}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if len(out) >= MaxEntries {
			return nil, errors.New("access list refused: more than 500 entries")
		}
		f, err := os.Open(filepath.Join(base, e.Name()))
		if err != nil {
			return nil, errors.New("access list refused: an entry cannot be read")
		}
		b, err := io.ReadAll(io.LimitReader(f, MaxValueBytes+1))
		_ = f.Close()
		if err != nil {
			return nil, errors.New("access list refused: an entry cannot be read")
		}
		out[e.Name()] = string(b)
	}
	return out, nil
}
