package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/playground"
	"github.com/openagentix/openagentix/services/console/internal/server"
)

const probeText = "the question that must stay out of every log"

// recSender records what the server hands to the sender and answers from reply/err.
type recSender struct {
	mu    sync.Mutex
	got   []playground.Request
	reply playground.Reply
	err   error
	block chan struct{} // when set, Send waits for it or for the context
}

func (s *recSender) Send(ctx context.Context, r playground.Request) (playground.Reply, error) {
	s.mu.Lock()
	s.got = append(s.got, r)
	s.mu.Unlock()
	if s.block != nil {
		select {
		case <-s.block:
		case <-ctx.Done():
			return playground.Reply{}, ctx.Err()
		}
	}
	return s.reply, s.err
}

func (s *recSender) calls() []playground.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]playground.Request(nil), s.got...)
}

func okReply() playground.Reply {
	return playground.Reply{State: "completed", Answer: "Two vulnerabilities.", ContextID: "ctx-1", TraceID: strings.Repeat("a", 32),
		Tools: []playground.ToolCall{{Name: "osv_query", Outcome: "ok"}}, DurationMs: 1234}
}

func playRig(t *testing.T, s *recSender, more ...func(*rigOpt)) *rig {
	t.Helper()
	opts := []func(*rigOpt){func(o *rigOpt) {
		o.fake = true
		o.mod = func(so *server.Options) { so.Playground = s }
	}}
	return newRig(t, append(opts, more...)...)
}

const msgPath = "/api/v1/agents/researcher/messages"

func TestPlaygroundSends(t *testing.T) {
	s := &recSender{reply: okReply()}
	r := playRig(t, s)
	resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "check lodash " + probeText, "contextId": "ctx-0"})
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status, string(b))
	}
	got := s.calls()
	if len(got) != 1 {
		t.Fatalf("calls = %d", len(got))
	}
	if got[0].Namespace != "kagent" || got[0].Agent != "researcher" || got[0].ContextID != "ctx-0" || !strings.Contains(got[0].Text, "check lodash") {
		t.Fatalf("request = %+v", got[0])
	}
	if !regexp.MustCompile(`^console:[0-9a-f]{16}$`).MatchString(got[0].UserID) {
		t.Fatalf("user id = %q, want console:<16 hex>", got[0].UserID)
	}
	if strings.Contains(got[0].UserID, token) {
		t.Fatal("the user id contains the console token")
	}
	out := decodeInto[map[string]any](t, b)
	if out["answer"] != "Two vulnerabilities." || out["state"] != "completed" || out["caller"] != "console" || out["userId"] != got[0].UserID ||
		out["contextId"] != "ctx-1" || out["durationMs"] != float64(1234) || out["agent"] != "researcher" {
		t.Fatalf("response = %v", out)
	}
	tools := out["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "osv_query" {
		t.Fatalf("tools = %v", tools)
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("the answer must not be cached")
	}
	// the same sign-in has the same session
	r.do(t, "POST", msgPath, map[string]any{"message": "again"})
	if got = s.calls(); len(got) != 2 || got[0].UserID != got[1].UserID {
		t.Fatalf("user ids differ between turns: %+v", got)
	}
}

func TestPlaygroundNeedsSignIn(t *testing.T) {
	s := &recSender{reply: okReply()}
	r := playRig(t, s)
	resp, _ := r.do(t, "POST", msgPath, map[string]any{"message": "hi"}, "Authorization", "Bearer wrong")
	if resp.StatusCode != 401 || len(s.calls()) != 0 {
		t.Fatalf("status %d, calls %d", resp.StatusCode, len(s.calls()))
	}
	resp, _ = r.do(t, "POST", msgPath, map[string]any{"message": "hi"}, "Authorization", "")
	if resp.StatusCode != 401 || len(s.calls()) != 0 {
		t.Fatalf("no header: status %d, calls %d", resp.StatusCode, len(s.calls()))
	}
}

func TestPlaygroundRefusesCrossSite(t *testing.T) {
	s := &recSender{reply: okReply()}
	r := playRig(t, s)
	for _, h := range [][]string{{"Sec-Fetch-Site", "cross-site"}, {"Origin", "https://evil.example"}} {
		resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"}, h...)
		if resp.StatusCode != 403 || errCode(t, b) != "cross_origin" {
			t.Fatalf("%v: %d %s", h, resp.StatusCode, b)
		}
	}
	if len(s.calls()) != 0 {
		t.Fatal("a cross-site request reached the gate")
	}
}

