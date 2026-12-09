package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/builtin"
	"github.com/openagentix/openagentix/services/console/internal/playground"
	"github.com/openagentix/openagentix/services/console/internal/server"
)

// The streamed route (ADR 0007 Amendment 3). These tests run the real playground.Gate against a fake gate that streams.

func fixtureSSE(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "playground", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func goldenEvents(t testing.TB, name string) []string {
	t.Helper()
	return strings.Split(strings.TrimSpace(fixtureSSE(t, name)), "\n")
}

const plainJSON = `{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t1","contextId":"ctx-json","status":{"state":"TASK_STATE_COMPLETED"},
 "artifacts":[{"artifactId":"a","parts":[{"text":"Answer by SendMessage."}]}]}}}`

// fakeGate is the A2A gate for these tests. stream answers SendStreamingMessage, send answers SendMessage.
type fakeGate struct {
	mu      sync.Mutex
	methods []string
	stream  http.HandlerFunc
	send    http.HandlerFunc
	ts      *httptest.Server
	ended   atomic.Int32 // stream handlers whose request ended (the console closed the upstream connection)
}

func newFakeGate(t testing.TB, stream http.HandlerFunc) *fakeGate {
	g := &fakeGate{stream: stream}
	g.send = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(plainJSON))
	}
	g.ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m struct {
			Method string `json:"method"`
		}
		_ = json.Unmarshal(b, &m)
		g.mu.Lock()
		g.methods = append(g.methods, m.Method)
		g.mu.Unlock()
		if m.Method == "SendStreamingMessage" {
			defer g.ended.Add(1)
			g.stream(w, r)
			return
		}
		g.send(w, r)
	}))
	t.Cleanup(g.ts.Close)
	return g
}

func (g *fakeGate) seen() string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return strings.Join(g.methods, ",")
}

// frames splits an SSE text into its frames (each ends with the blank line).
func frames(s string) []string {
	var out []string
	for _, f := range strings.SplitAfter(s, "\n\n") {
		if strings.TrimSpace(f) != "" {
			out = append(out, f)
		}
	}
	return out
}

// slowSSE streams the frames with a pause between them, and stops when the console goes.
func slowSSE(body string, pause time.Duration) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		for _, f := range frames(body) {
			if _, err := io.WriteString(w, f); err != nil {
				return
			}
			w.(http.Flusher).Flush()
			select {
			case <-time.After(pause):
			case <-r.Context().Done():
				return
			}
		}
	}
}

// hangAfter streams the frames, then waits for the console to go.
func hangAfter(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		for _, f := range frames(body) {
			_, _ = io.WriteString(w, f)
		}
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
}

// syncBuf is a log buffer that the server and the test can use at once.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

type streamRig struct {
	*rig
	gate    *fakeGate
	aud, lg *syncBuf
}

