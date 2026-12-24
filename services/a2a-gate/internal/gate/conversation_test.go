package gate

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The conversation id a client uses is not the one the runtime holds (ADR 0006, Amendment 3). The runtime accepts a UUID that
// it issued and nothing else, so the gate enciphers the runtime's id on the way out and deciphers it on the way in. The fake
// runtime below enforces that rule, so a form the real runtime would refuse fails here, offline.

func keyOf(c byte) *UserKey {
	k, _ := NewUserKey([]byte(strings.Repeat(string(c), 32)))
	return k
}

var (
	canonicalUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	// the forms the runtime's UUID parser reads: canonical, urn:uuid:, braces, 32 hex digits
	runtimeUUIDForms = regexp.MustCompile(`^(urn:uuid:)?[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$|^\{[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\}$|^[0-9a-fA-F]{32}$`)
)

// newV7 makes an id the way the runtime does: a UUID of version 7.
func newV7() string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	u[6] = u[6]&0x0f | 0x70
	u[8] = u[8]&0x3f | 0x80
	var out [36]byte
	putUUID(out[:], u)
	return string(out[:])
}

// kagentFake answers like kagent 1.0.1 does for an id: the id must parse as a UUID ("Session identifier is invalid", -32600),
// and it must be a session the runtime made ("session not found", -32001). A message without an id makes a session. The
// answer carries the id in its normal (canonical, lower case) form.
type kagentFake struct {
	mu       sync.Mutex
	sessions map[string]int // id -> turns
	refused  []string
	next     []string // ids for the next new sessions, in order; a random version 7 id when empty
}

func newKagentFake() *kagentFake { return &kagentFake{sessions: map[string]int{}} }

func (k *kagentFake) sessionCount() int { k.mu.Lock(); defer k.mu.Unlock(); return len(k.sessions) }

func (k *kagentFake) turns(id string) int { k.mu.Lock(); defer k.mu.Unlock(); return k.sessions[id] }

func rpcErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","error":{"code":` + itoa(code) + `,"message":"` + msg + `"}}`))
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func (k *kagentFake) handle(w http.ResponseWriter, req *http.Request, body []byte) {
	var in struct {
		Method string `json:"method"`
		Params struct {
			Message struct {
				ContextID *string         `json:"contextId"`
				Parts     json.RawMessage `json:"parts"`
				Metadata  json.RawMessage `json:"metadata"`
			} `json:"message"`
		} `json:"params"`
		Message struct {
			ContextID *string         `json:"contextId"`
			Parts     json.RawMessage `json:"parts"`
			Metadata  json.RawMessage `json:"metadata"`
		} `json:"message"`
	}
	_ = json.Unmarshal(body, &in)
	// the runtime echoes what the user sent: the parts and the metadata go into the history and into an artifact, as A2A servers do
	parts, meta := in.Params.Message.Parts, in.Params.Message.Metadata
	if parts == nil {
		parts, meta = in.Message.Parts, in.Message.Metadata
	}
	if parts == nil {
		parts = json.RawMessage(`[]`)
	}
	if meta == nil {
		meta = json.RawMessage(`null`)
	}
	ctx := in.Params.Message.ContextID
	if ctx == nil {
		ctx = in.Message.ContextID
	}
	var id string
	k.mu.Lock()
	if ctx == nil || *ctx == "" {
		id = newV7()
		if len(k.next) > 0 {
			id, k.next = k.next[0], k.next[1:]
		}
		k.sessions[id] = 0
	} else {
		if !runtimeUUIDForms.MatchString(*ctx) {
			k.refused = append(k.refused, *ctx)
			k.mu.Unlock()
			rpcErr(w, -32600, "Session identifier is invalid")
			return
		}
		id = strings.ToLower(strings.NewReplacer("urn:uuid:", "", "{", "", "}", "").Replace(*ctx))
		if len(id) == 32 {
			id = id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:]
		}
		if _, ok := k.sessions[id]; !ok {
			k.refused = append(k.refused, id)
			k.mu.Unlock()
			rpcErr(w, -32001, "Session not found")
			return
		}
	}
	k.sessions[id]++
	k.mu.Unlock()
	task := map[string]any{"id": "task-" + id[:8], "contextId": id, "status": map[string]any{"state": "TASK_STATE_COMPLETED",
		"message": map[string]any{"messageId": "a1", "contextId": id, "role": "ROLE_AGENT", "parts": []any{map[string]any{"text": "ok"}}}},
		"artifacts": []any{map[string]any{"artifactId": "a", "parts": parts}},
		"history":   []any{map[string]any{"messageId": "m1", "contextId": id, "role": "ROLE_USER", "parts": parts, "metadata": meta}}}
	if in.Method == "SendStreamingMessage" || strings.HasSuffix(req.URL.Path, ":stream") {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, ev := range []any{
			map[string]any{"jsonrpc": "2.0", "id": "1", "result": map[string]any{"task": map[string]any{"id": "t", "contextId": id, "status": map[string]any{"state": "TASK_STATE_WORKING"}}}},
			map[string]any{"jsonrpc": "2.0", "id": "1", "result": map[string]any{"statusUpdate": map[string]any{"taskId": "t", "contextId": id, "final": true}}},
		} {
			b, _ := json.Marshal(ev)
			_, _ = w.Write([]byte("data: " + string(b) + "\n\n"))
		}
		return
	}
	out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "result": map[string]any{"task": task}})
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(out)
}

