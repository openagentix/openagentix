package gate

import (
	"bytes"
	"io"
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
