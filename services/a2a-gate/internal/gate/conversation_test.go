package gate

import (
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The conversation id a client uses is never passed to the runtime as it is. The gate derives the id the runtime sees from the
// caller, the user and the client's id, with the shared key. Answers are not changed.

func keyOf(c byte) *UserKey {
	k, _ := NewUserKey([]byte(strings.Repeat(string(c), 32)))
	return k
}

// echo answers a message with a task that carries the contextId the runtime received, the way the runtime does.
func (r *rig) echo(w http.ResponseWriter, req *http.Request) {
	c := r.upstreamCalls()
	b := c[len(c)-1].Body
	var in struct {
		Params struct {
			Message struct {
				ContextID string `json:"contextId"`
			} `json:"message"`
		} `json:"params"`
	}
	_ = json.Unmarshal(b, &in)
	out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "result": map[string]any{"task": map[string]any{
		"id": "task-1", "contextId": in.Params.Message.ContextID, "status": map[string]any{"state": "TASK_STATE_COMPLETED"},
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

func answerContext(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		Result struct{ Task struct{ ContextID string } }
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("answer: %v: %s", err, body)
	}
	return out.Result.Task.ContextID
}

func TestConversationIsBoundToCallerAndUser(t *testing.T) {
	r := newRig(t, nil)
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
		if g == "shared" || !strings.HasPrefix(g, "shared.") {
			t.Errorf("the runtime got %q", g)
		}
	}
}

func TestConversationContinuesOnAnotherReplicaWithTheSameKey(t *testing.T) {
	a := newRig(t, func(o *Options) { o.UserKey = keyOf('a') })
	b := newRig(t, func(o *Options) { o.UserKey = keyOf('a') })
	c := newRig(t, func(o *Options) { o.UserKey = keyOf('b') })
	for _, r := range []*rig{a, b, c} {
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

func TestTheIDInTheAnswerIsTheBoundOneAndComesBackAsItIs(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	bound := answerContext(t, body)
	if !strings.HasPrefix(bound, "chat-9.") || len(bound) != len("chat-9.")+24 {
		t.Fatalf("the answer is not changed: the client gets the bound id from the runtime, got %q", bound)
	}
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg(bound))
	c := r.upstreamCalls()
	if sentContext(t, c[1]) != bound || sentContext(t, c[0]) != bound {
		t.Fatalf("the bound id does not come back as it is: %q then %q", sentContext(t, c[0]), sentContext(t, c[1]))
	}
	// another user, or another caller, who sends that bound id gets a conversation of their own, and never the first one's
	r.do("POST", agentPath, tokBridge, userHdr("telegram:2"), msg(bound))
	r.do("POST", agentPath, tokBridgeMem, userHdr("telegram:1"), msg(bound))
	c = r.upstreamCalls()
	for i := 2; i < 4; i++ {
		got := sentContext(t, c[i])
		if got == bound || !strings.HasPrefix(got, "chat-9.") || len(got) != len(bound) {
			t.Errorf("a bound id of another caller or user: the runtime got %q, the owner's id is %q", got, bound)
		}
	}
	if sentContext(t, c[2]) == sentContext(t, c[3]) {
		t.Errorf("two other pairs share one conversation")
	}
}

func TestMessageWithoutContextIDGetsABoundOneFromTheFirstTurn(t *testing.T) {
	r := newRig(t, nil)
	r.handle = r.echo
	first := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}]}}}`
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first)
	ctx := answerContext(t, body)
	raw := strings.SplitN(ctx, ".", 2)[0]
	if len(raw) != 32 || len(ctx) != 32+1+24 {
		t.Fatalf("the runtime must get a gate-made bound id, got %q", ctx)
	}
	// the gate made it for this caller and user: another one cannot continue it, even on the first turn
	r.do("POST", agentPath, tokBridge, userHdr("telegram:2"), msg(ctx))
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg(ctx))
	c := r.upstreamCalls()
	if sentContext(t, c[1]) == ctx {
		t.Errorf("another user continues the first user's conversation")
	}
	if sentContext(t, c[2]) != ctx {
		t.Errorf("the owner does not continue it: %q", sentContext(t, c[2]))
	}
	_, body2 := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first)
	if answerContext(t, body2) == ctx {
		t.Errorf("two new conversations got the same id")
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
	if resp, _ := r.do("POST", agentPath+"/message:send", tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 413 {
		t.Fatalf("status %d, want 413", resp.StatusCode)
	}
	if len(r.upstreamCalls()) != 0 {
		t.Fatal("a body the gate could not bind reached the runtime")
	}
}

func TestOddMessagesAreRefused(t *testing.T) {
	r := newRig(t, nil)
	for name, ctx := range map[string]string{
		"a space":                 `a b`,
		"a quote":                 `a\"b`,
		"longer than a client id": strings.Repeat("a", 129),
		"a slash":                 `a/b`,
		"a non-ascii character":   `é`,
	} {
		if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg(ctx)); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	for name, body := range map[string]string{
		"not a string":         `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":7,"parts":[]}}}`,
		"null":                 `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":null,"parts":[]}}}`,
		"two spellings":        `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"a","ContextId":"b","parts":[]}}}`,
		"snake case twice":     `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"a","context_id":"b","parts":[]}}}`,
		"two params":           `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"a"}},"Params":{"message":{"contextId":"b"}}}`,
		"message not an obj":   `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":"x"}}`,
		"no params":            `{"jsonrpc":"2.0","id":"1","method":"SendMessage"}`,
		"long s in a name":     "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"params\":{\"message\":{\"contextId\":\"a\",\"taſkId\":\"raw\"}}}",
		"kelvin sign":          "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"params\":{\"message\":{\"K\":\"x\",\"contextId\":\"a\"}}}",
		"long s in params":     "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"params\":{\"message\":{\"contextId\":\"a\"},\"metadata\":1,\"paramſ\":{}}}",
		"non-ascii at the top": "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"ſ\":1,\"params\":{\"message\":{\"contextId\":\"a\"}}}",
	} {
		if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	if n := len(r.upstreamCalls()); n != 0 {
		t.Errorf("%d refused bodies reached the runtime", n)
	}
}