func TestPlaygroundRefusedInViewerMode(t *testing.T) {
	s := &recSender{reply: okReply()}
	r := playRig(t, s, func(o *rigOpt) { o.viewer = true })
	resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
	if resp.StatusCode != 403 || errCode(t, b) != "forbidden" || len(s.calls()) != 0 {
		t.Fatalf("status %d %s calls %d", resp.StatusCode, b, len(s.calls()))
	}
	sess := decodeInto[map[string]any](t, func() []byte { _, b := r.do(t, "GET", "/api/v1/session", nil); return b }())
	if pg := sess["playground"].(map[string]any); pg["enabled"] != false {
		t.Fatalf("a viewer must be told the playground is not available: %v", pg)
	}
}

func TestPlaygroundOff(t *testing.T) {
	r := newRig(t, func(o *rigOpt) { o.fake = true })
	resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
	if resp.StatusCode != 503 || errCode(t, b) != "playground_unavailable" {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	sess := decodeInto[map[string]any](t, func() []byte { _, b := r.do(t, "GET", "/api/v1/session", nil); return b }())
	if pg := sess["playground"].(map[string]any); pg["enabled"] != false {
		t.Fatalf("session = %v", sess)
	}
}

func TestPlaygroundSessionInfo(t *testing.T) {
	s := &recSender{reply: okReply()}
	r := playRig(t, s)
	_, b := r.do(t, "GET", "/api/v1/session", nil)
	pg := decodeInto[map[string]any](t, b)["playground"].(map[string]any)
	if pg["enabled"] != true || pg["caller"] != "console" || !strings.HasPrefix(pg["userId"].(string), "console:") {
		t.Fatalf("playground = %v", pg)
	}
	r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
	if s.calls()[0].UserID != pg["userId"] {
		t.Fatalf("the user id shown (%v) is not the one sent (%s)", pg["userId"], s.calls()[0].UserID)
	}
}

func TestPlaygroundAgentChecks(t *testing.T) {
	s := &recSender{reply: okReply()}
	r := playRig(t, s)
	resp, b := r.do(t, "POST", "/api/v1/agents/nobody/messages", map[string]any{"message": "hi"})
	if resp.StatusCode != 404 {
		t.Fatalf("unknown agent: %d %s", resp.StatusCode, b)
	}
	for _, name := range []string{"release-notes", "cve-triage"} { // pending, refused
		resp, b = r.do(t, "POST", "/api/v1/agents/"+name+"/messages", map[string]any{"message": "hi"})
		if resp.StatusCode != 409 || errCode(t, b) != "not_ready" || !strings.Contains(string(b), name+" is not Ready") {
			t.Fatalf("%s: %d %s", name, resp.StatusCode, b)
		}
	}
	resp, b = r.do(t, "POST", "/api/v1/agents/Bad_Name/messages", map[string]any{"message": "hi"})
	if resp.StatusCode != 400 {
		t.Fatalf("bad name: %d %s", resp.StatusCode, b)
	}
	if len(s.calls()) != 0 {
		t.Fatalf("a message went to an agent that is not Ready: %+v", s.calls())
	}
}

func TestPlaygroundBodyChecks(t *testing.T) {
	s := &recSender{reply: okReply()}
	r := playRig(t, s)
	cases := []struct {
		name string
		body any
		want int
	}{
		{"empty", map[string]any{"message": ""}, 400},
		{"blank", map[string]any{"message": "  \n\t "}, 400},
		{"missing", map[string]any{}, 400},
		{"unknown field", map[string]any{"message": "hi", "userId": "console:other"}, 400},
		{"user id cannot be chosen", map[string]any{"message": "hi", "user": "x"}, 400},
		{"bad context id", map[string]any{"message": "hi", "contextId": "a b\n"}, 400},
		{"long context id", map[string]any{"message": "hi", "contextId": strings.Repeat("a", 154)}, 400},
		{"message too long", map[string]any{"message": strings.Repeat("x", playground.MaxMessageBytes+1)}, 413},
		{"body too large", map[string]any{"message": strings.Repeat("x", 80<<10)}, 413},
		{"invalid utf-8", `{"message":"a\ud800b"}`, 400},
		{"not json", "{", 400},
	}
	for _, c := range cases {
		resp, b := r.do(t, "POST", msgPath, c.body)
		if resp.StatusCode != c.want {
			t.Errorf("%s: status %d, want %d (%s)", c.name, resp.StatusCode, c.want, b)
		}
	}
	resp, _ := r.do(t, "POST", msgPath, map[string]any{"message": "hi"}, "Content-Type", "text/plain")
	if resp.StatusCode != 415 {
		t.Errorf("text/plain: %d", resp.StatusCode)
	}
	if len(s.calls()) != 0 {
		t.Fatalf("invalid requests reached the gate: %+v", s.calls())
	}
	// the id the gate hands back is the client's id (up to 128 characters), a dot and 24 more
	bound := strings.Repeat("a", 153)
	if resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi", "contextId": bound}); resp.StatusCode != 200 {
		t.Fatalf("an id the gate bound (153 characters): %d %s", resp.StatusCode, b)
	}
	ok := strings.Repeat("x", playground.MaxMessageBytes)
	if resp, b := r.do(t, "POST", msgPath, map[string]any{"message": ok}); resp.StatusCode != 200 {
		t.Fatalf("a message of exactly the limit: %d %s", resp.StatusCode, b)
	}
}

