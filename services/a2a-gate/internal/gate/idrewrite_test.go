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

func TestTheRewriterChangesEachSpellingOfTheMember(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	u := newV7()
	v := clientForm(b, u)
	for name, tc := range map[string]struct{ in, want string }{
		"compact":          {`{"contextId":"` + u + `"}`, `{"contextId":"` + v + `"}`},
		"spaces":           {`{"contextId" : "` + u + `"}`, `{"contextId" : "` + v + `"}`},
		"newlines":         {"{\"contextId\":\n\t\"" + u + "\"}", "{\"contextId\":\n\t\"" + v + "\"}"},
		"snake case":       {`{"context_id":"` + u + `"}`, `{"context_id":"` + v + `"}`},
		"other case":       {`{"ContextID":"` + u + `"}`, `{"ContextID":"` + v + `"}`},
		"upper case hex":   {`{"contextId":"` + strings.ToUpper(u) + `"}`, `{"contextId":"` + v + `"}`},
		"twice":            {`{"contextId":"` + u + `","h":[{"contextId":"` + u + `"}]}`, `{"contextId":"` + v + `","h":[{"contextId":"` + v + `"}]}`},
		"an SSE event":     {"data: {\"contextId\":\"" + u + "\"}\n\n", "data: {\"contextId\":\"" + v + "\"}\n\n"},
		"not a uuid":       {`{"contextId":"abc"}`, `{"contextId":"abc"}`},
		"a longer value":   {`{"contextId":"` + u + `0"}`, `{"contextId":"` + u + `0"}`},
		"another member":   {`{"taskId":"` + u + `"}`, `{"taskId":"` + u + `"}`},
		"escaped, in text": {`{"t":"\"contextId\":\"` + u + `\""}`, `{"t":"\"contextId\":\"` + u + `\""}`},
		"a number":         {`{"contextId":7}`, `{"contextId":7}`},
		"too much space":   {`{"contextId"` + strings.Repeat(" ", 20) + `:"` + u + `"}`, `{"contextId"` + strings.Repeat(" ", 20) + `:"` + u + `"}`},
		"space in a name":  {`{"context Id":"` + u + `"}`, `{"context Id":"` + u + `"}`},
		"no members":       {`plain text with "quotes" and ":"`, `plain text with "quotes" and ":"`},
	} {
		got, _ := rewriteWith(t, b, strings.NewReader(tc.in))
		if got != tc.want {
			t.Errorf("%s:\n got %s\nwant %s", name, got, tc.want)
		}
		// the same bytes in the smallest reads: no read boundary changes the result, and a value is never changed twice
		got, _ = rewriteWith(t, b, iotest.OneByteReader(strings.NewReader(tc.in)))
		if got != tc.want {
			t.Errorf("%s, one byte at a time:\n got %s\nwant %s", name, got, tc.want)
		}
		got, _ = rewriteWith(t, b, iotest.HalfReader(strings.NewReader(tc.in)))
		if got != tc.want {
			t.Errorf("%s, half reads:\n got %s\nwant %s", name, got, tc.want)
		}
	}
}

func TestTheRewriterKeepsTheLengthAndNotesTheFirstPair(t *testing.T) {
	b := &binder{key: keyOf('a'), caller: "bridge", user: "telegram:1"}
	u := newV7()
	in := strings.Repeat("x", 40000) + `{"contextId":"` + u + `"}` + strings.Repeat("y", 40000)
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
	for _, in := range []string{`{"contextId":"`, `{"contextId" :`, `"`, `"context`, `{"contextId":"` + newV7()[:20]} {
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
