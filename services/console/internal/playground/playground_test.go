package playground

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tokenFile(t *testing.T, v string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(v+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// seen is what a fake gate recorded of the request.
type seen struct {
	path, auth, user, version, traceparent, ct string
	body                                       map[string]any
}

func gateServer(t *testing.T, status int, body string, rec *seen) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rec != nil {
			rec.path, rec.auth, rec.user = r.URL.Path, r.Header.Get("Authorization"), r.Header.Get("X-User-Id")
			rec.version, rec.traceparent, rec.ct = r.Header.Get("A2A-Version"), r.Header.Get("traceparent"), r.Header.Get("Content-Type")
			_ = json.NewDecoder(r.Body).Decode(&rec.body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
}

// completed is the shape a kagent agent answers with through the gate (seen in the e2e run of issue #1): the tool call and its result are
// data parts of an artifact (name, id, args, response), the answer is a text part, and the token counts are in the task metadata.
const completed = `{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t1","contextId":"ctx-1",
 "status":{"state":"TASK_STATE_COMPLETED"},
 "metadata":{"https://kagent.dev/extensions/usage/v1.inputTokens":1200,"https://kagent.dev/extensions/usage/v1.outputTokens":80,
   "https://kagent.dev/extensions/usage/v1.cachedInputTokens":300,"https://kagent.dev/extensions/usage/v1.reasoningTokens":0,
   "https://kagent.dev/extensions/usage/v1.totalTokens":1280},
 "artifacts":[
  {"artifactId":"a1","parts":[{"data":{"name":"osv_query","id":"c1","args":{"package":"lodash"}},"metadata":{"kagent.dev/a2a/part-type":"tool-call"}}]},
  {"artifactId":"a2","parts":[{"data":{"name":"osv_query","id":"c1","response":{"output":{"text":"SECRET-RESULT"}}},"metadata":{"kagent.dev/a2a/part-type":"tool-result"}}]},
  {"artifactId":"a3","parts":[{"data":{"name":"fetch","id":"c2","args":{}}},{"data":{"name":"fetch","id":"c2","response":{"error":"boom"}}}]},
  {"artifactId":"a4","parts":[{"data":{"name":"merged","id":"c4","args":{"x":1},"response":{"output":{"text":"fine"}}}}]},
  {"artifactId":"a5","parts":[{"data":{"name":"notify","id":"c3","args":{}}}]},
  {"artifactId":"a6","parts":[{"text":"Two vulnerabilities."}]}
 ],
 "history":[{"role":"ROLE_USER","parts":[{"text":"check lodash"}]}]}}}`

func newGate(url, tokFile string) *Gate {
	return &Gate{URL: url, TokenFile: tokFile, Timeout: 5 * time.Second, Log: slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))}
}

func req() Request {
	return Request{Namespace: "kagent", Agent: "a", UserID: "console:x", Text: "hi"}
}

func TestSendCompleted(t *testing.T) {
	var rec seen
	srv := gateServer(t, 200, completed, &rec)
	defer srv.Close()
	g := newGate(srv.URL, tokenFile(t, "tok-1"))
	rep, err := g.Send(context.Background(), Request{Namespace: "kagent", Agent: "researcher", UserID: "console:abc", Text: "check lodash"})
	if err != nil {
		t.Fatal(err)
	}
	if rec.path != "/agents/kagent/researcher" || rec.auth != "Bearer tok-1" || rec.user != "console:abc" || rec.version != "1.0" {
		t.Fatalf("request = %+v", rec)
	}
	if !strings.HasPrefix(rec.traceparent, "00-") || rec.ct != "application/json" {
		t.Fatalf("headers = %+v", rec)
	}
	msg := rec.body["params"].(map[string]any)["message"].(map[string]any)
	if msg["role"] != "ROLE_USER" || msg["parts"].([]any)[0].(map[string]any)["text"] != "check lodash" {
		t.Fatalf("message = %v", msg)
	}
	if _, has := msg["contextId"]; has {
		t.Fatal("first turn must not send a context id")
	}
	if rec.body["method"] != "SendMessage" {
		t.Fatalf("method = %v", rec.body["method"])
	}
	if rep.Answer != "Two vulnerabilities." || rep.State != "completed" || rep.ContextID != "ctx-1" || rep.TraceID == "" {
		t.Fatalf("reply = %+v", rep)
	}
	want := []ToolCall{{Name: "osv_query", Outcome: "ok"}, {Name: "fetch", Outcome: "error"}, {Name: "merged", Outcome: "ok"}, {Name: "notify", Outcome: "unknown"}}
	if len(rep.Tools) != len(want) {
		t.Fatalf("tools = %+v", rep.Tools)
	}
	for i, w := range want {
		if rep.Tools[i] != w {
			t.Fatalf("tool %d = %+v want %+v", i, rep.Tools[i], w)
		}
	}
	if rep.Tokens == nil || *rep.Tokens != (Tokens{Input: 1200, Output: 80, CachedInput: 300, Total: 1280}) {
		t.Fatalf("tokens = %+v", rep.Tokens)
	}
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), "SECRET-RESULT") || strings.Contains(string(b), "package") {
		t.Fatalf("tool arguments or results leaked into the reply: %s", b)
	}
}

