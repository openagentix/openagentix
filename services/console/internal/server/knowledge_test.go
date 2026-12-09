package server_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/knowledge"
	"github.com/openagentix/openagentix/services/console/internal/server"
)

type fakeKnowledge struct {
	o   knowledge.Overview
	err error
}

func (f fakeKnowledge) Knowledge(context.Context) (knowledge.Overview, error) { return f.o, f.err }

func withKnowledge(k knowledge.Source) func(*rigOpt) {
	return func(o *rigOpt) {
		prev := o.mod
		o.mod = func(so *server.Options) {
			if prev != nil {
				prev(so)
			}
			so.Knowledge = k
		}
	}
}

var sample = knowledge.Overview{Configured: true, Collections: []knowledge.Collection{{Name: "runbooks", Documents: 3, Chunks: 41, LastIngest: "2026-12-01T10:00:00Z"}},
	Graph: knowledge.Graph{Enabled: true, Collections: []knowledge.GraphCollection{{Name: "runbooks", Entities: 12, Relations: 9, EntityTypes: []knowledge.TypeCount{{Name: "service", Count: 8}}}}}}

func TestKnowledgeRouteReadsForAnyRoleAndOnlyReads(t *testing.T) {
	for _, viewer := range []bool{false, true} {
		r := newRig(t, withKnowledge(fakeKnowledge{o: sample}), func(o *rigOpt) { o.viewer = viewer })
		resp, b := r.do(t, "GET", "/api/v1/knowledge", nil)
		if resp.StatusCode != 200 || !strings.Contains(string(b), `"name":"runbooks"`) || !strings.Contains(string(b), `"chunks":41`) || !strings.Contains(string(b), `"entities":12`) {
			t.Fatalf("viewer=%v: %d %s", viewer, resp.StatusCode, b)
		}
		if resp, _ = r.do(t, "GET", "/api/v1/knowledge", nil, "Authorization", ""); resp.StatusCode != 401 {
			t.Errorf("without a token: %d", resp.StatusCode)
		}
		for _, m := range []string{"POST", "PUT", "DELETE"} {
			if resp, _ = r.do(t, m, "/api/v1/knowledge", "{}"); resp.StatusCode == 200 || resp.StatusCode == 201 || resp.StatusCode == 204 {
				t.Errorf("%s accepted: %d", m, resp.StatusCode)
			}
		}
	}
}

func TestKnowledgeNotConfiguredIsAnEmptyAnswerNotAnError(t *testing.T) {
	r := newRig(t)
	resp, b := r.do(t, "GET", "/api/v1/knowledge", nil)
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"configured":false`) || !strings.Contains(string(b), `"collections":[]`) {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestKnowledgeErrorsAreClassifiedAndKeepUpstreamTextOut(t *testing.T) {
	cases := map[string]struct {
		err  error
		code int
		word string
	}{
		"refused":     {fmt.Errorf("%w: SECRET-UPSTREAM", knowledge.ErrRefused), 502, "knowledge_refused"},
		"no route":    {fmt.Errorf("%w: SECRET-UPSTREAM", knowledge.ErrNoRoute), 502, "knowledge_no_route"},
		"no value":    {knowledge.ErrNoValue, 503, "knowledge_not_ready"},
		"unavailable": {fmt.Errorf("%w: SECRET-UPSTREAM", knowledge.ErrUnavailable), 503, "knowledge_unavailable"},
		"other":       {errors.New("dial tcp 10.0.0.1: SECRET-DIAL"), 503, "knowledge_unavailable"},
	}
	for name, c := range cases {
		r := newRig(t, withKnowledge(fakeKnowledge{err: c.err}))
		resp, b := r.do(t, "GET", "/api/v1/knowledge", nil)
		if resp.StatusCode != c.code || !strings.Contains(string(b), c.word) || strings.Contains(string(b), "SECRET") || !strings.Contains(string(b), "Request id:") {
			t.Errorf("%s: %d %s", name, resp.StatusCode, b)
		}
		if strings.Contains(c.err.Error(), "SECRET") && !strings.Contains(r.logs.String(), "SECRET") {
			t.Errorf("%s: the detail is not in the log", name)
		}
	}
}

func TestKnowledgeIsMarkedAsDemoInDemoMode(t *testing.T) {
	r := newRig(t, withKnowledge(fakeKnowledge{o: sample}), func(o *rigOpt) {
		prev := o.mod
		o.mod = func(so *server.Options) {
			if prev != nil {
				prev(so)
			}
			so.Demo = true
		}
	})
	if _, b := r.do(t, "GET", "/api/v1/knowledge", nil); !strings.Contains(string(b), `"demo":true`) {
		t.Fatalf("%s", b)
	}
	r = newRig(t, withKnowledge(fakeKnowledge{o: sample}))
	if _, b := r.do(t, "GET", "/api/v1/knowledge", nil); !strings.Contains(string(b), `"demo":false`) {
		t.Fatalf("%s", b)
	}
}

// The whole path with the real client: a knowledge base that sends content with its counts must not get it to the browser, and the browser's own
// headers and query do not reach the knowledge base.
func TestKnowledgeNothingButMetadataReachesTheBrowser(t *testing.T) {
	var gotPath, gotAuth, gotCookie string
	kb := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth, gotCookie = r.URL.RequestURI(), r.Header.Get("Authorization"), r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"collections":[{"name":"runbooks","documents":1,"chunks":2,"lastIngest":"2026-12-01T10:00:00Z","text":"SECRET DOCUMENT TEXT","title":"SECRET TITLE"}],
		  "results":[{"text":"SECRET HIT"}],"graph":{"enabled":false,"collections":[{"name":"x","entities":1,"names":["SECRET NAME"]}]}}`))
	}))
	defer kb.Close()
	tf := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tf, []byte("console-reader-0123456789abcdef0123456789abcdef"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := newRig(t, withKnowledge(&knowledge.KB{URL: kb.URL, TokenFile: tf, Timeout: 2 * time.Second}))
	resp, b := r.do(t, "GET", "/api/v1/knowledge?q=SECRET-QUERY", nil, "Cookie", "session=SECRET-COOKIE")
	if resp.StatusCode != 200 || strings.Contains(string(b), "SECRET") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if gotPath != "/v1/stats" || gotCookie != "" || strings.Contains(gotAuth, token) || gotAuth != "Bearer console-reader-0123456789abcdef0123456789abcdef" {
		t.Fatalf("what the knowledge base saw: path %q, cookie %q, auth set %v", gotPath, gotCookie, gotAuth != "")
	}
	if strings.Contains(r.logs.String(), "console-reader-") || strings.Contains(r.audit.String(), "console-reader-") {
		t.Fatal("the console's value is in a log")
	}
}