func newStreamRig(t *testing.T, g *fakeGate, mod ...func(*server.Options)) *streamRig {
	t.Helper()
	tok := filepath.Join(t.TempDir(), "a2a-token")
	if err := os.WriteFile(tok, []byte("gate-token-CANARY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gate := &playground.Gate{URL: g.ts.URL, TokenFile: tok, Timeout: 30 * time.Second}
	aud, lg := &syncBuf{}, &syncBuf{}
	r := newRig(t, func(o *rigOpt) {
		o.fake = true
		o.mod = func(so *server.Options) {
			so.Audit, so.Log = builtin.LogAudit{Log: slog.New(slog.NewJSONHandler(aud, nil))}, slog.New(slog.NewJSONHandler(lg, nil))
			so.Playground, so.PlaygroundStream, so.PlaygroundTimeout = gate, true, 30*time.Second
			for _, m := range mod {
				m(so)
			}
		}
	})
	return &streamRig{rig: r, gate: g, aud: aud, lg: lg}
}

type sseEvent struct{ Name, Data string }

// post sends the message with Accept: text/event-stream and returns the open response.
func (r *streamRig) post(t *testing.T, ctx context.Context, msg string, hdr ...string) *http.Response {
	t.Helper()
	b, _ := json.Marshal(map[string]any{"message": msg})
	req, _ := http.NewRequestWithContext(ctx, "POST", r.ts.URL+msgPath, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
		} else if hdr[i+1] == "" {
			req.Header.Del(hdr[i])
		} else {
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

// readAll reads the whole stream and returns its events and its raw text. A comment line is in raw only.
func readAll(t *testing.T, body io.Reader) (evs []sseEvent, raw string) {
	t.Helper()
	b, err := io.ReadAll(body)
	if err != nil {
		t.Logf("read: %v", err)
	}
	raw = string(b)
	return parseSSE(t, raw), raw
}

// parseSSE is strict: a line is `event: kind`, `data: json`, blank or a comment. Anything else fails the test, so injected frames show up.
func parseSSE(t *testing.T, raw string) []sseEvent {
	t.Helper()
	var evs []sseEvent
	var cur sseEvent
	sc := bufio.NewScanner(strings.NewReader(raw))
	sc.Buffer(make([]byte, 0, 1<<20), 4<<20)
	for sc.Scan() {
		l := sc.Text()
		switch {
		case l == "":
			if cur.Name != "" || cur.Data != "" {
				evs = append(evs, cur)
				cur = sseEvent{}
			}
		case strings.HasPrefix(l, ":"):
		case strings.HasPrefix(l, "event: "):
			if cur.Name != "" {
				t.Fatalf("two event lines in one frame: %q", l)
			}
			cur.Name = strings.TrimPrefix(l, "event: ")
		case strings.HasPrefix(l, "data: "):
			if cur.Data != "" {
				t.Fatalf("two data lines in one frame: %q", l[:min(len(l), 80)])
			}
			cur.Data = strings.TrimPrefix(l, "data: ")
			if !json.Valid([]byte(cur.Data)) {
				t.Fatalf("data is not one line of JSON: %q", cur.Data[:min(len(cur.Data), 80)])
			}
		default:
			t.Fatalf("a line that is not SSE: %q", l[:min(len(l), 80)])
		}
	}
	if cur.Name != "" || cur.Data != "" {
		t.Fatalf("a frame without its blank line: %+v", cur)
	}
	return evs
}

func names(evs []sseEvent) string {
	var n []string
	for _, e := range evs {
		n = append(n, e.Name)
	}
	return strings.Join(n, ",")
}

// auditLines waits for the audit lines (written when the handler returns) and returns those of the message route.
func (r *streamRig) auditOutcome(t *testing.T) map[string]any {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		for _, l := range strings.Split(strings.TrimSpace(r.aud.String()), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(l), &m) == nil && m["action"] == "message" {
				return m
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no audit line: %q", r.aud.String())
	return nil
}

func waitFor(t *testing.T, what string, d time.Duration, f func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestStreamHappyPathGolden(t *testing.T) {
	g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-tools.sse"), 3*time.Millisecond))
	r := newStreamRig(t, g, func(o *server.Options) { o.StreamHeartbeat = 10 * time.Millisecond })
	resp := r.post(t, context.Background(), "work the case")
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Fatalf("%s %v", resp.Status, resp.Header)
	}
	evs, raw := readAll(t, resp.Body)
	want := goldenEvents(t, "stream-tools.events")
	if len(evs) != len(want) {
		t.Fatalf("%d events, want %d\n%s", len(evs), len(want), names(evs))
	}
	for i, w := range want {
		kind, js, _ := strings.Cut(w, " ")
		if evs[i].Name != kind {
			t.Fatalf("event %d is %q, want %q", i, evs[i].Name, kind)
		}
		switch kind {
		case "started":
			var got map[string]string
			_ = json.Unmarshal([]byte(evs[i].Data), &got)
			if len(got["traceId"]) != 32 || got["contextId"] != "ctx-0001" {
				t.Fatalf("started = %s", evs[i].Data)
			}
		case "final":
			var got, exp map[string]any
			_ = json.Unmarshal([]byte(evs[i].Data), &got)
			_ = json.Unmarshal([]byte(js), &exp)
			for _, k := range []string{"state", "answer", "contextId", "tools", "tokens"} {
				a, _ := json.Marshal(got[k])
				b, _ := json.Marshal(exp[k])
				if string(a) != string(b) {
					t.Fatalf("final %s = %s, want %s", k, a, b)
				}
			}
			if got["agent"] != "researcher" || got["caller"] != "console" || !strings.HasPrefix(got["userId"].(string), "console:") {
				t.Fatalf("final = %s", evs[i].Data[:200])
			}
		default:
			if evs[i].Data != js {
				t.Fatalf("event %d: %s %s, want %s", i, kind, evs[i].Data, js)
			}
		}
	}
	if !strings.Contains(raw, ": hb\n\n") {
		t.Fatal("no heartbeat comment line in a slow stream")
	}
	if g.seen() != "SendStreamingMessage" {
		t.Fatalf("the gate saw %s", g.seen())
	}
	a := r.auditOutcome(t)
	if a["outcome"] != "completed" || a["status"] != float64(200) || a["duration_ms"] == nil {
		t.Fatalf("audit = %v", a)
	}
	if r.srv.OpenStreams() != 0 {
		t.Fatalf("open streams = %d", r.srv.OpenStreams())
	}
}

func TestStreamFinalIsTheJSONRouteBody(t *testing.T) {
	g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-no-tool.sse"), 0))
	g.send = func(w http.ResponseWriter, _ *http.Request) { t.Error("SendMessage was called") }
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	last := evs[len(evs)-1]
	var m map[string]any
	if last.Name != "final" || json.Unmarshal([]byte(last.Data), &m) != nil {
		t.Fatalf("events = %s", names(evs))
	}
	for _, k := range []string{"state", "answer", "tools", "durationMs", "agent", "caller", "userId", "traceId"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("final lacks %q: %s", k, last.Data)
		}
	}
	if _, ok := m["demo"]; ok {
		t.Fatal("demo is set outside the demo mode")
	}
}

func TestWithoutTheAcceptHeaderOrWithTheFeatureOffTheRouteIsToday(t *testing.T) {
	g := newFakeGate(t, func(http.ResponseWriter, *http.Request) { t.Error("a streamed call was made") })
	r := newStreamRig(t, g)
	for _, accept := range []string{"", "application/json", "*/*", "text/html"} {
		resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"}, "Accept", accept)
		if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || !strings.Contains(string(b), "Answer by SendMessage.") {
			t.Fatalf("Accept %q: %s %s", accept, resp.Status, b)
		}
	}
	if got := g.seen(); got != "SendMessage,SendMessage,SendMessage,SendMessage" {
		t.Fatalf("the gate saw %s", got)
	}
	// the feature off: the header changes nothing
	g2 := newFakeGate(t, func(http.ResponseWriter, *http.Request) { t.Error("a streamed call was made") })
	r2 := newStreamRig(t, g2, func(o *server.Options) { o.PlaygroundStream = false })
	resp, b := r2.do(t, "POST", msgPath, map[string]any{"message": "hi"}, "Accept", "text/event-stream")
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") || !strings.Contains(string(b), "Answer by SendMessage.") {
		t.Fatalf("feature off: %s %s", resp.Status, b)
	}
}

func TestFallbackClasses(t *testing.T) {
	refused := `data: {"jsonrpc":"2.0","id":1,"error":{"code":-32004,"message":"not supported"}}` + "\n\n"
	for _, c := range []struct {
		name string
		h    http.HandlerFunc
	}{
		{"the gate refuses the method (403)", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }},
		{"the answer is not an event stream", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(plainJSON))
		}},
		{"the runtime answers a JSON-RPC error first", slowSSE(refused, 0)},
		{"the stream ends with no byte", slowSSE("", 0)},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newFakeGate(t, c.h)
			r := newStreamRig(t, g)
			resp := r.post(t, context.Background(), "hi")
			evs, _ := readAll(t, resp.Body)
			resp.Body.Close()
			if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
				t.Fatalf("%s %v", resp.Status, resp.Header)
			}
			if names(evs) != "started,final" {
				t.Fatalf("events = %s, want started,final (the page has one code path)", names(evs))
			}
			if !strings.Contains(evs[1].Data, "Answer by SendMessage.") || !strings.Contains(evs[0].Data, `"contextId":"ctx-json"`) {
				t.Fatalf("%s | %s", evs[0].Data, evs[1].Data)
			}
			if g.seen() != "SendStreamingMessage,SendMessage" {
				t.Fatalf("the gate saw %s", g.seen())
			}
			if a := r.auditOutcome(t); a["outcome"] != "fallback" {
				t.Fatalf("audit = %v", a)
			}
		})
	}
}