// runtimeRig is a rig whose upstream is a kagentFake.
func runtimeRig(t *testing.T, mut func(*Options)) (*rig, *kagentFake) {
	t.Helper()
	r := newRig(t, mut)
	k := newKagentFake()
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		c := r.upstreamCalls()
		k.handle(w, req, c[len(c)-1].Body)
	}
	return r, k
}

func first(ctx string) string {
	m := `"messageId":"m1","role":"ROLE_USER","parts":[{"text":"hi"}]`
	if ctx != "" {
		m = `"contextId":"` + ctx + `",` + m
	}
	return `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{` + m + `}}}`
}

func sentContext(t *testing.T, c seen) string {
	t.Helper()
	var in struct {
		Params struct {
			Message struct {
				ContextID string `json:"contextId"`
			} `json:"message"`
		} `json:"params"`
		Message struct {
			ContextID string `json:"contextId"`
		} `json:"message"`
	}
	if err := json.Unmarshal(c.Body, &in); err != nil {
		t.Fatalf("upstream body: %v", err)
	}
	if in.Params.Message.ContextID != "" {
		return in.Params.Message.ContextID
	}
	return in.Message.ContextID
}

func answerContext(t *testing.T, body string) string {
	t.Helper()
	var out struct {
		Result struct{ Task struct{ ContextID string } }
		Error  *struct{ Message string }
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("answer: %v: %s", err, body)
	}
	if out.Error != nil {
		t.Fatalf("the runtime refused: %s", out.Error.Message)
	}
	return out.Result.Task.ContextID
}

// ---- the rule of the runtime, as the tests see it ----

func TestTheFakeRuntimeEnforcesTheRuleOfTheRealOne(t *testing.T) {
	k := newKagentFake()
	for ctx, want := range map[string]string{
		"chat-9":                          "Session identifier is invalid",
		"chat-9.760d4378c2fcc71ba3db6a1a": "Session identifier is invalid",
		newV7() + "x":                     "Session identifier is invalid",
		newV7():                           "Session not found", // a well-formed id that the runtime did not make
	} {
		w := httptest.NewRecorder()
		k.handle(w, &http.Request{URL: &url.URL{Path: "/x"}}, []byte(first(ctx)))
		if !strings.Contains(w.Body.String(), want) {
			t.Errorf("id %q: %s, want %q", ctx, w.Body.String(), want)
		}
	}
}

// ---- the turn flow through the gate, against a runtime that enforces its rule ----