func TestCompressedMessageIsRefused(t *testing.T) {
	r := newRig(t, nil)
	h := userHdr("telegram:1")
	h["Content-Encoding"] = "gzip"
	if resp, _ := r.do("POST", agentPath, tokBridge, h, msg("c")); resp.StatusCode != 403 {
		t.Errorf("compressed body: %d", resp.StatusCode)
	}
}

func TestMethodsThatCarryNoMessageAreForwardedUnchanged(t *testing.T) {
	r := newRig(t, nil)
	body := `{"id":"1","jsonrpc":"2.0",  "method":"GetTask","params":{"id":"task-1","ſ":1}}`
	if resp, _ := r.do("POST", agentPath, keyKourier, nil, body); resp.StatusCode != 200 {
		t.Fatalf("GetTask for a caller whose rule allows it: %d", resp.StatusCode)
	}
	if got := string(r.upstreamCalls()[0].Body); got != body {
		t.Fatalf("a task method must reach the runtime byte for byte: %s", got)
	}
}

func TestAnswersAndStreamsAreNotChanged(t *testing.T) {
	r := newRig(t, nil)
	const ans = `{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t",  "contextId":"x.y","status":{"state":"S"}}}}` + "\n"
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, ans)
	}
	if _, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("c")); body != ans {
		t.Fatalf("answer changed: %q", body)
	}
	const sse = "data: {\"a\": 1,  \"contextId\":\"x\"}\n\n: keep\n"
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse)
	}
	if _, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), strings.Replace(msg("c"), "SendMessage", "SendStreamingMessage", 1)); body != sse {
		t.Fatalf("stream changed: %q", body)
	}
}

