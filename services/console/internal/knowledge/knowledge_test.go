package knowledge_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/knowledge"
)

const value = "console-reader-0123456789abcdef0123456789abcdef"

func tokenFile(t *testing.T, v string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(v+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type fakeKB struct {
	mu    sync.Mutex
	auths []string
	paths []string
	code  int
	body  string
}

func (f *fakeKB) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.auths = append(f.auths, r.Header.Get("Authorization"))
	f.paths = append(f.paths, r.Method+" "+r.URL.RequestURI())
	code, body := f.code, f.body
	f.mu.Unlock()
	if code == 0 {
		code = 200
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write([]byte(body))
}

const goodBody = `{"collections":[
 {"name":"runbooks","documents":3,"chunks":41,"lastIngest":"2026-12-01T10:00:00Z"},
 {"name":"policies","documents":1,"chunks":7,"lastIngest":""}],
 "graph":{"enabled":true,"collections":[{"name":"runbooks","entities":12,"relations":9,"schema":true,"jobs":{"pending":1,"done":5,"failed":0},
   "entityTypes":[{"name":"service","count":8},{"name":"other","count":4}],"relationTypes":[{"name":"depends_on","count":9}]}]}}`

func newClient(t *testing.T, f *fakeKB) *knowledge.KB {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return &knowledge.KB{URL: srv.URL, TokenFile: tokenFile(t, value), Timeout: 2 * time.Second}
}

func TestReadSendsTheConsoleValueToTheStatsRouteOnly(t *testing.T) {
	f := &fakeKB{body: goodBody}
	c := newClient(t, f)
	o, err := c.Knowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(f.paths) != 1 || f.paths[0] != "GET /v1/stats" {
		t.Fatalf("requests: %v", f.paths)
	}
	if f.auths[0] != "Bearer "+value {
		t.Fatalf("the header is not the console's value")
	}
	if !o.Configured || len(o.Collections) != 2 || o.Collections[0].Name != "runbooks" || o.Collections[0].Chunks != 41 || o.Collections[1].LastIngest != "" {
		t.Fatalf("collections: %+v", o)
	}
	if !o.Graph.Enabled || len(o.Graph.Collections) != 1 || o.Graph.Collections[0].Entities != 12 || o.Graph.Collections[0].EntityTypes[0].Name != "service" {
		t.Fatalf("graph: %+v", o.Graph)
	}
}

func TestValueIsReadAgainOnEveryCall(t *testing.T) {
	f := &fakeKB{body: goodBody}
	c := newClient(t, f)
	_, _ = c.Knowledge(context.Background())
	if err := os.WriteFile(c.TokenFile, []byte("rotated-0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = c.Knowledge(context.Background())
	if f.auths[1] != "Bearer rotated-0123456789abcdef0123456789abcdef" {
		t.Fatalf("second call used %q", f.auths[1])
	}
}

// A knowledge base that sends more than the contract (a field with text) must not get that text to the browser: only the listed fields are copied.
func TestOnlyTheListedFieldsPassThrough(t *testing.T) {
	f := &fakeKB{body: `{"collections":[{"name":"runbooks","documents":1,"chunks":2,"lastIngest":"2026-12-01T10:00:00Z",
	  "text":"SECRET DOCUMENT TEXT","title":"SECRET TITLE","sample":["SECRET CHUNK"]}],
	  "results":[{"text":"SECRET HIT"}],
	  "graph":{"enabled":true,"collections":[{"name":"runbooks","entities":1,"relations":0,"schema":true,"jobs":{"pending":0,"done":0,"failed":0},
	  "entityTypes":[{"name":"service","count":1,"example":"SECRET ENTITY"}],"relationTypes":[],"names":["SECRET NAME"]}]}}`}
	o, err := newClient(t, f).Knowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(o)
	if strings.Contains(string(raw), "SECRET") {
		t.Fatalf("content passed through: %s", raw)
	}
}

func TestValuesAreCheckedNotTrusted(t *testing.T) {
	long := strings.Repeat("a", 200)
	f := &fakeKB{body: `{"collections":[
	  {"name":"ok","documents":-5,"chunks":3,"lastIngest":"not a time"},
	  {"name":"has space and <b>markup</b>","documents":1,"chunks":1,"lastIngest":"2026-12-01T10:00:00Z"},
	  {"name":"` + long + `","documents":1,"chunks":1,"lastIngest":""}],
	  "graph":{"enabled":true,"collections":[{"name":"ok","entities":1,"relations":1,"schema":true,"jobs":{"pending":0,"done":0,"failed":0},
	  "entityTypes":[{"name":"Not A Label With Spaces","count":1},{"name":"fine_type","count":-3}],"relationTypes":[]}]}}`}
	o, err := newClient(t, f).Knowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Collections) != 1 || o.Collections[0].Name != "ok" || o.Collections[0].Documents != 0 || o.Collections[0].LastIngest != "" {
		t.Fatalf("a bad name is dropped, a bad number is 0, a bad time is empty: %+v", o.Collections)
	}
	et := o.Graph.Collections[0].EntityTypes
	if len(et) != 1 || et[0].Name != "fine_type" || et[0].Count != 0 {
		t.Fatalf("entity types: %+v", et)
	}
}

// Without a declared graph schema the labels are what a model chose, possibly a person's name: the console shows totals only, whatever it is sent.
func TestLabelsWithoutASchemaAreDropped(t *testing.T) {
	f := &fakeKB{body: `{"collections":[],"graph":{"enabled":true,"collections":[{"name":"kg","entities":3,"relations":2,"schema":false,"jobs":{"pending":0,"done":0,"failed":0},
	  "entityTypes":[{"name":"john_smith","count":2}],"relationTypes":[{"name":"alice_meets_bob","count":1}]}]}}`}
	o, err := newClient(t, f).Knowledge(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	g := o.Graph.Collections[0]
	if g.Schema || g.Entities != 3 || g.Relations != 2 || len(g.EntityTypes) != 0 || len(g.RelationTypes) != 0 {
		t.Fatalf("%+v", g)
	}
	raw, _ := json.Marshal(o)
	if strings.Contains(string(raw), "john_smith") || strings.Contains(string(raw), "alice_meets_bob") {
		t.Fatalf("a label passed without a schema: %s", raw)
	}
}

func TestTooManyCollectionsAreCut(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{"collections":[`)
	for i := 0; i < knowledge.MaxCollections+50; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`{"name":"c` + strings.Repeat("x", 3) + string(rune('a'+i%26)) + string(rune('a'+(i/26)%26)) + string(rune('a'+(i/676)%26)) + `","documents":1,"chunks":1,"lastIngest":""}`)
	}
	b.WriteString(`],"graph":{"enabled":false,"collections":[]}}`)
	o, err := newClient(t, &fakeKB{body: b.String()}).Knowledge(context.Background())
	if err != nil || len(o.Collections) != knowledge.MaxCollections || !o.Truncated {
		t.Fatalf("%d collections, truncated=%v, err=%v", len(o.Collections), o.Truncated, err)
	}
}

func TestErrorsAreClassifiedAndHoldNoUpstreamText(t *testing.T) {
	cases := map[string]struct {
		code int
		body string
		want error
	}{
		"refused value":   {401, `{"error":"missing or invalid bearer token SECRET-UPSTREAM"}`, knowledge.ErrRefused},
		"forbidden":       {403, `{"error":"x"}`, knowledge.ErrRefused},
		"not found":       {404, `page not found`, knowledge.ErrNoRoute},
		"server error":    {500, `{"error":"SECRET-UPSTREAM"}`, knowledge.ErrUnavailable},
		"bad gateway":     {502, ``, knowledge.ErrUnavailable},
		"not json":        {200, `<html>SECRET-UPSTREAM</html>`, knowledge.ErrUnavailable},
		"truncated json":  {200, `{"collections":[`, knowledge.ErrUnavailable},
		"wrong json type": {200, `{"collections":"SECRET-UPSTREAM"}`, knowledge.ErrUnavailable},
	}
	for name, c := range cases {
		_, err := newClient(t, &fakeKB{code: c.code, body: c.body}).Knowledge(context.Background())
		if !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET-UPSTREAM") {
			t.Errorf("%s: the error holds upstream text: %v", name, err)
		}
	}
}

func TestUnreachableAndMissingValueFile(t *testing.T) {
	c := &knowledge.KB{URL: "http://127.0.0.1:1", TokenFile: tokenFile(t, value), Timeout: time.Second}
	if _, err := c.Knowledge(context.Background()); !errors.Is(err, knowledge.ErrUnavailable) {
		t.Errorf("unreachable: %v", err)
	}
	f := &fakeKB{body: goodBody}
	c = newClient(t, f)
	c.TokenFile = filepath.Join(t.TempDir(), "none")
	_, err := c.Knowledge(context.Background())
	if !errors.Is(err, knowledge.ErrNoValue) {
		t.Errorf("missing file: %v", err)
	}
	if len(f.paths) != 0 {
		t.Errorf("no request may go out without a value: %v", f.paths)
	}
}

func TestTheAnswerIsCappedInSize(t *testing.T) {
	f := &fakeKB{body: `{"collections":[],"pad":"` + strings.Repeat("x", 3<<20) + `"}`}
	if _, err := newClient(t, f).Knowledge(context.Background()); !errors.Is(err, knowledge.ErrUnavailable) {
		t.Fatalf("an answer over the cap must be refused: %v", err)
	}
}