func TestNoFallbackAfterAByteWasRead(t *testing.T) {
	g := newFakeGate(t, slowSSE(": hb\n\n", 0)) // a comment, then the end: the agent may already be working
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if names(evs) != "started,error" {
		t.Fatalf("events = %s", names(evs))
	}
	if g.seen() != "SendStreamingMessage" {
		t.Fatalf("the turn was sent again: %s", g.seen())
	}
	if a := r.auditOutcome(t); a["outcome"] != "failed" {
		t.Fatalf("audit = %v", a)
	}
}

func TestFallbackThatFailsIsAnErrorAsOnTheJSONRoute(t *testing.T) {
	g := newFakeGate(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
	g.send = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 || errCode(t, b) != "gate_forbidden" || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("%s %s", resp.Status, b)
	}
}

func TestErrorsBeforeTheStreamAreJSON(t *testing.T) {
	for _, c := range []struct {
		code int
		want string
	}{{401, "gate_rejected_token"}, {404, "agent_not_found"}, {429, "budget_or_rate_limit"}, {503, "gate_busy"}, {500, "agent_error"}} {
		g := newFakeGate(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.code) })
		r := newStreamRig(t, g)
		resp := r.post(t, context.Background(), "hi")
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		wantStatus := map[int]int{401: 502, 404: 404, 429: 429, 503: 503, 500: 502}[c.code]
		if resp.StatusCode != wantStatus || errCode(t, b) != c.want {
			t.Fatalf("gate %d: %s %s", c.code, resp.Status, b)
		}
		if g.seen() != "SendStreamingMessage" {
			t.Fatalf("gate %d: the gate saw %s", c.code, g.seen())
		}
	}
}

