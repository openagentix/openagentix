package gate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// The conversation id a client uses is never passed to the runtime as it is. The gate derives the id the runtime sees from
// the caller, the user and the client's id, with the shared key, and maps it back in the answer, so one conversation
// belongs to one caller and one user on every replica, with no state in the gate.

// lastBody is the body of the request the upstream handler is answering (the rig has read it already).
func (r *rig) lastBody() []byte {
	c := r.upstreamCalls()
	return c[len(c)-1].Body
}

func keyOf(c byte) *UserKey {
	k, _ := NewUserKey([]byte(strings.Repeat(string(c), 32)))
	return k
}

// echoUpstream answers a message with a task and a message that carry the contextId it received, the way the runtime does.
func (r *rig) echo(w http.ResponseWriter, req *http.Request) {
	b := r.lastBody()
	var in struct {
		Params struct {
			Message struct {
				ContextID string `json:"contextId"`
				TaskID    string `json:"taskId"`
			} `json:"message"`
		} `json:"params"`
	}
	_ = json.Unmarshal(b, &in)
	out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "result": map[string]any{"task": map[string]any{
		"id": "task-1", "contextId": in.Params.Message.ContextID,
		"status":  map[string]any{"state": "TASK_STATE_COMPLETED"},
		"history": []any{map[string]any{"messageId": "m2", "taskId": "task-1", "contextId": in.Params.Message.ContextID, "role": "ROLE_AGENT"}},
	}}})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}

func sentContext(t *testing.T, c seen) string {
	t.Helper()
	var in struct {
		Params struct {
			Message struct {
				ContextID string `json:"contextId"`
			} `json:"message"`
		} `json:"params"`
	}
	if err := json.Unmarshal(c.Body, &in); err != nil {
		t.Fatalf("upstream body: %v", err)
	}
	return in.Params.Message.ContextID
}

func clientContext(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		Result struct {
			Task struct {
				ContextID string `json:"contextId"`
				ID        string `json:"id"`
			} `json:"task"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("answer: %v: %s", err, body)
	}
	return out.Result.Task.ContextID
}

func userHdr(u string) map[string]string { return map[string]string{"X-User-Id": u} }

func TestConversationIsBoundToCallerAndUser(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("shared"))
	r.do("POST", agentPath, tokBridge, userHdr("telegram:2"), msg("shared"))
	r.do("POST", agentPath, tokBridgeMem, userHdr("telegram:1"), msg("shared"))
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("shared"))
	c := r.upstreamCalls()
	got := []string{sentContext(t, c[0]), sentContext(t, c[1]), sentContext(t, c[2]), sentContext(t, c[3])}
	if got[0] != got[3] {
		t.Errorf("the same caller and user must continue one conversation: %q vs %q", got[0], got[3])
	}
	for i := 0; i < 3; i++ {
		for j := i + 1; j < 3; j++ {
			if got[i] == got[j] {
				t.Errorf("conversations %d and %d reach the runtime under one id %q", i, j, got[i])
			}
		}
	}
	for _, g := range got {
		if g == "shared" {
			t.Errorf("the client's id reached the runtime as it is")
		}
	}
}

func TestConversationContinuesOnAnotherReplicaWithTheSameKey(t *testing.T) {
	a := newRig(t, func(o *Options) { o.UserKey = keyOf('a') })
	b := newRig(t, func(o *Options) { o.UserKey = keyOf('a') })
	c := newRig(t, func(o *Options) { o.UserKey = keyOf('b') })
	for _, r := range []*rig{a, b, c} {
		r.handle = r.echo
		r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	}
	ia, ib, ic := sentContext(t, a.upstreamCalls()[0]), sentContext(t, b.upstreamCalls()[0]), sentContext(t, c.upstreamCalls()[0])
	if ia != ib {
		t.Errorf("two replicas with one key must derive one id: %q vs %q", ia, ib)
	}
	if ia == ic {
		t.Errorf("another key must derive another id")
	}
}

func TestClientSeesItsOwnContextIDInTheAnswer(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	if got := clientContext(t, body); got != "chat-9" {
		t.Fatalf("answer contextId = %q, want the client's own id\n%s", got, body)
	}
	var out map[string]any
	_ = json.Unmarshal([]byte(body), &out)
	hist := out["result"].(map[string]any)["task"].(map[string]any)["history"].([]any)[0].(map[string]any)
	if hist["contextId"] != "chat-9" {
		t.Errorf("a nested message keeps the upstream id: %v", hist["contextId"])
	}
	if strings.Contains(body, "chat-9.") {
		t.Errorf("a derived id leaks in the answer: %s", body)
	}
}

func TestMessageWithoutContextIDGetsOneThatContinues(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	first := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}]}}}`
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first)
	ctx := clientContext(t, body)
	if ctx == "" {
		t.Fatalf("the client must get a conversation id to continue with: %s", body)
	}
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg(ctx))
	r.do("POST", agentPath, tokBridge, userHdr("telegram:2"), msg(ctx))
	c := r.upstreamCalls()
	if sentContext(t, c[0]) == "" {
		t.Fatal("the runtime got no conversation id")
	}
	if sentContext(t, c[0]) != sentContext(t, c[1]) {
		t.Errorf("the id the client was given does not continue the conversation")
	}
	if sentContext(t, c[1]) == sentContext(t, c[2]) {
		t.Errorf("another user continues the first user's conversation with its id")
	}
	// a second first message must not repeat the id
	_, body2 := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first)
	if clientContext(t, body2) == ctx {
		t.Errorf("two new conversations got the same id")
	}
}

