package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/kb/internal/chunk"
	"github.com/openagentix/openagentix/services/kb/internal/embed"
	"github.com/openagentix/openagentix/services/kb/internal/kb"
	"github.com/openagentix/openagentix/services/kb/internal/store/memory"
)

const (
	statsToken = "reader-0123456789abcdef0123456789abcdef"
	adminTok   = "admin-0123456789abcdef0123456789abcdef"
)

// statsRig is the stats handler (its own listener in the service), the admin handler over the same store, and the value file.
type statsRig struct {
	stats, admin http.Handler
	path         string
	logs         *bytes.Buffer
	now          *time.Time
}

func newStatsRig(t *testing.T, content string) *statsRig {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if content != "\x00absent" {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	logs := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(io.MultiWriter(logs, io.Discard), nil))
	svc := &kb.Service{Store: memory.New(0), Embedder: embed.None{}, Chunk: chunk.Options{MaxChars: 200}, Log: log}
	now := time.Unix(1_000_000, 0)
	cfg := Config{AdminToken: adminTok, StatsReaderFile: path, Now: func() time.Time { return now }}
	r := &statsRig{stats: NewStats(svc, cfg, log), admin: New(svc, cfg, log), path: path, logs: logs, now: &now}
	if rec := do(r.admin, "PUT", "/v1/collections/runbooks/documents/d1", adminTok, `{"title":"Private title","source_uri":"https://wiki/private","text":"Secret sentence about restarts."}`); rec.Code != 200 {
		t.Fatalf("seed: %d %s", rec.Code, rec.Body)
	}
	return r
}

