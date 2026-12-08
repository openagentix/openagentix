package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/openagentix/openagentix/services/kb/internal/kb"
)

// MinStatsTokenLen is the shortest value the stats route accepts. The installer makes 64 hex characters.
const MinStatsTokenLen = 32

const maxStatsTokenBytes = 4096

// readStatsToken returns the value in the file, without the trailing white space. It is read on every request, so a rotated value needs no restart.
func readStatsToken(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		var pe *os.PathError
		if errors.As(err, &pe) {
			return "", pe.Err // keep the cause, drop the path
		}
		return "", errors.New("unreadable")
	}
	if len(b) > maxStatsTokenBytes {
		return "", errors.New("too large")
	}
	return strings.TrimSpace(string(b)), nil
}

// statsAuth admits one identity: the console's reader value, a file the installer mounts. The admin token is refused here, as the reader value is
// refused on every other route. A missing, empty or short file refuses everyone.
func (s *server) statsAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		want, err := readStatsToken(s.cfg.StatsReaderFile)
		if err != nil {
			s.log.Warn("stats reader value file is not usable; the stats route refuses every request", "cause", err.Error())
		}
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		gotSum, wantSum := sha256.Sum256([]byte(got)), sha256.Sum256([]byte(want))
		same := subtle.ConstantTimeCompare(gotSum[:], wantSum[:]) == 1
		if err != nil || len(want) < MinStatsTokenLen || !ok || !same {
			w.Header().Set("WWW-Authenticate", `Bearer realm="kb-stats"`)
			writeError(w, http.StatusUnauthorized, "missing or invalid bearer token")
			return
		}
		next(w, r)
	}
}

// stats answers GET /v1/stats: collection names, document and chunk counts, the time of the last write, and where the graph is on, entity and
// relation counts with their type labels. Nothing a document or a chunk says.
func (s *server) stats(w http.ResponseWriter, r *http.Request) {
	v, err := s.svc.ConsoleStats(r.Context())
	if err != nil {
		if errors.Is(err, kb.ErrStatsUnsupported) {
			writeError(w, http.StatusNotImplemented, "this store cannot give statistics")
			return
		}
		s.fail(w, r, err)
		return
	}
	// the audit line: who and how much, never a name
	s.log.Info("stats read", "caller", "console", "collections", len(v.Collections))
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, v)
}

// CheckStatsReaderFile is the start check of the reader value file: it must be readable, long enough, and neither the admin token nor the value of
// any MCP caller (isCaller gets the header form "Bearer <value>"). The error names the problem and never a value.
func CheckStatsReaderFile(path, adminToken string, isCaller func(header string) bool) error {
	v, err := readStatsToken(path)
	if err != nil {
		return fmt.Errorf("the stats reader value file cannot be read: %w", err)
	}
	if len(v) < MinStatsTokenLen {
		return fmt.Errorf("the stats reader value must be at least %d characters", MinStatsTokenLen)
	}
	if adminToken != "" && subtle.ConstantTimeCompare([]byte(v), []byte(adminToken)) == 1 {
		return errors.New("the stats reader value is the admin token; the console's value must be its own")
	}
	if isCaller != nil && isCaller("Bearer "+v) {
		return errors.New("the stats reader value is the value of an MCP caller; the console's value must be its own")
	}
	return nil
}
