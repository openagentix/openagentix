package gate

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func rewriteWith(t *testing.T, b *binder, src io.Reader) (string, *idMap) {
	t.Helper()
	m := &idMap{blk: b.block()}
	out, err := io.ReadAll(newIDRewriter(io.NopCloser(src), m))
	if err != nil {
		t.Fatal(err)
	}
	return string(out), m
}

func clientForm(b *binder, u string) string {
	var e [36]byte
	copy(e[:], u)
	toClient(b.block(), e[:])
	return string(e[:])
}

// env wraps a task member in the envelope of a JSON-RPC answer.
func env(task string) string { return `{"jsonrpc":"2.0","id":"1","result":{"task":{` + task + `}}}` }

func TestTheRewriterChangesTheIDOfTheTurnAtEnvelopePositionsOnly(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	u, other := newV7(), newV7()
	v := clientForm(b, u)
	type tc struct{ in, want string }
	cases := map[string]tc{
		"compact":         {env(`"contextId":"` + u + `"`), env(`"contextId":"` + v + `"`)},
		"spaces":          {env(`"contextId" : "` + u + `"`), env(`"contextId" : "` + v + `"`)},
		"newlines":        {env("\"contextId\":\n\t\"" + u + "\""), env("\"contextId\":\n\t\"" + v + "\"")},
		"snake case":      {env(`"context_id":"` + u + `"`), env(`"context_id":"` + v + `"`)},
		"other case":      {env(`"ContextID":"` + u + `"`), env(`"ContextID":"` + v + `"`)},
		"upper case hex":  {env(`"contextId":"` + strings.ToUpper(u) + `"`), env(`"contextId":"` + v + `"`)},
		"status message":  {env(`"status":{"message":{"contextId":"` + u + `"}}`), env(`"status":{"message":{"contextId":"` + v + `"}}`)},
		"history":         {env(`"history":[{"contextId":"` + u + `"},{"contextId":"` + u + `"}]`), env(`"history":[{"contextId":"` + v + `"},{"contextId":"` + v + `"}]`)},
		"a status update": {`{"result":{"statusUpdate":{"contextId":"` + u + `"}}}`, `{"result":{"statusUpdate":{"contextId":"` + v + `"}}}`},
		"a REST task":     {`{"task":{"contextId":"` + u + `"}}`, `{"task":{"contextId":"` + v + `"}}`},
		"an SSE event":    {"data: " + env(`"contextId":"`+u+`"`) + "\n\n", "data: " + env(`"contextId":"`+v+`"`) + "\n\n"},
		// left as it came
		"a second id at an envelope position":  {env(`"contextId":"` + u + `","history":[{"contextId":"` + other + `"}]`), env(`"contextId":"` + v + `","history":[{"contextId":"` + other + `"}]`)},
		"in a data part":                       {env(`"contextId":"` + u + `","history":[{"parts":[{"data":{"contextId":"` + u + `"}}]}]`), env(`"contextId":"` + v + `","history":[{"parts":[{"data":{"contextId":"` + u + `"}}]}]`)},
		"in metadata":                          {env(`"metadata":{"contextId":"` + u + `"},"contextId":"` + u + `"`), env(`"metadata":{"contextId":"` + u + `"},"contextId":"` + v + `"`)},
		"in an artifact":                       {env(`"artifacts":[{"parts":[{"data":{"contextId":"` + u + `"}}],"contextId":"` + u + `"}],"contextId":"` + u + `"`), env(`"artifacts":[{"parts":[{"data":{"contextId":"` + u + `"}}],"contextId":"` + u + `"}],"contextId":"` + v + `"`)},
		"in the metadata of a history entry":   {env(`"history":[{"metadata":{"task":{"contextId":"` + u + `"}}}]`), env(`"history":[{"metadata":{"task":{"contextId":"` + u + `"}}}]`)},
		"not a uuid":                           {env(`"contextId":"abc"`), env(`"contextId":"abc"`)},
		"a longer value":                       {env(`"contextId":"` + u + `0"`), env(`"contextId":"` + u + `0"`)},
		"another member":                       {env(`"taskId":"` + u + `"`), env(`"taskId":"` + u + `"`)},
		"escaped, in text":                     {env(`"t":"\"contextId\":\"` + u + `\""`), env(`"t":"\"contextId\":\"` + u + `\""`)},
		"a name that ends in an escaped quote": {env(`"x\"contextId":"` + u + `"`), env(`"x\"contextId":"` + u + `"`)},
		"an escaped name":                      {env(`"\u0063ontextId":"` + u + `"`), env(`"\u0063ontextId":"` + u + `"`)},
		"a number":                             {env(`"contextId":7`), env(`"contextId":7`)},
		"space in a name":                      {env(`"context Id":"` + u + `"`), env(`"context Id":"` + u + `"`)},
		"no members":                           {`plain text with "quotes" and ":"`, `plain text with "quotes" and ":"`},
		"deeply nested":                        {strings.Repeat(`{"result":`, 20) + `{"contextId":"` + u + `"}` + strings.Repeat(`}`, 20), strings.Repeat(`{"result":`, 20) + `{"contextId":"` + u + `"}` + strings.Repeat(`}`, 20)},
	}
	for name, c := range cases {
		run := func(label string, wrap func(io.Reader) io.Reader) {
			m := &idMap{blk: b.block()}
			if !strings.Contains(name, "a second id") && name != "an SSE event" { // a continuing turn is bound to its id
				m.pin, m.pinned = parseUUIDMust(u), true
			}
			out, err := io.ReadAll(newIDRewriter(io.NopCloser(wrap(strings.NewReader(c.in))), m))
			if err != nil || string(out) != c.want {
				t.Errorf("%s (%s):\n got %s\nwant %s (%v)", name, label, out, c.want, err)
			}
		}
		run("whole", func(r io.Reader) io.Reader { return r })
		run("one byte at a time", iotest.OneByteReader)
		run("half reads", iotest.HalfReader)
		// every split of the body in two reads
		for k := 1; k < len(c.in); k++ {
			k := k
			run("split at "+itoa(k), func(r io.Reader) io.Reader {
				return io.MultiReader(strings.NewReader(c.in[:k]), &slowTail{s: c.in[k:]})
			})
		}
	}
}