// the checks of the JSON route all come before the first byte of the stream
func TestRefusalsAreTheJSONRoutesOwn(t *testing.T) {
	g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-no-tool.sse"), 0))
	r := newStreamRig(t, g)
	cases := []struct {
		name   string
		hdr    []string
		msg    string
		status int
		code   string
	}{
		{"wrong token", []string{"Authorization", "Bearer nope"}, "hi", 401, "unauthenticated"},
		{"no token", []string{"Authorization", ""}, "hi", 401, "unauthenticated"},
		{"other origin", []string{"Origin", "https://evil.example"}, "hi", 403, "cross_origin"},
		{"other host", []string{"Host", "evil.example"}, "hi", 421, ""},
		{"empty message", nil, "  ", 400, "invalid"},
		{"too long", nil, strings.Repeat("x", playground.MaxMessageBytes+1), 413, "too_large"},
	}
	for _, c := range cases {
		resp := r.post(t, context.Background(), c.msg, c.hdr...)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != c.status || (c.code != "" && errCode(t, b) != c.code) || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") && c.code != "" {
			t.Fatalf("%s: %s %s", c.name, resp.Status, b)
		}
		// the same request without the Accept header gets the same status and code
		resp2, b2 := r.do(t, "POST", msgPath, map[string]any{"message": c.msg}, append([]string{"Accept", ""}, c.hdr...)...)
		if resp2.StatusCode != resp.StatusCode || (c.code != "" && errCode(t, b2) != c.code) {
			t.Fatalf("%s: the JSON route answers %s %s", c.name, resp2.Status, b2)
		}
	}
	if g.seen() != "" {
		t.Fatalf("the gate was called for a refused request: %s", g.seen())
	}
}