// A 15 MiB answer passes through the gate with a small, fixed amount of memory: the gate reads no answer whole.
func TestLargeAnswerNeedsNoMemoryInTheGate(t *testing.T) {
	r := newRig(t, nil)
	const size = 15 << 20
	chunk := []byte(strings.Repeat("a", 32<<10))
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":{"task":{"contextId":"c","artifacts":[{"parts":[{"text":"`)
		for n := 0; n < size; n += len(chunk) {
			w.Write(chunk)
		}
		io.WriteString(w, `"}]}]}}}`)
	}
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	var peak atomic.Uint64
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		var m runtime.MemStats
		for {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > peak.Load() {
				peak.Store(m.HeapAlloc)
			}
			select {
			case <-time.After(5 * time.Millisecond):
			case <-stop:
				return
			}
		}
	}()
	t.Cleanup(func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
		<-stopped
	})
	req, _ := http.NewRequest("POST", r.srv.URL+agentPath, strings.NewReader(msg("c")))
	req.Header.Set("Authorization", "Bearer "+tokBridge)
	req.Header.Set("X-User-Id", "telegram:1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	close(stop)
	<-stopped
	if n < size {
		t.Fatalf("answer was %d bytes", n)
	}
	// the sampler runs in this test process, with the fake runtime and the client: a decode of the answer would need several times its size
	if grew := int64(peak.Load()) - int64(base.HeapAlloc); grew > 8<<20 {
		t.Fatalf("heap grew by %d MiB for a %d MiB answer", grew>>20, size>>20)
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
		r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
		r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
		if sentContext(t, r.upstreamCalls()[0]) != sentContext(t, r.upstreamCalls()[1]) {
			t.Fatal("one process does not continue its own conversation")
		}
	}
	if sentContext(t, a.upstreamCalls()[0]) == sentContext(t, b.upstreamCalls()[0]) {
		t.Error("two processes without a shared key derive one id")
	}
}

func TestAuditLineNamesBothIDs(t *testing.T) {
	r := newRig(t, nil)
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	l := r.auditLines()[0]
	if l["session_id"] != sentContext(t, r.upstreamCalls()[0]) || l["context_id"] != "chat-9" {
		t.Fatalf("audit line: %v", l)
	}
	if strings.Contains(r.audit.String(), canary) {
		t.Fatal("message text in the audit line")
	}
}

// ---- ids that came from another key: the id does not grow ----

func TestAnIdFromAnotherKeyDoesNotGrow(t *testing.T) {
	a := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	b := &binder{key: keyOf('b'), caller: "bridge", user: "telegram:1"}
	id := "chat-9"
	var lens []int
	for hop := 0; hop < 10; hop++ {
		who := a
		if hop%2 == 1 {
			who = b
		}
		next, err := who.boundForm(id)
		if err != nil {
			t.Fatalf("hop %d: %v", hop, err)
		}
		id = next
		lens = append(lens, len(id))
		if !strings.HasPrefix(id, "chat-9.") || len(id) != len("chat-9.")+24 {
			t.Fatalf("hop %d: %q", hop, id)
		}
	}
	// the sender that holds the key the id carries gets it back as it is
	if again, _ := b.boundForm(id); again != id {
		t.Errorf("an id with the sender's own tag changed: %q -> %q", id, again)
	}
}

func TestAlternatingKeysOnTheWireStayContinuable(t *testing.T) {
	ra := newRig(t, func(o *Options) { o.UserKey = keyOf('a') })
	rb := newRig(t, func(o *Options) { o.UserKey = keyOf('b') })
	ctx := "chat-9"
	for hop := 0; hop < 10; hop++ {
		r := ra
		if hop%2 == 1 {
			r = rb
		}
		r.handle = r.echo
		resp, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg(ctx))
		if resp.StatusCode != 200 {
			t.Fatalf("hop %d: status %d", hop, resp.StatusCode)
		}
		ctx = answerContext(t, body)
		if len(ctx) != len("chat-9.")+24 {
			t.Fatalf("hop %d: id %q", hop, ctx)
		}
	}
	// once the keys agree again, the conversation goes on with the id in hand
	rc := newRig(t, func(o *Options) { o.UserKey = keyOf('a') })
	rd := newRig(t, func(o *Options) { o.UserKey = keyOf('a') })
	rc.handle = rc.echo
	_, body := rc.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("chat-9"))
	held := answerContext(t, body)
	rd.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg(held))
	if sentContext(t, rd.upstreamCalls()[0]) != held {
		t.Errorf("a replica with the same key does not continue: %q vs %q", sentContext(t, rd.upstreamCalls()[0]), held)
	}
}

func TestAnotherSendersBoundIDNeverProducesTheOwnersID(t *testing.T) {
	owner := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	ownerID := owner.bind(kindContext, "chat-9")
	for name, other := range map[string]*binder{
		"another user":   {key: keyOf('a'), caller: "bridge", user: "telegram:2"},
		"another caller": {key: keyOf('a'), caller: "bridge-mem", user: "telegram:1"},
		"another key":    {key: keyOf('b'), caller: "bridge", user: "telegram:1"},
	} {
		got, err := other.boundForm(ownerID)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got == ownerID {
			t.Errorf("%s: the owner's id is reachable", name)
		}
		if _, ok := owner.unbind(kindContext, got); ok {
			t.Errorf("%s: the result verifies for the owner", name)
		}
	}
}