func TestTaskIDsAreBoundToCallerAndUser(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("c1"))
	var out struct {
		Result struct{ Task struct{ ID string } }
	}
	_ = json.Unmarshal([]byte(body), &out)
	tid := out.Result.Task.ID
	if tid == "" || tid == "task-1" || !strings.HasPrefix(tid, "task-1.") {
		t.Fatalf("the client gets a task id bound to it, got %q", tid)
	}
	with := func(id string) string {
		return `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","contextId":"c1","taskId":"` + id + `","parts":[]}}}`
	}
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), with(tid)); resp.StatusCode != 200 {
		t.Fatalf("own task id: %d", resp.StatusCode)
	}
	if got := r.upstreamCalls(); len(got) != 2 || !strings.Contains(string(got[1].Body), `"taskId":"task-1"`) {
		t.Errorf("the runtime must get its own task id back: %s", got[len(got)-1].Body)
	}
	n := len(r.upstreamCalls())
	for name, c := range map[string]struct{ tok, user, id string }{
		"another user":      {tokBridge, "telegram:2", tid},
		"another caller":    {tokBridgeMem, "telegram:1", tid},
		"an unbound id":     {tokBridge, "telegram:1", "task-1"},
		"a forged tag":      {tokBridge, "telegram:1", "task-1." + strings.Repeat("0", 24)},
		"a tag of any size": {tokBridge, "telegram:1", "task-1.x"},
	} {
		if resp, _ := r.do("POST", agentPath, c.tok, userHdr(c.user), with(c.id)); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	if len(r.upstreamCalls()) != n {
		t.Errorf("a refused task id reached the runtime")
	}
	r.waitLines(int(r.sent.Load()))
	var seenReason bool
	for _, l := range r.auditLines() {
		if l["reason"] == "task" {
			seenReason = true
		}
	}
	if !seenReason {
		t.Errorf("no audit line with reason task")
	}
}

func TestReferenceTaskIDsAreBound(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","contextId":"c1","referenceTaskIds":["task-9"],"parts":[]}}}`
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 403 {
		t.Fatalf("an unbound reference task id: %d", resp.StatusCode)
	}
}