func TestViewerAndNotReadyAreRefusedBeforeTheStream(t *testing.T) {
	g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-no-tool.sse"), 0))
	tok := filepath.Join(t.TempDir(), "a2a-token")
	_ = os.WriteFile(tok, []byte("t\n"), 0o600)
	gate := &playground.Gate{URL: g.ts.URL, TokenFile: tok, Timeout: 5 * time.Second}
	rv := newRig(t, func(o *rigOpt) {
		o.fake, o.viewer = true, true
		o.mod = func(so *server.Options) { so.Playground, so.PlaygroundStream = gate, true }
	})
	req, _ := http.NewRequest("POST", rv.ts.URL+msgPath, strings.NewReader(`{"message":"hi"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 403 || errCode(t, b) != "forbidden" {
		t.Fatalf("viewer: %s %s", resp.Status, b)
	}
	// an agent that is not Ready (the fake cluster has one)
	r := newStreamRig(t, g)
	for _, name := range []string{"release-notes", "cve-triage", "nobody"} { // pending, refused, unknown
		req, _ := http.NewRequest("POST", r.ts.URL+"/api/v1/agents/"+name+"/messages", strings.NewReader(`{"message":"hi"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		resp, _ := http.DefaultClient.Do(req)
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		want := map[string]int{"release-notes": 409, "cve-triage": 409, "nobody": 404}[name]
		if resp.StatusCode != want || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("%s: %s %s", name, resp.Status, b)
		}
	}
	if g.seen() != "" {
		t.Fatalf("the gate was called: %s", g.seen())
	}
}

func TestTurnLimitHoldsOneSlotPerStreamedTurn(t *testing.T) {
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-no-tool.sse"))[0]))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundMaxTurns = 2 })
	ctx, cancel := context.WithCancel(context.Background())
	var resps []*http.Response
	for i := 0; i < 2; i++ {
		resp := r.post(t, ctx, "hold")
		resps = append(resps, resp)
	}
	waitFor(t, "two open streams", 3*time.Second, func() bool { return r.srv.OpenStreams() == 2 })
	resp := r.post(t, context.Background(), "one too many")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 429 || errCode(t, b) != "busy" || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("%s %s", resp.Status, b)
	}
	// a JSON turn is refused the same way: one pool for both
	resp3, b3 := r.do(t, "POST", msgPath, map[string]any{"message": "json"})
	if resp3.StatusCode != 429 {
		t.Fatalf("JSON turn: %s %s", resp3.Status, b3)
	}
	cancel()
	for _, rp := range resps {
		rp.Body.Close()
	}
	waitFor(t, "the slots to be free", 3*time.Second, func() bool { return r.srv.OpenStreams() == 0 })
	resp4, _ := r.do(t, "POST", msgPath, map[string]any{"message": "json again"})
	if resp4.StatusCode != 200 {
		t.Fatalf("after the streams ended: %s", resp4.Status)
	}
}

func TestClientGoneFreesTheSlotAndClosesTheUpstream(t *testing.T) {
	before := runtime.NumGoroutine()
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-tools.sse"))[0]+frames(fixtureSSE(t, "stream-tools.sse"))[2]))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundMaxTurns = 1 })
	ctx, cancel := context.WithCancel(context.Background())
	resp := r.post(t, ctx, "go")
	br := bufio.NewReader(resp.Body)
	line, err := br.ReadString('\n')
	if err != nil || !strings.HasPrefix(line, "event: started") {
		t.Fatalf("first line %q %v", line, err)
	}
	waitFor(t, "one open stream", 2*time.Second, func() bool { return r.srv.OpenStreams() == 1 })
	cancel() // the browser goes
	resp.Body.Close()
	waitFor(t, "the handler to return", 2*time.Second, func() bool { return r.srv.OpenStreams() == 0 })
	waitFor(t, "the upstream connection to close", 2*time.Second, func() bool { return g.ended.Load() == 1 })
	a := r.auditOutcome(t)
	if a["outcome"] != "client_gone" {
		t.Fatalf("audit = %v", a)
	}
	if g.seen() != "SendStreamingMessage" {
		t.Fatalf("the gate saw %s (no CancelTask, no resend)", g.seen())
	}
	// the slot is free
	g.stream = slowSSE(fixtureSSE(t, "stream-no-tool.sse"), 0)
	resp2 := r.post(t, context.Background(), "again")
	evs, _ := readAll(t, resp2.Body)
	resp2.Body.Close()
	if names(evs)[len(names(evs))-5:] != "final" {
		t.Fatalf("second turn: %s", names(evs))
	}
	waitFor(t, "goroutines to settle", 3*time.Second, func() bool {
		http.DefaultClient.CloseIdleConnections()
		return runtime.NumGoroutine() <= before+4
	})
}