func TestTurnsThroughTheGateAreAcceptedByTheRuntime(t *testing.T) {
	r, k := runtimeRig(t, nil)
	h := userHdr("telegram:1")
	_, body := r.do("POST", agentPath, tokBridge, h, first(""))
	v := answerContext(t, body)
	if !canonicalUUID.MatchString(v) {
		t.Fatalf("the client must get a UUID, got %q", v)
	}
	var u string
	for id := range k.sessions {
		u = id
	}
	if v == u {
		t.Fatalf("the client got the runtime's own id")
	}
	// the id the client got comes back as it is: the runtime gets its own id, and the answer shows the same id again
	for turn := 0; turn < 3; turn++ {
		_, body = r.do("POST", agentPath, tokBridge, h, first(v))
		if got := answerContext(t, body); got != v {
			t.Fatalf("turn %d: the id changed: %q -> %q", turn, v, got)
		}
		c := r.upstreamCalls()
		if sentContext(t, c[len(c)-1]) != u {
			t.Fatalf("turn %d: the runtime got %q, its session is %q", turn, sentContext(t, c[len(c)-1]), u)
		}
	}
	if k.sessionCount() != 1 || k.sessions[u] != 4 {
		t.Fatalf("sessions %v", k.sessions)
	}
	// the answer shows the client's id everywhere the runtime put its own
	if strings.Contains(body, u) {
		t.Fatalf("the runtime's id is in the answer: %s", body)
	}
	if strings.Count(body, v) != 3 {
		t.Fatalf("want the id in the task, the status message and the history: %s", body)
	}
}

func TestStreamedAnswersShowTheClientsID(t *testing.T) {
	r, k := runtimeRig(t, nil)
	h := userHdr("telegram:1")
	stream := func(ctx string) string {
		return strings.Replace(first(ctx), "SendMessage", "SendStreamingMessage", 1)
	}
	_, body := r.do("POST", agentPath, tokBridge, h, stream(""))
	var u string
	for id := range k.sessions {
		u = id
	}
	ids := regexp.MustCompile(`"contextId":"([^"]+)"`).FindAllStringSubmatch(body, -1)
	if len(ids) != 2 || ids[0][1] != ids[1][1] || ids[0][1] == u || !canonicalUUID.MatchString(ids[0][1]) {
		t.Fatalf("stream: %s (runtime id %s)", body, u)
	}
	_, body = r.do("POST", agentPath, tokBridge, h, stream(ids[0][1]))
	if strings.Contains(body, u) || !strings.Contains(body, ids[0][1]) {
		t.Fatalf("the second stream: %s", body)
	}
}

func TestRESTRouteIsChangedToo(t *testing.T) {
	r, k := runtimeRig(t, nil)
	h := userHdr("telegram:1")
	_, body := r.do("POST", agentPath+"/message:send", tokBridge, h, `{"message":{"messageId":"m","parts":[{"text":"hi"}]}}`)
	v := answerContext(t, body)
	var u string
	for id := range k.sessions {
		u = id
	}
	if v == u || !canonicalUUID.MatchString(v) {
		t.Fatalf("REST answer: %q (runtime %q)", v, u)
	}
	r.do("POST", agentPath+"/message:send", tokBridge, h, `{"message":{"messageId":"m","contextId":"`+v+`","parts":[]}}`)
	c := r.upstreamCalls()
	if sentContext(t, c[1]) != u {
		t.Fatalf("REST: the runtime got %q, want %q", sentContext(t, c[1]), u)
	}
}

// ---- isolation ----

func TestAnotherCallerUserOrKeyNeverReachesTheOwnersConversation(t *testing.T) {
	r, k := runtimeRig(t, nil)
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(""))
	v := answerContext(t, body)
	var u string
	for id := range k.sessions {
		u = id
	}
	turns := k.sessions[u]
	r.do("POST", agentPath, tokBridge, userHdr("telegram:2"), first(v))    // another user
	r.do("POST", agentPath, tokBridgeMem, userHdr("telegram:1"), first(v)) // another caller
	other := newKagentFake()
	o := newRig(t, func(o *Options) { o.UserKey = keyOf('z') }) // another key
	o.handle = func(w http.ResponseWriter, req *http.Request) {
		c := o.upstreamCalls()
		other.handle(w, req, c[len(c)-1].Body)
	}
	o.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(v))
	for i, c := range r.upstreamCalls()[1:] {
		if got := sentContext(t, c); got == u {
			t.Errorf("sender %d reached the owner's conversation", i)
		}
	}
	for _, c := range o.upstreamCalls() {
		if sentContext(t, c) == u {
			t.Errorf("another key reached the owner's conversation")
		}
	}
	if k.sessions[u] != turns {
		t.Errorf("the owner's conversation got %d turns from others", k.sessions[u]-turns)
	}
}