func TestStatsAnswersOnlyTheReaderValue(t *testing.T) {
	r := newStatsRig(t, statsToken+"\n")
	rec := do(r.stats, "GET", "/v1/stats", statsToken, "")
	if rec.Code != 200 {
		t.Fatalf("reader: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Collections []struct {
			Name      string `json:"name"`
			Documents int    `json:"documents"`
		} `json:"collections"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Collections) != 1 || got.Collections[0].Name != "runbooks" || got.Collections[0].Documents != 1 {
		t.Fatalf("body: %s (%v)", rec.Body, err)
	}
	for _, leak := range []string{"Secret sentence", "Private title", "wiki"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Fatalf("the answer carries %q: %s", leak, rec.Body)
		}
	}
	for name, tok := range map[string]string{"admin token": adminTok, "no token": "", "wrong token": "reader-" + strings.Repeat("0", 32), "a prefix": statsToken[:20], "a tool group's value": "canary-main-4242424242424242424242424242"} {
		if rec := do(r.stats, "GET", "/v1/stats", tok, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: code %d, want 401", name, rec.Code)
		}
	}
}

// The stats handler is its own listener: it has no other route, so the console's port reaches nothing else.
func TestStatsHandlerHasNoOtherRoute(t *testing.T) {
	r := newStatsRig(t, statsToken)
	for _, p := range []string{"/", "/mcp", "/v1/collections", "/v1/collections/runbooks/documents/d1", "/v1/graph/stats", "/healthz", "/metrics", "/v1/stats/x"} {
		for _, tok := range []string{statsToken, adminTok, ""} {
			if rec := do(r.stats, "GET", p, tok, ""); rec.Code != http.StatusNotFound {
				t.Errorf("GET %s: code %d, want 404", p, rec.Code)
			}
		}
	}
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		if rec := do(r.stats, m, "/v1/stats", statsToken, "{}"); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("%s: code %d, want 405", m, rec.Code)
		}
	}
	if rec := do(r.stats, "PUT", "/v1/collections/runbooks/documents/d2", statsToken, goodBody); rec.Code == 200 {
		t.Fatal("a write went through the stats handler")
	}
}

// The main API does not serve the route any more: port 8080 is the tool servers' and the operator's.
func TestAdminHandlerNoLongerServesStats(t *testing.T) {
	r := newStatsRig(t, statsToken)
	for _, tok := range []string{statsToken, adminTok} {
		if rec := do(r.admin, "GET", "/v1/stats", tok, ""); rec.Code == 200 {
			t.Fatalf("the admin handler served /v1/stats to %q", tok[:5])
		}
	}
}

func TestReaderValueReachesNothingElse(t *testing.T) {
	r := newStatsRig(t, statsToken)
	for _, tc := range [][2]string{
		{"GET", "/v1/collections"},
		{"PUT", "/v1/collections/runbooks/documents/d2"},
		{"DELETE", "/v1/collections/runbooks/documents/d1"},
	} {
		if rec := do(r.admin, tc[0], tc[1], statsToken, goodBody); rec.Code != http.StatusUnauthorized {
			t.Errorf("%v with the reader value: code %d, want 401", tc, rec.Code)
		}
	}
	if rec := do(r.admin, "GET", "/v1/collections", adminTok, ""); !strings.Contains(rec.Body.String(), `"documents":1`) {
		t.Fatalf("collections changed: %s", rec.Body)
	}
}

func TestStatsRefusesWhenTheValueFileIsBadOrAbsent(t *testing.T) {
	for name, content := range map[string]string{"empty": "", "short": "tooshort", "spaces": "   \n", "absent": "\x00absent"} {
		r := newStatsRig(t, content)
		for _, tok := range []string{"", content, strings.TrimSpace(content), "tooshort", statsToken} {
			if rec := do(r.stats, "GET", "/v1/stats", tok, ""); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s file, token %q: code %d, want 401", name, tok, rec.Code)
			}
		}
	}
}

// A bad file is a warning, at most once a minute, whoever asks and however often.
func TestUnusableFileWarnsAtMostOncePerMinute(t *testing.T) {
	r := newStatsRig(t, "\x00absent")
	for i := 0; i < 50; i++ {
		do(r.stats, "GET", "/v1/stats", "", "")
	}
	if n := strings.Count(r.logs.String(), "not usable"); n != 1 {
		t.Fatalf("%d warnings for 50 requests in one instant, want 1", n)
	}
	*r.now = r.now.Add(30 * time.Second)
	do(r.stats, "GET", "/v1/stats", "", "")
	if n := strings.Count(r.logs.String(), "not usable"); n != 1 {
		t.Fatalf("%d warnings after 30 s, want 1", n)
	}
	*r.now = r.now.Add(31 * time.Second)
	do(r.stats, "GET", "/v1/stats", "", "")
	if n := strings.Count(r.logs.String(), "not usable"); n != 2 {
		t.Fatalf("%d warnings after 61 s, want 2", n)
	}
	if strings.Contains(r.logs.String(), statsToken) {
		t.Fatal("a value is in the log")
	}
}

func TestStatsRotationNeedsNoRestartAndAFileThatAppearsLaterWorks(t *testing.T) {
	r := newStatsRig(t, statsToken)
	next := "next-0123456789abcdef0123456789abcdef"
	if err := os.WriteFile(r.path, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := do(r.stats, "GET", "/v1/stats", statsToken, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("old value after rotation: %d", rec.Code)
	}
	if rec := do(r.stats, "GET", "/v1/stats", next, ""); rec.Code != 200 {
		t.Errorf("new value after rotation: %d", rec.Code)
	}
	late := newStatsRig(t, "\x00absent")
	if rec := do(late.stats, "GET", "/v1/stats", statsToken, ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("before the file exists: %d", rec.Code)
	}
	if err := os.WriteFile(late.path, []byte(statsToken), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := do(late.stats, "GET", "/v1/stats", statsToken, ""); rec.Code != 200 {
		t.Fatalf("after the file exists: %d", rec.Code)
	}
}

func TestCheckStatsReaderFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, v string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	never := func(string) bool { return false }
	if err := CheckStatsReaderFile(write("ok", statsToken), adminTok, never); err != nil {
		t.Fatalf("a good file: %v", err)
	}
	// a missing or empty file is a warning, not a stop: the route refuses everyone until the Secret is there
	for name, p := range map[string]string{"missing": filepath.Join(dir, "none"), "empty": write("empty", "\n")} {
		if err := CheckStatsReaderFile(p, adminTok, never); err == nil || !IsStatsFileUnusable(err) {
			t.Errorf("%s: %v, want an unusable-file warning", name, err)
		}
	}
	cases := map[string]struct {
		path    string
		isCall  func(string) bool
		wantMsg string
	}{
		"short":       {write("short", "abc"), never, "at least"},
		"is admin":    {write("adm", adminTok), never, "admin token"},
		"is a caller": {write("cal", statsToken), func(h string) bool { return h == "Bearer "+statsToken }, "caller"},
	}
	for name, c := range cases {
		err := CheckStatsReaderFile(c.path, adminTok, c.isCall)
		if err == nil || !strings.Contains(err.Error(), c.wantMsg) || IsStatsFileUnusable(err) {
			t.Errorf("%s: %v, want a fatal message with %q", name, err, c.wantMsg)
		}
		if err != nil && (strings.Contains(err.Error(), statsToken) || strings.Contains(err.Error(), adminTok)) {
			t.Errorf("%s: the error repeats a value: %v", name, err)
		}
	}
}
