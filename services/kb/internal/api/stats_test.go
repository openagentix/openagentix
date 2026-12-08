package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	statsToken = "reader-0123456789abcdef0123456789abcdef"
	adminTok   = "admin-0123456789abcdef0123456789abcdef"
)

func statsHandler(t *testing.T, content string) (http.Handler, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	h, svc := newHandler(Config{AdminToken: adminTok, StatsReaderFile: path})
	if rec := do(h, "PUT", "/v1/collections/runbooks/documents/d1", adminTok, `{"title":"Private title","source_uri":"https://wiki/private","text":"Secret sentence about restarts."}`); rec.Code != 200 {
		t.Fatalf("seed: %d %s", rec.Code, rec.Body)
	}
	_ = svc
	return h, path
}

func TestStatsAnswersOnlyTheReaderValue(t *testing.T) {
	h, _ := statsHandler(t, statsToken+"\n")
	rec := do(h, "GET", "/v1/stats", statsToken, "")
	if rec.Code != 200 {
		t.Fatalf("reader: %d %s", rec.Code, rec.Body)
	}
	var got struct {
		Collections []struct {
			Name      string `json:"name"`
			Documents int    `json:"documents"`
			Chunks    int    `json:"chunks"`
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
	// the admin token is not the console's identity: it is refused here
	for name, tok := range map[string]string{"admin token": adminTok, "no token": "", "wrong token": "reader-" + strings.Repeat("0", 32), "a prefix": statsToken[:20]} {
		if rec := do(h, "GET", "/v1/stats", tok, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: code %d, want 401", name, rec.Code)
		}
	}
}

func TestReaderValueReachesNothingElse(t *testing.T) {
	h, _ := statsHandler(t, statsToken)
	for _, tc := range [][2]string{
		{"GET", "/v1/collections"},
		{"PUT", "/v1/collections/runbooks/documents/d2"},
		{"DELETE", "/v1/collections/runbooks/documents/d1"},
		{"GET", "/v1/graph/stats"},
	} {
		if rec := do(h, tc[0], tc[1], statsToken, goodBody); rec.Code != http.StatusUnauthorized && rec.Code != http.StatusNotFound {
			t.Errorf("%v with the reader value: code %d, want 401 (or 404 when the graph is off)", tc, rec.Code)
		}
	}
	// and nothing was written
	if rec := do(h, "GET", "/v1/collections", adminTok, ""); !strings.Contains(rec.Body.String(), `"documents":1`) {
		t.Fatalf("collections changed: %s", rec.Body)
	}
}

func TestStatsRouteOnlyReads(t *testing.T) {
	h, _ := statsHandler(t, statsToken)
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		if rec := do(h, m, "/v1/stats", statsToken, "{}"); rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
			t.Errorf("%s: code %d", m, rec.Code)
		}
	}
}

func TestStatsRouteRefusesWhenTheValueFileIsBad(t *testing.T) {
	for name, content := range map[string]string{"empty": "", "short": "tooshort", "spaces": "   \n"} {
		h, _ := statsHandler(t, content)
		for _, tok := range []string{"", content, strings.TrimSpace(content), "tooshort"} {
			if rec := do(h, "GET", "/v1/stats", tok, ""); rec.Code != http.StatusUnauthorized {
				t.Errorf("%s file, token %q: code %d, want 401", name, tok, rec.Code)
			}
		}
	}
	h, path := statsHandler(t, statsToken)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if rec := do(h, "GET", "/v1/stats", statsToken, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("missing file: code %d, want 401", rec.Code)
	}
}

func TestStatsRotationNeedsNoRestart(t *testing.T) {
	h, path := statsHandler(t, statsToken)
	next := "next-0123456789abcdef0123456789abcdef"
	if err := os.WriteFile(path, []byte(next), 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := do(h, "GET", "/v1/stats", statsToken, ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("old value after rotation: %d", rec.Code)
	}
	if rec := do(h, "GET", "/v1/stats", next, ""); rec.Code != 200 {
		t.Errorf("new value after rotation: %d", rec.Code)
	}
}

func TestStatsRouteIsAbsentWhenNotConfigured(t *testing.T) {
	h, _ := newHandler(Config{AdminToken: adminTok})
	if rec := do(h, "GET", "/v1/stats", adminTok, ""); rec.Code != http.StatusNotFound {
		t.Fatalf("code %d, want 404", rec.Code)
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
	cases := map[string]struct {
		path    string
		admin   string
		isCall  func(string) bool
		wantMsg string
	}{
		"missing":     {filepath.Join(dir, "none"), adminTok, never, "cannot be read"},
		"short":       {write("short", "abc"), adminTok, never, "at least"},
		"is admin":    {write("adm", adminTok), adminTok, never, "admin token"},
		"is a caller": {write("cal", statsToken), adminTok, func(h string) bool { return h == "Bearer "+statsToken }, "caller"},
	}
	for name, c := range cases {
		err := CheckStatsReaderFile(c.path, c.admin, c.isCall)
		if err == nil || !strings.Contains(err.Error(), c.wantMsg) {
			t.Errorf("%s: %v, want a message with %q", name, err, c.wantMsg)
		}
		if err != nil && (strings.Contains(err.Error(), statsToken) || strings.Contains(err.Error(), adminTok)) {
			t.Errorf("%s: the error repeats a value: %v", name, err)
		}
	}
}