func TestEveryRuntimeIDHasOneClientIDPerCallerAndUser(t *testing.T) {
	k := keyOf('a')
	owner := &binder{key: k, caller: "bridge", user: "telegram:1"}
	u := newV7()
	var enc [36]byte
	copy(enc[:], u)
	if !toClient(owner.block(), enc[:]) {
		t.Fatal("no id")
	}
	v := string(enc[:])
	// (a) a function of the caller, the user, the key and the id: the same on another replica with the key file
	var again [36]byte
	copy(again[:], u)
	toClient((&binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}).block(), again[:])
	if string(again[:]) != v {
		t.Errorf("two replicas with one key derive %q and %q", v, string(again[:]))
	}
	// (b) it comes back without state
	if back, err := owner.toRuntime(v); err != nil || back != u {
		t.Errorf("round trip: %q %v, want %q", back, err, u)
	}
	// (c) another user, caller or key sees another id for the same runtime id, and the owner's id deciphers to something else
	for name, other := range map[string]*binder{
		"user":   {key: k, caller: "bridge", user: "telegram:2"},
		"caller": {key: k, caller: "bridge-mem", user: "telegram:1"},
		"key":    {key: keyOf('b'), caller: "bridge", user: "telegram:1"},
	} {
		var o [36]byte
		copy(o[:], u)
		toClient(other.block(), o[:])
		if string(o[:]) == v {
			t.Errorf("%s: the same client id for one runtime id", name)
		}
		if got, err := other.toRuntime(v); err == nil && got == u {
			t.Errorf("%s: the owner's id reaches the owner's conversation", name)
		}
	}
	// the caller and the user do not run together
	x := &binder{key: k, caller: "a", user: "b:c"}
	y := &binder{key: k, caller: "a:b", user: "c"}
	var ex, ey [36]byte
	copy(ex[:], u)
	copy(ey[:], u)
	toClient(x.block(), ex[:])
	toClient(y.block(), ey[:])
	if ex == ey {
		t.Error("caller and user run together")
	}
	// pinned: replicas of different versions must show one id for one conversation
	var pin [36]byte
	copy(pin[:], "01a20200-256c-7d2a-bf1d-43900dfbbbb2")
	toClient(owner.block(), pin[:])
	if string(pin[:]) != pinnedClientID {
		t.Errorf("the derivation changed: %s", pin[:])
	}
}

const pinnedClientID = "a7e6a79a-37a3-dcfb-316c-3919b75b0f0d"

// The cipher is one-to-one: two conversations of one caller and user never get one client id, and the id goes back every time.
func TestTheMappingIsOneToOneAndKeepsNoState(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	blk := b.block()
	seen := map[string]string{}
	for i := 0; i < 20000; i++ {
		u := newV7()
		var e [36]byte
		copy(e[:], u)
		toClient(blk, e[:])
		v := string(e[:])
		if prev, dup := seen[v]; dup && prev != u {
			t.Fatalf("two runtime ids %q and %q show as %q", prev, u, v)
		}
		seen[v] = u
		if !canonicalUUID.MatchString(v) {
			t.Fatalf("not a UUID: %q", v)
		}
		// a id the owner got is deciphered only when it looks like an id of the runtime: it does, because it is one
		if got, err := b.toRuntime(v); err != nil || got != u {
			t.Fatalf("%q does not come back as %q: %q %v", v, u, got, err)
		}
	}
}