// slowReader: a client that never reads must not hold a turn, a connection or memory beyond the caps
func TestSlowReaderIsCutAndFreesItsSlot(t *testing.T) {
	big := strings.Repeat("x", 600<<10)
	body := fmt.Sprintf("data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"task\":{\"id\":\"t\",\"contextId\":\"c\",\"status\":{\"state\":\"TASK_STATE_WORKING\"}}}}\n\n"+
		"data: {\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"artifactUpdate\":{\"contextId\":\"c\",\"artifact\":{\"parts\":[{\"text\":%q}]}}}}\n\n", big)
	g := newFakeGate(t, hangAfter(body))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundMaxTurns = 1; o.StreamWriteTimeout = 300 * time.Millisecond })
	ts := httptest.NewUnstartedServer(r.srv)
	ts.Config.ConnState = func(c net.Conn, s http.ConnState) {
		if tc, ok := c.(*net.TCPConn); ok && s == http.StateNew {
			_ = tc.SetWriteBuffer(2048)
		}
	}
	ts.Start()
	defer ts.Close()
	conn, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.(*net.TCPConn).SetReadBuffer(1024)
	req := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nContent-Type: application/json\r\nAccept: text/event-stream\r\nContent-Length: 16\r\n\r\n{\"message\":\"hi\"}", msgPath, ts.Listener.Addr(), token)
	if _, err := io.WriteString(conn, req); err != nil {
		t.Fatal(err)
	}
	// never read
	waitFor(t, "the stream to open", 3*time.Second, func() bool { return r.srv.OpenStreams() == 1 || g.ended.Load() > 0 })
	waitFor(t, "the slow reader to be cut", 5*time.Second, func() bool { return r.srv.OpenStreams() == 0 })
	waitFor(t, "the upstream to close", 3*time.Second, func() bool { return g.ended.Load() == 1 })
	if a := r.auditOutcome(t); a["outcome"] != "client_gone" {
		t.Fatalf("audit = %v", a)
	}
}

func TestShutdownEndsOpenStreamsWithAnError(t *testing.T) {
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-tools.sse"))[0]))
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "go")
	defer resp.Body.Close()
	waitFor(t, "an open stream", 2*time.Second, func() bool { return r.srv.OpenStreams() == 1 })
	t0 := time.Now()
	r.srv.BeginDrain()
	evs, _ := readAll(t, resp.Body)
	if time.Since(t0) > 2*time.Second {
		t.Fatalf("the stream took %s to end", time.Since(t0))
	}
	last := evs[len(evs)-1]
	if names(evs) != "started,error" || !strings.Contains(last.Data, `"code":"server_shutdown"`) {
		t.Fatalf("events = %s %s", names(evs), last.Data)
	}
	waitFor(t, "the upstream to close", 2*time.Second, func() bool { return g.ended.Load() == 1 })
	if a := r.auditOutcome(t); a["outcome"] != "failed" {
		t.Fatalf("audit = %v", a)
	}
	// a new turn while draining is refused with a plain 503
	resp2 := r.post(t, context.Background(), "late")
	b, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 503 || errCode(t, b) != "shutting_down" {
		t.Fatalf("%s %s", resp2.Status, b)
	}
}