func TestTaskMethodsTakeBoundIDsOnly(t *testing.T) {
	r := newRig(t, nil)
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		io.Copy(io.Discard, req.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jsonrpc":"2.0","id":"1","result":{"id":"task-1","contextId":"up","status":{"state":"TASK_STATE_WORKING"}}}`)
	}
	get := func(id string) string {
		return `{"jsonrpc":"2.0","id":"1","method":"GetTask","params":{"id":"` + id + `"}}`
	}
	// the id the client holds comes from an answer of the gate
	r.handle = r.echo
	_, body := r.do("POST", agentPath, tokReader, userHdr("telegram:1"), msg("c1"))
	var out struct {
		Result struct{ Task struct{ ID string } }
	}
	_ = json.Unmarshal([]byte(body), &out)
	tid := out.Result.Task.ID
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		io.Copy(io.Discard, req.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"jsonrpc":"2.0","id":"1","result":{"id":"task-1","contextId":"up","status":{"state":"TASK_STATE_WORKING"}}}`)
	}
	resp, ans := r.do("POST", agentPath, tokReader, userHdr("telegram:1"), get(tid))
	if resp.StatusCode != 200 {
		t.Fatalf("own task: %d", resp.StatusCode)
	}
	c := r.upstreamCalls()
	if !strings.Contains(string(c[len(c)-1].Body), `"id":"task-1"`) {
		t.Errorf("the runtime must get its own id: %s", c[len(c)-1].Body)
	}
	if !strings.Contains(ans, `"id":"task-1.`) {
		t.Errorf("the task in the answer must carry the bound id: %s", ans)
	}
	n := len(r.upstreamCalls())
	for name, c := range map[string]struct{ user, id string }{
		"another user": {"telegram:2", tid},
		"unbound id":   {"telegram:1", "task-1"},
	} {
		if resp, _ := r.do("POST", agentPath, tokReader, userHdr(c.user), get(c.id)); resp.StatusCode != 403 {
			t.Errorf("GetTask, %s: %d", name, resp.StatusCode)
		}
	}
	for name, b := range map[string]string{
		"extra name key":  `{"jsonrpc":"2.0","id":"1","method":"GetTask","params":{"id":"` + tid + `","name":"tasks/task-1"}}`,
		"no id":           `{"jsonrpc":"2.0","id":"1","method":"GetTask","params":{}}`,
		"CancelTask name": `{"jsonrpc":"2.0","id":"1","method":"CancelTask","params":{"name":"tasks/task-1"}}`,
	} {
		if resp, _ := r.do("POST", agentPath, tokReader, userHdr("telegram:1"), b); resp.StatusCode != 403 {
			t.Errorf("%s: %d", name, resp.StatusCode)
		}
	}
	if len(r.upstreamCalls()) != n {
		t.Errorf("a refused task call reached the runtime")
	}
}