func TestPlaygroundErrorMapping(t *testing.T) {
	cases := []struct {
		err        error
		status     int
		code       string
		wantNoText string
	}{
		{&playground.Error{Status: 403, Code: "gate_forbidden", Message: "The gate has no rule for console.", Detail: "gate status 403"}, 403, "gate_forbidden", ""},
		{&playground.Error{Status: 429, Code: "budget_or_rate_limit", Message: "Over budget."}, 429, "budget_or_rate_limit", ""},
		{&playground.Error{Status: 504, Code: "timeout", Message: "No answer in time."}, 504, "timeout", ""},
		{context.DeadlineExceeded, 504, "timeout", ""},
		{errors.New("dial tcp: " + probeText), 500, "internal", probeText},
	}
	for _, c := range cases {
		s := &recSender{err: c.err}
		r := playRig(t, s)
		resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
		if resp.StatusCode != c.status || errCode(t, b) != c.code {
			t.Errorf("%v: %d %s", c.err, resp.StatusCode, b)
		}
		if c.wantNoText != "" && strings.Contains(string(b), c.wantNoText) {
			t.Errorf("an internal error text reached the browser: %s", b)
		}
	}
}

func TestPlaygroundNoMessageTextInLogsOrAudit(t *testing.T) {
	s := &recSender{reply: playground.Reply{State: "completed", Answer: "ANSWER-TEXT-77", Tools: []playground.ToolCall{}}}
	r := playRig(t, s)
	r.do(t, "POST", msgPath, map[string]any{"message": probeText})
	s.err = &playground.Error{Status: 502, Code: "agent_error", Message: "failed", Detail: "gate status 500"}
	r.do(t, "POST", msgPath, map[string]any{"message": probeText})
	for name, buf := range map[string]*bytes.Buffer{"log": r.logs, "audit": r.audit} {
		if strings.Contains(buf.String(), probeText) || strings.Contains(buf.String(), "ANSWER-TEXT-77") {
			t.Errorf("%s holds message or answer text: %s", name, buf)
		}
	}
	var line map[string]any
	found := false
	for _, l := range strings.Split(strings.TrimSpace(r.audit.String()), "\n") {
		if json.Unmarshal([]byte(l), &line) == nil && line["action"] == "message" {
			found = true
			if line["agent"] != "researcher" || line["who"] != "console" {
				t.Errorf("audit line = %v", line)
			}
		}
	}
	if !found {
		t.Fatalf("a message is a write-like action and has an audit line: %s", r.audit)
	}
}