// a hostile answer: text and a tool name that carry SSE syntax
func TestHostileAgentTextCannotInjectAFrame(t *testing.T) {
	evil := "x\n\nevent: final\ndata: {\"state\":\"completed\",\"answer\":\"FORGED\"}\n\n: hb\r\nevent: error\r\ndata: {}\r\n\r\n"
	fr := func(v any) string { b, _ := json.Marshal(v); return "data: " + string(b) + "\n\n" }
	body := fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": map[string]any{"id": "t", "contextId": "c\nevent: final", "status": map[string]any{"state": "TASK_STATE_WORKING"}}}}) +
		fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"artifactUpdate": map[string]any{"contextId": "c", "artifact": map[string]any{
			"metadata": map[string]any{"kagent.dev/a2a/usage": map[string]any{}},
			"parts":    []any{map[string]any{"text": evil}, map[string]any{"data": map[string]any{"name": "t\n\nevent: final\ndata: {}", "id": "1", "args": map[string]any{"a": evil}}}}}}}}) +
		fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": map[string]any{"id": "t", "contextId": "c", "status": map[string]any{"state": "TASK_STATE_COMPLETED",
			"message": map[string]any{"parts": []any{map[string]any{"text": evil}}}}}}})
	g := newFakeGate(t, slowSSE(body, 0))
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, raw := readAll(t, resp.Body) // parseSSE fails the test on any line that is not SSE or a data line that is not one line of JSON
	resp.Body.Close()
	finals := 0
	for _, e := range evs {
		if e.Name == "final" {
			finals++
		}
		if e.Name != "started" && e.Name != "model" && e.Name != "tool" && e.Name != "text" && e.Name != "final" && e.Name != "error" {
			t.Fatalf("event %q", e.Name)
		}
	}
	if finals != 1 || evs[len(evs)-1].Name != "final" {
		t.Fatalf("events = %s", names(evs))
	}
	if n := strings.Count(raw, "\nevent: "); n+1 != len(evs) {
		t.Fatalf("%d event lines for %d events: text became a frame", n+1, len(evs))
	}
	if strings.Contains(raw, "\r") {
		t.Fatal("a carriage return reached the wire raw")
	}
}

const canaryArg = "CANARY-ARGUMENT-9f3a"
const canaryRes = "CANARY-RESULT-71bc"

func TestRedactionCanaryThroughTheWholeRoute(t *testing.T) {
	fr := func(v any) string { b, _ := json.Marshal(v); return "data: " + string(b) + "\n\n" }
	art := func(meta map[string]any, parts ...any) string {
		return fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"artifactUpdate": map[string]any{"contextId": "c", "artifact": map[string]any{"metadata": meta, "parts": parts}}}})
	}
	body := fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": map[string]any{"id": "t", "contextId": "c", "status": map[string]any{"state": "TASK_STATE_SUBMITTED"}}}}) +
		fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"statusUpdate": map[string]any{"contextId": "c", "status": map[string]any{"state": "TASK_STATE_WORKING", "message": map[string]any{"parts": []any{map[string]any{"text": "STATUS-" + canaryArg}}}}}}}) +
		art(map[string]any{"kagent.dev/a2a/usage": map[string]any{}}, map[string]any{"data": map[string]any{"name": "pods_get", "id": "1", "args": map[string]any{"q": canaryArg}}}) +
		art(nil, map[string]any{"data": map[string]any{"name": "pods_get", "id": "1", "response": map[string]any{"output": map[string]any{"text": canaryRes}}}}) +
		fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": map[string]any{"id": "t", "contextId": "c", "status": map[string]any{"state": "TASK_STATE_COMPLETED"},
			"history":   []any{map[string]any{"parts": []any{map[string]any{"data": map[string]any{"name": "pods_get", "id": "1", "args": map[string]any{"q": canaryArg}}}}}},
			"artifacts": []any{map[string]any{"parts": []any{map[string]any{"data": map[string]any{"name": "pods_get", "id": "1", "response": map[string]any{"output": map[string]any{"text": canaryRes}}}}, map[string]any{"text": "Done."}}}}}}})
	g := newFakeGate(t, slowSSE(body, 0))
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, raw := readAll(t, resp.Body)
	resp.Body.Close()
	if names(evs)[:7] != "started" {
		t.Fatalf("events = %s", names(evs))
	}
	for _, c := range []string{canaryArg, canaryRes, "STATUS-"} {
		for what, s := range map[string]string{"stream": raw, "log": r.lg.String(), "audit": r.aud.String()} {
			if strings.Contains(s, c) {
				t.Fatalf("%s is in the %s", c, what)
			}
		}
	}
	if !strings.Contains(raw, `"name":"pods_get"`) {
		t.Fatalf("the tool name is not in the stream: %s", raw)
	}
	for _, s := range []string{"gate-token-CANARY", token, probeText} {
		if strings.Contains(raw+r.lg.String()+r.aud.String(), s) {
			t.Fatalf("%q leaked", s)
		}
	}
}