// slowTail makes the read boundary real: MultiReader would join two reads into one only when the buffer allows, never across readers.
type slowTail struct{ s string }

func (r *slowTail) Read(p []byte) (int, error) {
	if r.s == "" {
		return 0, io.EOF
	}
	n := copy(p, r.s)
	r.s = r.s[n:]
	return n, nil
}

func parseUUIDMust(s string) [16]byte {
	u, ok := parseUUID([]byte(s))
	if !ok {
		panic(s)
	}
	return u
}

// A turn that starts a conversation is bound to the first id at an envelope position, and to no other.
func TestAStartingTurnIsBoundToTheFirstEnvelopeID(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	u, other := newV7(), newV7()
	in := env(`"history":[{"parts":[{"data":{"contextId":"` + other + `"}}]}],"contextId":"` + u + `","status":{"message":{"contextId":"` + other + `"}}`)
	got, m := rewriteWith(t, b, strings.NewReader(in))
	want := env(`"history":[{"parts":[{"data":{"contextId":"` + other + `"}}]}],"contextId":"` + clientForm(b, u) + `","status":{"message":{"contextId":"` + other + `"}}`)
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	if rt, _, _ := m.first(); rt != u {
		t.Fatalf("the audit pair is %q, want %q", rt, u)
	}
}

func TestTheRewriterKeepsTheLengthAndNotesTheFirstPair(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	u := newV7()
	in := strings.Repeat("x", 40000) + `{"result":{"contextId":"` + u + `"}}` + strings.Repeat("y", 40000)
	got, m := rewriteWith(t, b, strings.NewReader(in))
	if len(got) != len(in) {
		t.Fatalf("length %d -> %d", len(in), len(got))
	}
	rt, cl, ok := m.first()
	if !ok || rt != u || cl != clientForm(b, u) {
		t.Fatalf("pair %q %q %v", rt, cl, ok)
	}
}