// An id that did not come from the sender (another sender's, another key's, an old one, a made-up one) is mostly refused at once
// with a clear error (the check needs a version 4 or 7 UUID of the right variant: 1 in 32 passes), and the rest reach the runtime
// as a value no conversation has.
func TestAnIDThatIsNotTheSendersIsRefusedMostOfTheTime(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	refused := 0
	const n = 6400
	for i := 0; i < n; i++ {
		var u [16]byte
		_, _ = rand.Read(u[:])
		var s [36]byte
		putUUID(s[:], u)
		if _, err := b.toRuntime(string(s[:])); err != nil {
			refused++
		}
	}
	if want := n * 31 / 32; refused < want-70 || refused > want+70 { // five standard deviations
		t.Fatalf("refused %d of %d (about 31 of 32 expected)", refused, n)
	}
}

func TestOnlyTheCanonicalUUIDFormIsAccepted(t *testing.T) {
	r, _ := runtimeRig(t, nil)
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(""))
	v := answerContext(t, body)
	n := len(r.upstreamCalls())
	for name, ctx := range map[string]string{
		"a plain id":     "chat-9",
		"the old form":   "chat-9.760d4378c2fcc71ba3db6a1a",
		"urn":            "urn:uuid:" + v,
		"braces":         "{" + v + "}",
		"no dashes":      strings.ReplaceAll(v, "-", ""),
		"a space":        v + " ",
		"too long":       v + "0",
		"a quote":        `a\"b`,
		"not ASCII":      `é`,
		"empty":          "",
		"not hex":        "zzzzzzzz" + v[8:],
		"dash misplaced": v[:7] + "-" + v[8:],
	} {
		if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msgIn(ctx)); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	if len(r.upstreamCalls()) != n {
		t.Errorf("%d refused ids reached the runtime", len(r.upstreamCalls())-n)
	}
	// the same id in upper case is the same id
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(v))
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(strings.ToUpper(v)))
	c := r.upstreamCalls()
	if sentContext(t, c[n]) != sentContext(t, c[n+1]) {
		t.Errorf("upper and lower case are different conversations: %q %q", sentContext(t, c[n]), sentContext(t, c[n+1]))
	}
}

// ---- the body of the request ----

func TestBodyThatCannotBeReadWholeIsRefusedOnTheRESTRoute(t *testing.T) {
	r := newRig(t, func(o *Options) { o.SniffBytes = 64 })
	body := `{"message":{"parts":[{"text":"` + strings.Repeat("y", 500) + `"}],"contextId":"late"}}`
	if resp, _ := r.do("POST", agentPath+"/message:send", tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 413 {
		t.Fatalf("status %d, want 413", resp.StatusCode)
	}
	if len(r.upstreamCalls()) != 0 {
		t.Fatal("a body the gate could not read whole reached the runtime")
	}
}

func TestOddMessagesAreRefused(t *testing.T) {
	r := newRig(t, nil)
	id := newV7()
	for name, body := range map[string]string{
		"not a string":         `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":7,"parts":[]}}}`,
		"null":                 `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":null,"parts":[]}}}`,
		"two spellings":        `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"` + id + `","ContextId":"` + id + `","parts":[]}}}`,
		"snake case twice":     `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"` + id + `","context_id":"` + id + `","parts":[]}}}`,
		"two params":           `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"a"}},"Params":{"message":{"contextId":"b"}}}`,
		"message not an obj":   `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":"x"}}`,
		"no params":            `{"jsonrpc":"2.0","id":"1","method":"SendMessage"}`,
		"long s in a name":     "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"params\":{\"message\":{\"taſkId\":\"raw\"}}}",
		"kelvin sign":          "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"params\":{\"message\":{\"\u212a\":\"x\"}}}",
		"long s in params":     "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"params\":{\"message\":{},\"metadata\":1,\"paramſ\":{}}}",
		"non-ascii at the top": "{\"jsonrpc\":\"2.0\",\"id\":\"1\",\"method\":\"SendMessage\",\"ſ\":1,\"params\":{\"message\":{}}}",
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
	if resp, _ := r.do("POST", agentPath, tokBridge, h, first("")); resp.StatusCode != 403 {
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

func TestAMessageWithoutAnIDIsForwardedWithoutOne(t *testing.T) {
	r := newRig(t, nil)
	r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(""))
	if strings.Contains(string(r.upstreamCalls()[0].Body), "contextId") {
		t.Fatalf("the gate made an id: the runtime makes the conversation, and refuses one it did not make: %s", r.upstreamCalls()[0].Body)
	}
}

// ---- answers ----

func TestAnswersOfOtherMethodsAndOtherMembersAreNotChanged(t *testing.T) {
	r := newRig(t, nil)
	u := newV7()
	const text = `{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t","contextId":"not-a-uuid","status":{"message":{"parts":[{"text":"say \"contextId\":\"%s\" and sessionId %s"}]}}}}}`
	ans := strings.ReplaceAll(text, "%s", u)
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, ans)
	}
	if _, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first("")); body != ans {
		t.Fatalf("an agent's text and a value that is not a UUID must pass as they are:\n%s\n%s", body, ans)
	}
	// a method that carries no message: the answer is not read at all
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":{"task":{"contextId":"`+u+`"}}}`)
	}
	if _, body := r.do("POST", agentPath, keyKourier, nil, `{"id":"1","jsonrpc":"2.0","method":"GetTask","params":{"id":"t"}}`); !strings.Contains(body, u) {
		t.Fatalf("an answer to a task method is not changed: %s", body)
	}
}