func TestNoTokensWhenTheRuntimeSendsNone(t *testing.T) {
	body := `{"result":{"task":{"id":"t","contextId":"c","status":{"state":"TASK_STATE_COMPLETED"},"artifacts":[{"parts":[{"text":"hi"}]}]}}}`
	srv := gateServer(t, 200, body, nil)
	defer srv.Close()
	rep, err := newGate(srv.URL, tokenFile(t, "t")).Send(context.Background(), req())
	if err != nil || rep.Tokens != nil || len(rep.Tools) != 0 {
		t.Fatalf("rep=%+v err=%v: nothing is invented when the answer has no usage and no tool part", rep, err)
	}
}

func TestSendContinuesContext(t *testing.T) {
	var rec seen
	srv := gateServer(t, 200, completed, &rec)
	defer srv.Close()
	r := req()
	r.ContextID = "ctx-1"
	if _, err := newGate(srv.URL, tokenFile(t, "tok")).Send(context.Background(), r); err != nil {
		t.Fatal(err)
	}
	msg := rec.body["params"].(map[string]any)["message"].(map[string]any)
	if msg["contextId"] != "ctx-1" {
		t.Fatalf("contextId = %v", msg["contextId"])
	}
}

func TestTokenReadOnEveryCall(t *testing.T) {
	var rec seen
	srv := gateServer(t, 200, completed, &rec)
	defer srv.Close()
	p := tokenFile(t, "first")
	g := newGate(srv.URL, p)
	if _, err := g.Send(context.Background(), req()); err != nil || rec.auth != "Bearer first" {
		t.Fatalf("err=%v auth=%q", err, rec.auth)
	}
	if err := os.WriteFile(p, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Send(context.Background(), req()); err != nil || rec.auth != "Bearer second" {
		t.Fatalf("err=%v auth=%q: the token file must be read again on every call", err, rec.auth)
	}
}

func TestTokenMissingOrEmpty(t *testing.T) {
	srv := gateServer(t, 200, completed, nil)
	defer srv.Close()
	for name, p := range map[string]string{"missing": filepath.Join(t.TempDir(), "none"), "empty": tokenFile(t, "")} {
		_, err := newGate(srv.URL, p).Send(context.Background(), req())
		var pe *Error
		if !errors.As(err, &pe) || pe.Code != "token_unavailable" || pe.Status != 503 {
			t.Fatalf("%s: err = %v", name, err)
		}
		if strings.Contains(pe.Message, p) {
			t.Fatalf("%s: message names the path: %q", name, pe.Message)
		}
	}
}

func TestGateErrors(t *testing.T) {
	cases := []struct {
		gate       int
		wantStatus int
		wantCode   string
		contains   string
	}{
		{401, 502, "gate_rejected_token", "token"},
		{403, 403, "gate_forbidden", "console"},
		{404, 404, "agent_not_found", "not found"},
		{429, 429, "budget_or_rate_limit", "budget"},
		{503, 503, "gate_busy", "busy"},
		{500, 502, "agent_error", "agent"},
	}
	for _, c := range cases {
		srv := gateServer(t, c.gate, `{"error":"echo of the question: SECRET-TEXT"}`, nil)
		_, err := newGate(srv.URL, tokenFile(t, "t")).Send(context.Background(), req())
		srv.Close()
		var pe *Error
		if !errors.As(err, &pe) || pe.Status != c.wantStatus || pe.Code != c.wantCode || !strings.Contains(strings.ToLower(pe.Message), c.contains) {
			t.Fatalf("gate %d: err = %#v", c.gate, err)
		}
		if strings.Contains(pe.Message, "SECRET-TEXT") || strings.Contains(pe.Detail, "SECRET-TEXT") {
			t.Fatalf("gate %d: upstream body copied: %+v", c.gate, pe)
		}
	}
}

func TestTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	defer srv.Close()
	g := newGate(srv.URL, tokenFile(t, "t"))
	g.Timeout = 100 * time.Millisecond
	_, err := g.Send(context.Background(), req())
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != 504 || pe.Code != "timeout" {
		t.Fatalf("err = %#v", err)
	}
}

func TestUnreachable(t *testing.T) {
	srv := gateServer(t, 200, "", nil)
	url := srv.URL
	srv.Close()
	_, err := newGate(url, tokenFile(t, "t")).Send(context.Background(), req())
	var pe *Error
	if !errors.As(err, &pe) || pe.Status != 502 || pe.Code != "gate_unreachable" {
		t.Fatalf("err = %#v", err)
	}
}

