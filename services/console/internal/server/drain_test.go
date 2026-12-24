package server_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ADR 0024 Amendment 2 (issue #336): BeginDrain stops NEW turns and lets the turns in flight run on; CutStreams ends what is still open.

// A streamed turn that is in flight when the drain starts runs to its final event. A new turn is refused with 503 shutting_down and a Retry-After.
func TestDrainLetsAnOpenStreamFinishAndRefusesNewTurns(t *testing.T) {
	g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-tools.sse"), 150*time.Millisecond))
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "go")
	defer resp.Body.Close()
	waitFor(t, "an open stream that reached the gate", 2*time.Second, func() bool { return r.srv.OpenStreams() == 1 && g.seen() != "" })
	r.srv.BeginDrain()

	resp2 := r.post(t, context.Background(), "late")
	b, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 503 || errCode(t, b) != "shutting_down" || resp2.Header.Get("Retry-After") == "" {
		t.Fatalf("a new streamed turn while draining: %s %s retry-after=%q", resp2.Status, b, resp2.Header.Get("Retry-After"))
	}
	evs, _ := readAll(t, resp.Body)
	if len(evs) == 0 || evs[len(evs)-1].Name != "final" {
		t.Fatalf("the stream in flight did not end with final: %s", names(evs))
	}
	for _, e := range evs {
		if e.Name == "error" {
			t.Fatalf("an error event in a stream that the drain should not cut: %s", names(evs))
		}
	}
	waitFor(t, "the audit line of the finished turn", 3*time.Second, func() bool { return strings.Contains(r.aud.String(), `"outcome":"completed"`) })
}

// A plain JSON turn is refused while draining too, with a Retry-After.
func TestDrainRefusesANewJSONTurn(t *testing.T) {
	g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-tools.sse"), 0))
	r := newStreamRig(t, g)
	r.srv.BeginDrain()
	b := strings.NewReader(`{"message":"late"}`)
	req, _ := http.NewRequest("POST", r.ts.URL+msgPath, b)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 503 || errCode(t, body) != "shutting_down" || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("%s %s retry-after=%q", resp.Status, body, resp.Header.Get("Retry-After"))
	}
}

// At the end of the drain CutStreams ends a stream that is still open with the server_shutdown error event.
func TestCutStreamsEndsAnOpenStreamWithServerShutdown(t *testing.T) {
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-tools.sse"))[0]))
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "go")
	defer resp.Body.Close()
	waitFor(t, "an open stream that reached the gate", 2*time.Second, func() bool { return r.srv.OpenStreams() == 1 && g.seen() != "" })
	r.srv.BeginDrain()
	time.Sleep(300 * time.Millisecond) // the drain alone does not end it
	if r.srv.OpenStreams() != 1 {
		t.Fatal("BeginDrain alone ended the stream")
	}
	r.srv.CutStreams()
	evs, _ := readAll(t, resp.Body)
	last := evs[len(evs)-1]
	if names(evs) != "started,error" || !strings.Contains(last.Data, `"code":"server_shutdown"`) {
		t.Fatalf("events = %s %s", names(evs), last.Data)
	}
	if a := r.auditOutcome(t); a["outcome"] != "server_shutdown" {
		t.Fatalf("a cut stream is audited as server_shutdown, not as a failure: %v", a)
	}
}

// A plain JSON turn that was sent and is still waiting for the agent when the drain ends is answered 503 server_shutdown (the agent may have acted),
// not shutting_down (which means the turn was never sent).
func TestCutStreamsEndsAJSONTurnWith503(t *testing.T) {
	g := newFakeGate(t, slowSSE("", 0))
	entered := make(chan struct{})
	g.send = func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-r.Context().Done()
	}
	r := newStreamRig(t, g)
	type res struct {
		code int
		body string
	}
	out := make(chan res, 1)
	go func() {
		req, _ := http.NewRequest("POST", r.ts.URL+msgPath, strings.NewReader(`{"message":"slow"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			out <- res{code: -1, body: err.Error()}
			return
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		out <- res{resp.StatusCode, string(b)}
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("the turn did not reach the gate")
	}
	r.srv.BeginDrain()
	select {
	case <-out:
		t.Fatal("BeginDrain alone ended the JSON turn")
	case <-time.After(300 * time.Millisecond):
	}
	r.srv.CutStreams()
	select {
	case o := <-out:
		if o.code != 503 || errCode(t, []byte(o.body)) != "server_shutdown" || !strings.Contains(o.body, "may still be working") {
			t.Fatalf("%d %s", o.code, o.body)
		}
		if a := r.auditOutcome(t); a["outcome"] != "server_shutdown" {
			t.Fatalf("a cut plain turn is audited as server_shutdown: %v", a)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the JSON turn was not ended by CutStreams")
	}
}