// A stream event reaches the client when the runtime wrote it, not when the next one arrives.
func TestTheRewriterDoesNotHoldAnEventBack(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	pr, pw := io.Pipe()
	rw := newIDRewriter(pr, &idMap{blk: b.block()})
	u := newV7()
	ev := "data: {\"result\":{\"statusUpdate\":{\"contextId\":\"" + u + "\",\"final\":false}}}\n\n"
	go func() { pw.Write([]byte(ev)) }()
	done := make(chan string, 1)
	go func() {
		buf := make([]byte, len(ev))
		_, err := io.ReadFull(rw, buf)
		if err != nil {
			done <- err.Error()
			return
		}
		done <- string(buf)
	}()
	select {
	case got := <-done:
		if !strings.Contains(got, clientForm(b, u)) || strings.Contains(got, u) {
			t.Fatalf("event: %s", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the event was held back until more bytes arrived")
	}
	pw.Close()
}

func TestTheRewriterHoldsAtMostAShortPrefixAndPassesTheRestAtEOF(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	for _, in := range []string{`{"result":{"contextId":"`, `{"contextId" :`, `"`, `"context`, `{"result":{"contextId":"` + newV7()[:20]} {
		got, _ := rewriteWith(t, b, strings.NewReader(in))
		if got != in {
			t.Errorf("a cut input must pass as it is: %q -> %q", in, got)
		}
	}
	// a large body whose bytes are all quotes: the carry stays short and the output is the input
	in := strings.Repeat(`"`, 1<<20)
	got, _ := rewriteWith(t, b, strings.NewReader(in))
	if !bytes.Equal([]byte(got), []byte(in)) {
		t.Error("quotes changed")
	}
}

// ---- a turn that starts a conversation takes its id from the top positions only ----

func TestAStartingTurnIsNotBoundToAnIDFromADeeperObject(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	u, r := newV7(), newV7()
	for name, c := range map[string]struct{ in, want string }{
		"an echoed task inside the message": {
			`{"result":{"message":{"task":{"contextId":"` + r + `"},"contextId":"` + u + `"}}}`,
			`{"result":{"message":{"task":{"contextId":"` + r + `"},"contextId":"` + clientForm(b, u) + `"}}}`},
		"the history before the task id": {
			env(`"history":[{"contextId":"` + r + `"}],"contextId":"` + u + `"`),
			env(`"history":[{"contextId":"` + r + `"}],"contextId":"` + clientForm(b, u) + `"`)},
		"the status message before the task id": {
			env(`"status":{"message":{"contextId":"` + r + `"}},"contextId":"` + u + `"`),
			env(`"status":{"message":{"contextId":"` + r + `"}},"contextId":"` + clientForm(b, u) + `"`)},
		"an echoed message inside a status update": {
			`{"result":{"statusUpdate":{"message":{"contextId":"` + r + `"},"contextId":"` + u + `"}}}`,
			`{"result":{"statusUpdate":{"message":{"contextId":"` + r + `"},"contextId":"` + clientForm(b, u) + `"}}}`},
		"a result inside a message": {
			`{"result":{"message":{"result":{"contextId":"` + r + `"},"contextId":"` + u + `"}}}`,
			`{"result":{"message":{"result":{"contextId":"` + r + `"},"contextId":"` + clientForm(b, u) + `"}}}`},
		"a REST task":                       {`{"task":{"history":[{"contextId":"` + r + `"}],"contextId":"` + u + `"}}`, `{"task":{"history":[{"contextId":"` + r + `"}],"contextId":"` + clientForm(b, u) + `"}}`},
		"an event that only holds the echo": {"data: " + env(`"history":[{"contextId":"`+r+`"}]`) + "\n\n", "data: " + env(`"history":[{"contextId":"`+r+`"}]`) + "\n\n"},
	} {
		for label, wrap := range map[string]func(io.Reader) io.Reader{"whole": func(x io.Reader) io.Reader { return x }, "bytes": iotest.OneByteReader} {
			m := &idMap{blk: b.block()}
			out, err := io.ReadAll(newIDRewriter(io.NopCloser(wrap(strings.NewReader(c.in))), m))
			if err != nil || string(out) != c.want {
				t.Errorf("%s (%s):\n got %s\nwant %s", name, label, out, c.want)
			}
			if m.pinned && m.pin == parseUUIDMust(r) {
				t.Errorf("%s (%s): the sender's id was pinned", name, label)
			}
		}
	}
}

// A container agent that answers with the incoming message object as it is, and then its own id. A sender cannot place an id in the
// message in a spot that the agent echoes as part of the envelope.
func TestAnEchoingAgentCannotLetTheSenderChooseTheID(t *testing.T) {
	r := newRig(t, nil)
	victim := newV7()
	echo := func(w http.ResponseWriter, req *http.Request) {
		c := r.upstreamCalls()
		var in struct {
			Params struct{ Message json.RawMessage } `json:"params"`
		}
		_ = json.Unmarshal(c[len(c)-1].Body, &in)
		var msgObj map[string]any
		_ = json.Unmarshal(in.Params.Message, &msgObj)
		msgObj["contextId"] = newV7() // its own id, after the echo
		out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": "1", "result": map[string]any{"message": msgObj}})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(out)
	}
	r.handle = echo
	h := userHdr("telegram:1")
	// a message with an envelope-named member is refused and never reaches the agent
	for name, extra := range map[string]string{
		"task":    `"task":{"contextId":"` + victim + `"}`,
		"message": `"message":{"contextId":"` + victim + `"}`,
		"history": `"history":[{"contextId":"` + victim + `"}]`,
		"result":  `"result":{"contextId":"` + victim + `"}`,
		"snake":   `"status_update":{"contextId":"` + victim + `"}`,
		"unknown": `"anything":1`,
	} {
		body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"text":"x"}],` + extra + `}}}`
		if resp, _ := r.do("POST", agentPath, tokBridgeMem, h, body); resp.StatusCode != 403 {
			t.Errorf("%s: status %d, want 403", name, resp.StatusCode)
		}
	}
	if n := len(r.upstreamCalls()); n != 0 {
		t.Fatalf("%d refused messages reached the agent", n)
	}
	// the same id in the opaque members is echoed, and is neither pinned nor enciphered
	body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","role":"ROLE_USER","parts":[{"data":{"task":{"contextId":"` + victim + `"}}}],"metadata":{"task":{"contextId":"` + victim + `"}}}}}`
	_, ans := r.do("POST", agentPath, tokBridgeMem, h, body)
	attacker := &binder{key: keyOf('t'), caller: "bridge-mem", user: "telegram:1"}
	if strings.Contains(ans, clientForm(attacker, victim)) || strings.Count(ans, victim) != 2 {
		t.Fatalf("the echoed id must pass as it was sent: %s", ans)
	}
	// whatever the sender takes from the answer and sends back reaches the agent as another value, never as the victim's id
	var parsed struct {
		Result struct{ Message struct{ ContextID string } }
	}
	_ = json.Unmarshal([]byte(ans), &parsed)
	own := parsed.Result.Message.ContextID
	if !canonicalUUID.MatchString(own) || own == victim {
		t.Fatalf("own id %q", own)
	}
	n := len(r.upstreamCalls())
	var sent []string
	for _, id := range uuidIn.FindAllString(ans, -1) {
		sent = append(sent, id)
		r.do("POST", agentPath, tokBridgeMem, h, first(id))
	}
	for i, c := range r.upstreamCalls()[n:] {
		if got := sentContext(t, c); got == victim {
			t.Errorf("sending %s reached the victim's id", sent[i])
		}
	}
}

// Only the gate's own refusals carry the reason header: an agent's answer cannot set it.
func TestAnUpstreamReasonHeaderIsDropped(t *testing.T) {
	r := newRig(t, nil)
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set(ReasonHeader, "context")
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":{"message":{"parts":[]}}}`)
	}
	resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), first(""))
	if resp.StatusCode != 200 || resp.Header.Get(ReasonHeader) != "" {
		t.Fatalf("status %d, header %q", resp.StatusCode, resp.Header.Get(ReasonHeader))
	}
}