func TestStreamedEventsAreMappedBackOneByOne(t *testing.T) {
	r := newRig(t, nil)
	release := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(release) }) }
	defer open() // a failed check must not leave the upstream handler waiting
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		b := r.lastBody()
		var in struct {
			Params struct{ Message struct{ ContextID string } }
		}
		_ = json.Unmarshal(b, &in)
		c := in.Params.Message.ContextID
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		io.WriteString(w, `data: {"jsonrpc":"2.0","id":"1","result":{"task":{"id":"task-1","contextId":"`+c+`","status":{"state":"TASK_STATE_WORKING"}}}}`+"\n\n")
		w.(http.Flusher).Flush()
		<-release
		io.WriteString(w, ": keep-alive\n")
		io.WriteString(w, `data: {"jsonrpc":"2.0","id":"1","result":{"statusUpdate":{"taskId":"task-1","contextId":"`+c+`","status":{"state":"TASK_STATE_COMPLETED"}}}}`+"\n\n")
		w.(http.Flusher).Flush()
	}
	body := strings.Replace(msg("chat-9"), `"SendMessage"`, `"SendStreamingMessage"`, 1)
	req, _ := http.NewRequest("POST", r.srv.URL+agentPath, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+tokBridge)
	req.Header.Set("X-User-Id", "telegram:1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	rd := bufio.NewReader(resp.Body)
	got := make(chan string, 1)
	go func() { l, _ := rd.ReadString('\n'); got <- l }()
	select {
	case l := <-got:
		if !strings.Contains(l, `"contextId":"chat-9"`) || strings.Contains(l, "chat-9.") {
			t.Fatalf("first event not mapped back: %q", l)
		}
		if !strings.Contains(l, `"id":"task-1.`) {
			t.Errorf("task id of the first event not bound: %q", l)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first event not delivered before the stream ended: the rewrite buffers")
	}
	open()
	rest, _ := io.ReadAll(rd)
	if !strings.Contains(string(rest), `"contextId":"chat-9"`) || strings.Contains(string(rest), "chat-9.") {
		t.Errorf("second event not mapped back: %q", rest)
	}
	if !strings.Contains(string(rest), `"taskId":"task-1.`) {
		t.Errorf("task id of the second event not bound: %q", rest)
	}
	if !strings.Contains(string(rest), ": keep-alive") {
		t.Errorf("a comment line must pass: %q", rest)
	}
}

func TestRESTRouteIsBoundToo(t *testing.T) {
	r := newRig(t, nil)
	r.do("POST", agentPath+"/message:send", tokBridge, userHdr("telegram:1"), `{"message":{"messageId":"m","contextId":"chat-9","parts":[]}}`)
	r.do("POST", agentPath+"/message:send", tokBridge, userHdr("telegram:2"), `{"message":{"messageId":"m","contextId":"chat-9","parts":[]}}`)
	c := r.upstreamCalls()
	var a, b struct{ Message struct{ ContextID string } }
	_ = json.Unmarshal(c[0].Body, &a)
	_ = json.Unmarshal(c[1].Body, &b)
	if a.Message.ContextID == "" || a.Message.ContextID == "chat-9" || a.Message.ContextID == b.Message.ContextID {
		t.Fatalf("REST route: %q and %q", a.Message.ContextID, b.Message.ContextID)
	}
}

func TestBodyThatCannotBeReadWholeIsRefusedOnTheRESTRoute(t *testing.T) {
	r := newRig(t, func(o *Options) { o.SniffBytes = 64 })
	body := `{"message":{"parts":[{"text":"` + strings.Repeat("y", 500) + `"}],"contextId":"late"}}`
	resp, _ := r.do("POST", agentPath+"/message:send", tokBridge, userHdr("telegram:1"), body)
	if resp.StatusCode != 413 {
		t.Fatalf("status %d, want 413", resp.StatusCode)
	}
	if len(r.upstreamCalls()) != 0 {
		t.Fatal("a body the gate could not bind reached the runtime")
	}
}

func TestOddContextIDsAreRefused(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	for name, ctx := range map[string]string{
		"a space":     `a b`,
		"a quote":     `a\"b`,
		"too long":    strings.Repeat("a", 129),
		"a slash":     `a/b`,
		"a non-ascii": `é`,
	} {
		if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg(ctx)); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	for name, body := range map[string]string{
		"not a string":       `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":7,"parts":[]}}}`,
		"null":               `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":null,"parts":[]}}}`,
		"two spellings":      `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"a","ContextId":"b","parts":[]}}}`,
		"two params":         `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"a"}},"Params":{"message":{"contextId":"b"}}}`,
		"message not an obj": `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":"x"}}`,
		"no params":          `{"jsonrpc":"2.0","id":"1","method":"SendMessage"}`,
	} {
		if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	if n := len(r.upstreamCalls()); n != 0 {
		t.Errorf("%d refused bodies reached the runtime", n)
	}
}

func TestCompressedRequestBodyIsRefusedAndEncodingIsNotAsked(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	h := userHdr("telegram:1")
	h["Content-Encoding"] = "gzip"
	if resp, _ := r.do("POST", agentPath, tokBridge, h, msg("c")); resp.StatusCode != 403 {
		t.Errorf("compressed body: %d", resp.StatusCode)
	}
	h = userHdr("telegram:1")
	h["Accept-Encoding"] = "br, gzip"
	r.do("POST", agentPath, tokBridge, h, msg("c"))
	c := r.upstreamCalls()
	if got := c[len(c)-1].Header.Get("Accept-Encoding"); strings.Contains(got, "br") {
		t.Errorf("the client's Accept-Encoding reaches the runtime: %q", got)
	}
}

func TestAnswerThatIsNotOursPassesAndForeignIDsStay(t *testing.T) {
	r := newRig(t, nil)
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		io.Copy(io.Discard, req.Body)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":{"task":{"id":"t","contextId":"someone-elses-id"}}}`)
	}
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("c"))
	if !strings.Contains(body, `"contextId":"someone-elses-id"`) {
		t.Errorf("an id that was not derived by the gate is left alone: %s", body)
	}
}

func TestAuditLineKeepsTheClientsContextID(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	if got := r.auditLines()[0]["context_id"]; got != "chat-9" {
		t.Fatalf("context_id = %v", got)
	}
}