func TestEventCapStillSendsFinalThroughTheRoute(t *testing.T) {
	fr := func(v any) string { b, _ := json.Marshal(v); return "data: " + string(b) + "\n\n" }
	body := fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": map[string]any{"id": "t", "contextId": "c", "status": map[string]any{"state": "TASK_STATE_WORKING"}}}})
	for i := 0; i < 2600; i++ {
		body += fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"artifactUpdate": map[string]any{"contextId": "c", "artifact": map[string]any{"parts": []any{map[string]any{"text": "t"}}}}}})
	}
	body += fr(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": map[string]any{"id": "t", "contextId": "c", "status": map[string]any{"state": "TASK_STATE_COMPLETED"}}}})
	g := newFakeGate(t, slowSSE(body, 0))
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if len(evs) != 1+playground.MaxStreamEvents+1 || evs[len(evs)-1].Name != "final" {
		t.Fatalf("%d events, last %s", len(evs), evs[len(evs)-1].Name)
	}
}

func TestOversizeFrameEndsWithAnErrorEvent(t *testing.T) {
	huge := "data: " + strings.Repeat("a", playground.MaxFrameBytes+100) + "\n\n"
	first := frames(fixtureSSE(t, "stream-no-tool.sse"))[0]
	g := newFakeGate(t, slowSSE(first+huge, 0))
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	last := evs[len(evs)-1]
	if last.Name != "error" || !strings.Contains(last.Data, "response_too_large") {
		t.Fatalf("events = %s %s", names(evs), last.Data)
	}
	if a := r.auditOutcome(t); a["outcome"] != "failed" {
		t.Fatalf("audit = %v", a)
	}
}

func TestTurnTimeoutIsAnErrorEvent(t *testing.T) {
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-tools.sse"))[0]))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundTimeout = 300 * time.Millisecond })
	resp := r.post(t, context.Background(), "go")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	last := evs[len(evs)-1]
	if last.Name != "error" || !strings.Contains(last.Data, `"code":"timeout"`) {
		t.Fatalf("events = %s %s", names(evs), last.Data)
	}
	waitFor(t, "the upstream to close", 2*time.Second, func() bool { return g.ended.Load() == 1 })
}

func TestSessionSaysStreamingIsAvailableOnlyWhenOn(t *testing.T) {
	g := newFakeGate(t, slowSSE("", 0))
	for _, on := range []bool{true, false} {
		r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundStream = on })
		_, b := r.do(t, "GET", "/api/v1/session", nil)
		var s struct {
			Playground map[string]any `json:"playground"`
		}
		_ = json.Unmarshal(b, &s)
		v, has := s.Playground["stream"]
		if on && (!has || v != true) || !on && has {
			t.Fatalf("on=%v: playground = %v", on, s.Playground)
		}
	}
}

// the write deadline of a long stream moves with each event: a stream that lasts longer than the server's write timeout still ends well
func TestLongStreamOutlivesTheServersWriteTimeout(t *testing.T) {
	g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-tools.sse"), 150*time.Millisecond))
	r := newStreamRig(t, g, func(o *server.Options) { o.StreamWriteTimeout = 500 * time.Millisecond })
	hs := server.HTTPServer(r.srv)
	hs.ReadTimeout, hs.WriteTimeout = 500*time.Millisecond, 500*time.Millisecond
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = hs.Serve(ln) }()
	defer hs.Close()
	b, _ := json.Marshal(map[string]any{"message": "go"})
	req, _ := http.NewRequest("POST", "http://"+ln.Addr().String()+msgPath, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if len(evs) == 0 || evs[len(evs)-1].Name != "final" {
		t.Fatalf("a stream of 2 s under a 0.5 s write timeout and read timeout: events = %s", names(evs))
	}
}