func TestAnEncodedAnswerIsRefusedNotPassedWithTheRuntimesID(t *testing.T) {
	r := newRig(t, nil)
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		io.WriteString(z, `{"result":{"task":{"contextId":"`+newV7()+`"}}}`)
		z.Close()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "br") // a coding that the transport does not undo
		w.Write(b.Bytes())
	}
	resp, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(""))
	if resp.StatusCode != http.StatusBadGateway || strings.Contains(body, "contextId") {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
}

func TestTheRuntimeIsNotAskedToCompressAMessageAnswer(t *testing.T) {
	r := newRig(t, nil)
	h := userHdr("telegram:1")
	h["Accept-Encoding"] = "gzip, br"
	r.do("POST", agentPath, tokBridge, h, first(""))
	if ae := r.upstreamCalls()[0].Header.Get("Accept-Encoding"); strings.Contains(ae, "br") {
		t.Fatalf("Accept-Encoding reached the runtime: %q", ae)
	}
}

// A 15 MiB answer passes with a small, fixed amount of memory: the gate holds a few bytes at most, whatever the answer holds.
func TestLargeAnswerNeedsNoMemoryInTheGate(t *testing.T) {
	r := newRig(t, nil)
	const size = 15 << 20
	u := newV7()
	chunk := []byte(strings.Repeat("a", 32<<10))
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":{"task":{"contextId":"`+u+`","artifacts":[{"parts":[{"text":"`)
		for n := 0; n < size; n += len(chunk) {
			w.Write(chunk)
		}
		io.WriteString(w, `"}]}],"history":[{"contextId":"`+u+`"}]}}}`)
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
	req, _ := http.NewRequest("POST", r.srv.URL+agentPath, strings.NewReader(first("")))
	req.Header.Set("Authorization", "Bearer "+tokBridge)
	req.Header.Set("X-User-Id", "telegram:1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var head bytes.Buffer
	n, _ := io.Copy(io.MultiWriter(io.Discard, &limitedBuf{b: &head, max: 80}), resp.Body)
	resp.Body.Close()
	close(stop)
	<-stopped
	if n < size {
		t.Fatalf("answer was %d bytes", n)
	}
	if strings.Contains(head.String(), u) {
		t.Fatalf("the runtime's id is in the answer: %s", head.String())
	}
	// the sampler runs in this test process, with the fake runtime and the client: holding or decoding the answer would need its size
	if grew := int64(peak.Load()) - int64(base.HeapAlloc); grew > 8<<20 {
		t.Fatalf("heap grew by %d MiB for a %d MiB answer", grew>>20, size>>20)
	}
}

type limitedBuf struct {
	b   *bytes.Buffer
	max int
}

func (l *limitedBuf) Write(p []byte) (int, error) {
	if room := l.max - l.b.Len(); room > 0 {
		l.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

func TestAuditLineNamesBothIDs(t *testing.T) {
	r, k := runtimeRig(t, nil)
	h := userHdr("telegram:1")
	_, body := r.do("POST", agentPath, tokBridge, h, first(""))
	v := answerContext(t, body)
	r.do("POST", agentPath, tokBridge, h, first(v))
	var u string
	for id := range k.sessions {
		u = id
	}
	l := r.auditLines()
	for i := range l {
		if l[i]["session_id"] != u || l[i]["context_id"] != v {
			t.Errorf("audit line %d: %v (the runtime's id is %s, the client's %s)", i, l[i], u, v)
		}
	}
	if strings.Contains(r.audit.String(), canary) {
		t.Fatal("message text in the audit line")
	}
}

func TestConcurrentTurnsKeepTheirOwnConversations(t *testing.T) {
	r, k := runtimeRig(t, nil)
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		body := r.seen[len(r.seen)-1].Body
		r.mu.Unlock()
		k.handle(w, req, body)
	}
	var wg sync.WaitGroup
	for g := 0; g < 12; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			h := userHdr("telegram:" + itoa(g))
			resp, body := r.do("POST", agentPath, tokBridge, h, first(""))
			if resp.StatusCode != 200 || strings.Contains(body, "error") {
				return
			}
			var out struct {
				Result struct{ Task struct{ ContextID string } }
			}
			_ = json.Unmarshal([]byte(body), &out)
			r.do("POST", agentPath, tokBridge, h, first(out.Result.Task.ContextID))
		}(g)
	}
	wg.Wait()
	if len(k.refused) != 0 {
		t.Fatalf("the runtime refused %v", k.refused)
	}
}