// ---- task ids inside a message ----

func TestAMessageThatCarriesATaskIDIsRefusedUnlessTheRuleAllowsIt(t *testing.T) {
	r := newRig(t, nil)
	for name, extra := range map[string]string{
		"taskId":           `"taskId":"t-1"`,
		"referenceTaskIds": `"referenceTaskIds":["t-1"]`,
		"snake case":       `"task_id":"t-1"`,
		"other case":       `"TaskID":"t-1"`,
	} {
		body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","contextId":"c",` + extra + `,"parts":[]}}}`
		if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	if len(r.upstreamCalls()) != 0 {
		t.Fatal("a message with a task id reached the runtime")
	}
	l := r.auditLines()
	if l[0]["reason"] != "task" {
		t.Errorf("audit reason = %v", l[0]["reason"])
	}
	// a rule with taskIds: true lets it through
	body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","contextId":"c","taskId":"t-1","parts":[]}}}`
	if resp, _ := r.do("POST", agentPath, tokTasks, userHdr("telegram:1"), body); resp.StatusCode != 200 {
		t.Fatalf("a caller whose rule allows task ids: %d", resp.StatusCode)
	}
	if !strings.Contains(string(r.upstreamCalls()[0].Body), `"taskId":"t-1"`) {
		t.Errorf("the task id is forwarded as it is: %s", r.upstreamCalls()[0].Body)
	}
}

// ---- shapes ----

func TestABatchIsRefused(t *testing.T) {
	r := newRig(t, nil)
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), "["+msg("c")+","+msg("d")+"]"); resp.StatusCode != 403 {
		t.Fatalf("a batch: %d", resp.StatusCode)
	}
	if len(r.upstreamCalls()) != 0 {
		t.Fatal("a batch reached the runtime")
	}
}

func TestAChunkedRESTBodyOverTheWindowIsRefused(t *testing.T) {
	r := newRig(t, func(o *Options) { o.SniffBytes = 64 })
	body := `{"message":{"parts":[{"text":"` + strings.Repeat("y", 500) + `"}],"contextId":"late"}}`
	req, _ := http.NewRequest("POST", r.srv.URL+agentPath+"/message:send", io.NopCloser(strings.NewReader(body))) // unknown length: chunked
	req.Header.Set("Authorization", "Bearer "+tokBridge)
	req.Header.Set("X-User-Id", "telegram:1")
	resp, err := testClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 413 || len(r.upstreamCalls()) != 0 {
		t.Fatalf("status %d, upstream calls %d", resp.StatusCode, len(r.upstreamCalls()))
	}
}

func TestAnExactDuplicateContextIDMemberReachesTheRuntimeOnce(t *testing.T) {
	r := newRig(t, nil)
	body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"first","contextId":"second","parts":[]}}}`
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	got := string(r.upstreamCalls()[0].Body)
	if strings.Count(got, "contextId") != 1 || strings.Contains(got, "first") || !strings.Contains(got, `"second.`) {
		t.Fatalf("the runtime must see one member, bound: %s", got)
	}
}

// ---- cost of the rewrite ----

// worstBody is a JSON-RPC message of about n bytes whose bulk is a shape that is costly to decode into generic values.
func worstBody(n int, filler string) string {
	return `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"c","messageId":"m","parts":[],"metadata":{"x":[` +
		strings.Repeat(filler+",", n/(len(filler)+1)) + filler + `]}}}}`
}

func TestTheRewriteAllocatesASmallMultipleOfTheBody(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	for _, window := range []int{64 << 10, 256 << 10} {
		for _, filler := range []string{"0", "{}", "[]", `"a"`} {
			body := []byte(worstBody(window-200, filler))
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			out, _, err := b.rewriteRequest(body, routeRPC, "SendMessage")
			runtime.ReadMemStats(&after)
			if err != nil {
				t.Fatalf("%d %s: %v", window, filler, err)
			}
			if len(out) < len(body)-64 {
				t.Fatalf("the metadata is kept as it is: %d -> %d bytes", len(body), len(out))
			}
			if grew := after.TotalAlloc - before.TotalAlloc; grew > uint64(16*len(body)) {
				t.Errorf("window %d, filler %s: allocated %d bytes for a body of %d (more than 16 times; measured about 11 to 14 times)", window, filler, grew, len(body))
			}
		}
	}
}