func TestAuditLineNamesTheIDTheRuntimeHolds(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	l := r.auditLines()[0]
	if l["session_id"] != sentContext(t, r.upstreamCalls()[0]) || l["context_id"] != "chat-9" {
		t.Fatalf("audit line: %v", l)
	}
}

func TestPlainTextNeverReachesTheAuditLogDuringARewrite(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	r.waitLines(1)
	if strings.Contains(r.audit.String(), canary) {
		t.Fatal("message text in the audit line")
	}
}

func TestTagDerivationIsStableAndUnambiguous(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	// pinned: replicas of different versions must derive the same id, so a change here is a change of every conversation id
	if got := b.bind(kindContext, "chat-9"); got != "chat-9.760d4378c2fcc71ba3db6a1a" {
		t.Errorf("derived id changed: %s", got)
	}
	x := (&binder{key: keyOf('a'), caller: "a", user: "b:c"}).bind(kindContext, "x")
	y := (&binder{key: keyOf('a'), caller: "a:b", user: "c"}).bind(kindContext, "x")
	if x == y {
		t.Error("caller and user run together")
	}
	if b.bind(kindContext, "x") == b.bind(kindTask, "x") {
		t.Error("a task id and a conversation id of one value share a tag")
	}
	if id, ok := b.unbind(kindContext, b.bind(kindContext, "x")); !ok || id != "x" {
		t.Errorf("round trip: %q %v", id, ok)
	}
	for _, s := range []string{"", ".", "x", "x.", ".x", "x." + strings.Repeat("0", 24), "x" + strings.Repeat("0", 25)} {
		if _, ok := b.unbind(kindContext, s); ok {
			t.Errorf("%q verifies", s)
		}
	}
	if keyOf('a').conv == nil || string(keyOf('a').conv) == string(keyOf('a').sub) {
		t.Error("the conversation key must differ from the audit hash key")
	}
}

func TestAbsentKeyWorksOnOneProcessOnly(t *testing.T) {
	a := newRig(t, func(o *Options) { o.UserKey = nil })
	b := newRig(t, func(o *Options) { o.UserKey = nil })
	for _, r := range []*rig{a, b} {
		r.handle = r.echo
		_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
		if clientContext(t, body) != "chat-9" {
			t.Fatalf("the client sees its own id: %s", body)
		}
		r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
		if sentContext(t, r.upstreamCalls()[0]) != sentContext(t, r.upstreamCalls()[1]) {
			t.Fatal("one process does not continue its own conversation")
		}
	}
	if sentContext(t, a.upstreamCalls()[0]) == sentContext(t, b.upstreamCalls()[0]) {
		t.Error("two processes without a shared key derive one id")
	}
}

func TestContainerAgentAnswerThatIsEncodedIsNotForwardedUnrewritten(t *testing.T) {
	fn := &fakeNet{hdr: http.Header{"Content-Encoding": {"gzip"}}}
	r, _ := routedRig(t, `{"container":["kagent/echo-go"]}`, fn, nil)
	resp, _ := r.do("POST", "/agents/kagent/echo-go", tokBridge, nil, msg("c1"))
	if resp.StatusCode != 502 {
		t.Fatalf("status %d, want 502: an answer the gate cannot read is not passed on", resp.StatusCode)
	}
}

func TestContainerAgentAnswerIsMappedBackToo(t *testing.T) {
	fn := &fakeNet{reply: func(*http.Request) (int, string) {
		return 200, `{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t9","contextId":"c1","status":{"state":"TASK_STATE_COMPLETED"}}}}`
	}}
	r, _ := routedRig(t, `{"container":["kagent/echo-go"]}`, fn, nil)
	resp, body := r.do("POST", "/agents/kagent/echo-go", tokBridge, nil, msg("c1"))
	if resp.StatusCode != 200 || !strings.Contains(body, `"id":"t9.`) {
		t.Fatalf("status %d: the task id of a container agent is bound too: %s", resp.StatusCode, body)
	}
	if got := resp.Header.Get("Content-Length"); got == "" || got != fmt.Sprint(len(body)) {
		t.Errorf("Content-Length %q does not match the rewritten body of %d bytes", got, len(body))
	}
}