func TestAbsentKeyWorksOnOneProcessOnly(t *testing.T) {
	a := newRig(t, func(o *Options) { o.UserKey = nil })
	b := newRig(t, func(o *Options) { o.UserKey = nil })
	ka, kb := newKagentFake(), newKagentFake()
	a.handle = func(w http.ResponseWriter, req *http.Request) {
		c := a.upstreamCalls()
		ka.handle(w, req, c[len(c)-1].Body)
	}
	b.handle = func(w http.ResponseWriter, req *http.Request) {
		c := b.upstreamCalls()
		kb.handle(w, req, c[len(c)-1].Body)
	}
	_, body := a.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(""))
	v := answerContext(t, body)
	_, body = a.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(v))
	if answerContext(t, body) != v {
		t.Fatal("one process does not continue its own conversation")
	}
	_, body = b.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(v))
	if strings.Contains(body, `"result"`) && answerContext(t, body) == v {
		t.Error("two processes without a shared key continue one conversation")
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
		body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m",` + extra + `,"parts":[]}}}`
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
	body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","taskId":"t-1","parts":[]}}}`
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
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), "["+first("")+","+first("")+"]"); resp.StatusCode != 403 {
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
	b := &binder{key: keyOf('t'), caller: "bridge", user: "telegram:1"}
	var enc [36]byte
	u := newV7()
	copy(enc[:], u)
	toClient(b.block(), enc[:])
	other := newV7()
	body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"` + other + `","contextId":"` + string(enc[:]) + `","parts":[]}}}`
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), body); resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	got := string(r.upstreamCalls()[0].Body)
	if strings.Count(got, "contextId") != 1 || strings.Contains(got, other) || !strings.Contains(got, u) {
		t.Fatalf("the runtime must see one member, the last one, deciphered: %s", got)
	}
}

// ---- cost of the rewrite ----

// worstBody is a JSON-RPC message of about n bytes whose bulk is a shape that is costly to decode into generic values.
func worstBody(n int, filler, ctx string) string {
	return `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"contextId":"` + ctx + `","messageId":"m","parts":[],"metadata":{"x":[` +
		strings.Repeat(filler+",", n/(len(filler)+1)) + filler + `]}}}}`
}

func TestTheRewriteAllocatesASmallMultipleOfTheBody(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	var enc [36]byte
	copy(enc[:], newV7())
	toClient(b.block(), enc[:])
	for _, window := range []int{64 << 10, 256 << 10} {
		for _, filler := range []string{"0", "{}", "[]", `"a"`} {
			body := []byte(worstBody(window-200, filler, string(enc[:])))
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			out, _, _, err := b.rewriteRequest(body, routeRPC, "SendMessage")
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

// ---- the answer is changed for the id of the turn only ----

var uuidIn = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)

// A sender puts the raw id of another conversation in its message (a data part, the metadata). The runtime echoes the message in
// the history and an artifact. The id must come back as the sender put it, and no id of the answer may take the sender to the
// other conversation.
func TestAnEchoedIDIsNotEncipheredAndLeadsNowhere(t *testing.T) {
	r, k := runtimeRig(t, nil)
	_, body := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(""))
	victimV := answerContext(t, body)
	var victim string
	for id := range k.sessions {
		victim = id
	}
	turns := k.sessions[victim]
	attacker := &binder{key: keyOf('t'), caller: "bridge-mem", user: "telegram:1"}
	for name, msgBody := range map[string]string{
		"a data part":    `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"data":{"contextId":"` + victim + `"}}]}}}`,
		"the metadata":   `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"text":"x"}],"metadata":{"contextId":"` + victim + `","task":{"contextId":"` + victim + `"}}}}}`,
		"tool arguments": `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"data":{"name":"t","args":{"contextId":"` + victim + `"}}}]}}}`,
	} {
		_, ans := r.do("POST", agentPath, tokBridgeMem, userHdr("telegram:1"), msgBody)
		if !strings.Contains(ans, victim) {
			t.Fatalf("%s: the echo must come back as it was sent: %s", name, ans)
		}
		if strings.Contains(ans, clientForm(attacker, victim)) {
			t.Fatalf("%s: the id came back enciphered: %s", name, ans)
		}
		own := answerContext(t, ans)
		for _, id := range uuidIn.FindAllString(ans, -1) {
			if id != own && id != victim {
				t.Fatalf("%s: an unexpected id %s in %s", name, id, ans)
			}
		}
		// whatever the sender takes from the answer and sends back, the other conversation gets no turn
		for _, id := range uuidIn.FindAllString(ans, -1) {
			r.do("POST", agentPath, tokBridgeMem, userHdr("telegram:1"), first(id))
		}
	}
	if k.sessions[victim] != turns {
		t.Fatalf("the other conversation got %d turns from another sender", k.sessions[victim]-turns)
	}
	if victimV == "" {
		t.Fatal("setup")
	}
}

// A second id at an envelope position is not the id of the turn: it passes as it came.
func TestASecondIDAtAnEnvelopePositionIsLeftAlone(t *testing.T) {
	r, k := runtimeRig(t, nil)
	h := userHdr("telegram:1")
	_, body := r.do("POST", agentPath, tokBridge, h, first(""))
	v := answerContext(t, body)
	var u string
	for id := range k.sessions {
		u = id
	}
	other := newV7()
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":{"task":{"contextId":"`+u+`","history":[{"contextId":"`+other+`"}],"status":{"message":{"contextId":"`+other+`"}}}}}`)
	}
	_, ans := r.do("POST", agentPath, tokBridge, h, first(v))
	if strings.Count(ans, other) != 2 || strings.Count(ans, v) != 1 || strings.Contains(ans, u) {
		t.Fatalf("answer: %s (client id %s, runtime id %s)", ans, v, u)
	}
}

// A refused conversation id says so in a header, so a client that holds an id can tell it from a refused rule.
func TestARefusedConversationIDIsNamedInAHeader(t *testing.T) {
	r := newRig(t, nil)
	resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msgIn(newV7()[:35]+"x"))
	if resp.StatusCode != 403 || resp.Header.Get(ReasonHeader) != "context" {
		t.Fatalf("status %d, header %q", resp.StatusCode, resp.Header.Get(ReasonHeader))
	}
	resp, _ = r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","taskId":"t","parts":[]}}}`)
	if resp.StatusCode != 403 || resp.Header.Get(ReasonHeader) != "" {
		t.Fatalf("a refused task id: status %d, header %q", resp.StatusCode, resp.Header.Get(ReasonHeader))
	}
}