func TestPlaygroundUsesItsOwnTimeout(t *testing.T) {
	// RequestTimeout (the short one for every other route) must not cut a slow agent off
	block := make(chan struct{})
	s := &recSender{reply: okReply(), block: block}
	r := playRig(t, s, func(o *rigOpt) {
		prev := o.mod
		o.mod = func(so *server.Options) {
			prev(so)
			so.RequestTimeout = 50 * time.Millisecond
			so.PlaygroundTimeout = 2 * time.Second
		}
	})
	go func() { time.Sleep(300 * time.Millisecond); close(block) }()
	resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
	if resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestPlaygroundTimeoutAnswers504(t *testing.T) {
	s := &recSender{reply: okReply(), block: make(chan struct{})}
	r := playRig(t, s, func(o *rigOpt) {
		prev := o.mod
		o.mod = func(so *server.Options) { prev(so); so.PlaygroundTimeout = 150 * time.Millisecond }
	})
	resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
	if resp.StatusCode != 504 || errCode(t, b) != "timeout" {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

func TestPlaygroundLimitsConcurrentTurns(t *testing.T) {
	block := make(chan struct{})
	s := &recSender{reply: okReply(), block: block}
	r := playRig(t, s)
	var wg sync.WaitGroup
	var busy atomic.Int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, _ := r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
			if resp.StatusCode == 429 {
				busy.Add(1)
			}
		}()
	}
	deadline := time.Now().Add(3 * time.Second)
	for busy.Load() < 4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	close(block)
	wg.Wait()
	if n := len(s.calls()); n != 4 || busy.Load() != 4 {
		t.Fatalf("%d turns reached the gate and %d were refused as busy; want 4 and 4", n, busy.Load())
	}
}

// The real client against a fake gate, through the whole server: the token file is read on every call.
func TestPlaygroundTokenFileThroughServer(t *testing.T) {
	var mu sync.Mutex
	var auths, users []string
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		auths, users = append(auths, req.Header.Get("Authorization")), append(users, req.Header.Get("X-User-Id"))
		mu.Unlock()
		_, _ = w.Write([]byte(`{"result":{"task":{"id":"t","contextId":"c","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"parts":[{"text":"ok"}]}]}}}`))
	}))
	defer gate.Close()
	tok := filepath.Join(t.TempDir(), "a2a-token")
	if err := os.WriteFile(tok, []byte("projected-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	g := &playground.Gate{URL: gate.URL, TokenFile: tok, Timeout: 5 * time.Second, Log: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))}
	r := newRig(t, func(o *rigOpt) {
		o.fake = true
		o.mod = func(so *server.Options) { so.Playground = g }
	})
	if resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"}); resp.StatusCode != 200 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if err := os.WriteFile(tok, []byte("projected-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.do(t, "POST", msgPath, map[string]any{"message": "hi"})
	mu.Lock()
	defer mu.Unlock()
	if len(auths) != 2 || auths[0] != "Bearer projected-1" || auths[1] != "Bearer projected-2" {
		t.Fatalf("gate saw %v", auths)
	}
	if strings.Contains(auths[0], token) {
		t.Fatal("the browser's console token was forwarded to the gate")
	}
	if !strings.HasPrefix(users[0], "console:") || users[0] != users[1] {
		t.Fatalf("user ids = %v", users)
	}
}

func sessionUserFor(t *testing.T, r *rig, header string) string {
	t.Helper()
	_, b := r.do(t, "GET", "/api/v1/session", nil, "Authorization", header)
	return decodeInto[map[string]any](t, b)["playground"].(map[string]any)["userId"].(string)
}

func TestPlaygroundUserIDIsKeyedAndStableForOneToken(t *testing.T) {
	s := &recSender{reply: okReply()}
	r1 := playRig(t, s)
	r2 := playRig(t, s)
	a := sessionUserFor(t, r1, "Bearer "+token)
	if !regexp.MustCompile(`^console:[0-9a-f]{16}$`).MatchString(a) {
		t.Fatalf("shape: %q", a)
	}
	for _, h := range []string{"Bearer " + token, "Bearer  " + token + "  ", "bearer " + token} {
		if got := sessionUserFor(t, r1, h); got != a {
			t.Errorf("header %q gives %q, want the same id %q", h, got, a)
		}
	}
	if b := sessionUserFor(t, r2, "Bearer "+token); b == a {
		t.Fatal("two server instances gave the same id for one token: the key must be made at start")
	}
	for _, in := range []string{"openagentix-console-session\x00Bearer " + token, token} {
		sum := sha256.Sum256([]byte(in))
		if a == "console:"+hex.EncodeToString(sum[:8]) {
			t.Fatalf("the id is a plain SHA-256 prefix of %q", in)
		}
	}
}

// The session tells the page which agents the Playground may call (the chart passes the list of the gate rule), so the picker
// does not offer an agent the gate would refuse.
func TestSessionNamesTheAgentsThePlaygroundMayCall(t *testing.T) {
	r := playRig(t, &recSender{}, func(o *rigOpt) {
		prev := o.mod
		o.mod = func(so *server.Options) {
			prev(so)
			so.PlaygroundAgents = []string{"kagent/assistant", "kagent/researcher"}
		}
	})
	_, b := r.do(t, "GET", "/api/v1/session", nil)
	pg := decodeInto[map[string]any](t, b)["playground"].(map[string]any)
	got, _ := pg["agents"].([]any)
	if len(got) != 2 || got[0] != "kagent/assistant" || got[1] != "kagent/researcher" {
		t.Fatalf("playground = %v", pg)
	}
}

func TestSessionHasNoAgentListWhenNoneIsConfigured(t *testing.T) {
	r := playRig(t, &recSender{})
	_, b := r.do(t, "GET", "/api/v1/session", nil)
	pg := decodeInto[map[string]any](t, b)["playground"].(map[string]any)
	if _, has := pg["agents"]; has {
		t.Fatalf("an unset list must be absent (unknown), not empty: %v", pg)
	}
}