func TestFailedTask(t *testing.T) {
	body := `{"result":{"task":{"id":"t","contextId":"c","status":{"state":"TASK_STATE_FAILED","message":{"parts":[{"text":"model returned 429 budget exceeded"}]}}}}}`
	srv := gateServer(t, 200, body, nil)
	defer srv.Close()
	rep, err := newGate(srv.URL, tokenFile(t, "t")).Send(context.Background(), req())
	if err != nil {
		t.Fatal(err)
	}
	if rep.State != "failed" || rep.Answer != "" || !strings.Contains(strings.ToLower(rep.Error), "budget") {
		t.Fatalf("reply = %+v", rep)
	}
}

func TestMessageResult(t *testing.T) {
	body := `{"result":{"message":{"role":"ROLE_AGENT","parts":[{"text":"direct answer"}]}}}`
	srv := gateServer(t, 200, body, nil)
	defer srv.Close()
	rep, err := newGate(srv.URL, tokenFile(t, "t")).Send(context.Background(), req())
	if err != nil || rep.Answer != "direct answer" || rep.State != "completed" {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
}

func TestRPCErrorAndMalformed(t *testing.T) {
	for name, body := range map[string]string{
		"rpc":       `{"error":{"code":-32603,"message":"internal: SECRET-TEXT"}}`,
		"malformed": `not json SECRET-TEXT`,
		"notask":    `{"result":{}}`,
	} {
		srv := gateServer(t, 200, body, nil)
		_, err := newGate(srv.URL, tokenFile(t, "t")).Send(context.Background(), req())
		srv.Close()
		var pe *Error
		if !errors.As(err, &pe) || pe.Status != 502 || pe.Code != "agent_error" || strings.Contains(pe.Message+pe.Detail, "SECRET-TEXT") {
			t.Fatalf("%s: err = %#v", name, err)
		}
	}
}

func TestResponseTooLarge(t *testing.T) {
	srv := gateServer(t, 200, `{"result":{"message":{"parts":[{"text":"`+strings.Repeat("x", 2000)+`"}]}}}`, nil)
	defer srv.Close()
	g := newGate(srv.URL, tokenFile(t, "t"))
	g.MaxResponse = 1000
	_, err := g.Send(context.Background(), req())
	var pe *Error
	if !errors.As(err, &pe) || pe.Code != "response_too_large" {
		t.Fatalf("err = %#v", err)
	}
}

func TestNoRedirectFollowed(t *testing.T) {
	var hits int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer other.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) }))
	defer srv.Close()
	_, err := newGate(srv.URL, tokenFile(t, "secret-token")).Send(context.Background(), req())
	if err == nil || hits != 0 {
		t.Fatalf("err=%v hits=%d: a redirect must not be followed (the token would travel with it)", err, hits)
	}
}

func TestNothingSensitiveLogged(t *testing.T) {
	var logs bytes.Buffer
	srv := gateServer(t, 500, `{"error":"x"}`, nil)
	defer srv.Close()
	g := newGate(srv.URL, tokenFile(t, "tok-LOGCHECK"))
	g.Log = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	r := req()
	r.Text = "the secret question"
	_, _ = g.Send(context.Background(), r)
	if strings.Contains(logs.String(), "secret question") || strings.Contains(logs.String(), "LOGCHECK") {
		t.Fatalf("log holds message text or token: %s", logs.String())
	}
}

// The gate refuses a conversation id that is not the sender's (a restart without the key, a key change) with 403 and a reason header. The
// page must be told that the conversation ended, not that the console has no rule for the agent.
func TestAGateRefusalOfTheConversationIDIsNotARuleError(t *testing.T) {
	gate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-A2A-Gate-Reason", "context")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"forbidden"}`))
	}))
	defer gate.Close()
	g := newGate(gate.URL, tokenFile(t, "t"))
	var pe *Error
	_, err := g.Send(context.Background(), req())
	if !errors.As(err, &pe) || pe.Code != ConversationEnded || pe.Status != http.StatusConflict || strings.Contains(pe.Message, "no rule") || !strings.Contains(pe.Message, "send the message again") {
		t.Fatalf("Send: %#v", err)
	}
	pe = nil
	err = g.SendStream(context.Background(), req(), StreamHooks{Emit: func(Event) error { return nil }})
	if !errors.As(err, &pe) || pe.Code != ConversationEnded {
		t.Fatalf("SendStream: %#v (a refused id must not fall back to a plain send)", err)
	}
	// a 403 without the header is still a rule error
	other := gateServer(t, 403, `{"error":"forbidden"}`, nil)
	defer other.Close()
	_, err = newGate(other.URL, tokenFile(t, "t")).Send(context.Background(), req())
	if !errors.As(err, &pe) || pe.Code != "gate_forbidden" {
		t.Fatalf("a 403 without the reason: %#v", err)
	}
}
