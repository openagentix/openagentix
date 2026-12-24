package server_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/playground"
	"github.com/openagentix/openagentix/services/console/internal/server"
)

// Corrections after the independent review of the streamed route: the stream starts before any long wait, a JSON answer is the answer and is never
// sent again, heartbeats flow while the gate is silent, the audit tells a failed fallback, and the caps hold.

// shortServer serves the rig's handler with the server timeouts of the binary shrunk, so a test can cross them in a second.
func shortServer(t *testing.T, r *streamRig, write time.Duration) string {
	t.Helper()
	hs := server.HTTPServer(r.srv)
	hs.ReadTimeout, hs.WriteTimeout = write, write
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = hs.Serve(ln) }()
	t.Cleanup(func() { _ = hs.Close() })
	return "http://" + ln.Addr().String()
}

func postTo(t *testing.T, base, msg string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", base+msgPath, strings.NewReader(`{"message":`+mustJSON(msg)+`}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// H1: the gate sends its headers after longer than the server's write timeout
func TestGateThatAnswersSlowlyStillStreamsPastTheServerWriteTimeout(t *testing.T) {
	body := fixtureSSE(t, "stream-no-tool.sse")
	g := newFakeGate(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(900 * time.Millisecond): // longer than the 300 ms write timeout of the server
		case <-r.Context().Done():
			return
		}
		slowSSE(body, 0)(w, r)
	})
	r := newStreamRig(t, g, func(o *server.Options) { o.StreamHeartbeat = 100 * time.Millisecond })
	resp := postTo(t, shortServer(t, r, 300*time.Millisecond), "go")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if len(evs) == 0 || evs[len(evs)-1].Name != "final" {
		t.Fatalf("events = %s", names(evs))
	}
	if a := r.auditOutcome(t); a["outcome"] != "completed" {
		t.Fatalf("audit = %v", a)
	}
}

// H1 and M2: a fallback whose non-streamed turn is long, with heartbeats all along, and the audit says fallback
func TestSlowFallbackDeliversTheAnswerWithHeartbeatsAndTheRightAudit(t *testing.T) {
	g := newFakeGate(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
	g.send = func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(900 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(plainJSON))
	}
	r := newStreamRig(t, g, func(o *server.Options) { o.StreamHeartbeat = 100 * time.Millisecond })
	resp := postTo(t, shortServer(t, r, 300*time.Millisecond), "go")
	br := bufio.NewReader(resp.Body)
	var times []time.Time
	var raw strings.Builder
	for {
		line, err := br.ReadString('\n')
		raw.WriteString(line)
		if strings.HasPrefix(line, ": hb") {
			times = append(times, time.Now())
		}
		if err != nil {
			break
		}
	}
	resp.Body.Close()
	evs := parseSSE(t, raw.String())
	if names(evs) != "started,final" || !strings.Contains(evs[1].Data, "Answer by SendMessage.") {
		t.Fatalf("events = %s", names(evs))
	}
	if len(times) < 5 {
		t.Fatalf("%d heartbeats during a silent fallback of 900 ms at 100 ms", len(times))
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap > 400*time.Millisecond {
			t.Fatalf("a gap of %s between heartbeats", gap)
		}
	}
	if a := r.auditOutcome(t); a["outcome"] != "fallback" {
		t.Fatalf("audit = %v", a)
	}
}

// M2: heartbeats while the gate has not sent its headers
func TestHeartbeatsWhileTheGateIsSilent(t *testing.T) {
	g := newFakeGate(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(600 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		slowSSE(fixtureSSE(t, "stream-no-tool.sse"), 0)(w, r)
	})
	r := newStreamRig(t, g, func(o *server.Options) { o.StreamHeartbeat = 50 * time.Millisecond })
	resp := r.post(t, context.Background(), "go")
	br := bufio.NewReader(resp.Body)
	var times []time.Time
	var raw strings.Builder
	for {
		line, err := br.ReadString('\n')
		raw.WriteString(line)
		if strings.HasPrefix(line, ": hb") {
			times = append(times, time.Now())
		}
		if err != nil {
			break
		}
	}
	resp.Body.Close()
	if len(times) < 8 {
		t.Fatalf("%d heartbeats while the gate was silent for 600 ms at 50 ms", len(times))
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap > 250*time.Millisecond {
			t.Fatalf("a gap of %s", gap)
		}
	}
	if evs := parseSSE(t, raw.String()); evs[len(evs)-1].Name != "final" {
		t.Fatalf("events = %s", names(evs))
	}
}

// M2: an error from the gate after the stream began is an event; the JSON errors that remain are those before the gate is called
func TestGateErrorsAfterTheStreamBeganAreEvents(t *testing.T) {
	for _, c := range []struct {
		code int
		want string
	}{{401, "gate_rejected_token"}, {404, "agent_not_found"}, {429, "budget_or_rate_limit"}, {503, "gate_busy"}, {500, "agent_error"}} {
		g := newFakeGate(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(c.code) })
		r := newStreamRig(t, g)
		resp := r.post(t, context.Background(), "hi")
		evs, _ := readAll(t, resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || names(evs) != "started,error" || !strings.Contains(evs[1].Data, `"code":"`+c.want+`"`) {
			t.Fatalf("gate %d: %s %s", c.code, resp.Status, names(evs))
		}
		if g.seen() != "SendStreamingMessage" {
			t.Fatalf("gate %d: the gate saw %s", c.code, g.seen())
		}
		if a := r.auditOutcome(t); a["outcome"] != "failed" {
			t.Fatalf("gate %d: audit = %v", c.code, a)
		}
	}
}

// M1: a JSON answer to the streamed call is the answer. The turn reaches the gate once.
func TestAJSONAnswerToTheStreamedCallIsTheAnswerAndIsNeverSentAgain(t *testing.T) {
	jsonTask := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t","contextId":"ctx-streamed","status":{"state":"TASK_STATE_COMPLETED"},
 "artifacts":[{"artifactId":"a","parts":[{"text":"Answer by SendStreamingMessage."}]}]}}}`))
	}
	g := newFakeGate(t, jsonTask)
	g.send = func(http.ResponseWriter, *http.Request) { t.Error("SendMessage was called: the turn ran twice") }
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if names(evs) != "started,final" || !strings.Contains(evs[1].Data, "Answer by SendStreamingMessage.") || !strings.Contains(evs[0].Data, "ctx-streamed") {
		t.Fatalf("events = %s", names(evs))
	}
	if g.seen() != "SendStreamingMessage" {
		t.Fatalf("the gate saw %s", g.seen())
	}
	if a := r.auditOutcome(t); a["outcome"] != "completed" {
		t.Fatalf("audit = %v", a)
	}
}

func TestOnlyANotSupportedJSONErrorFallsBack(t *testing.T) {
	rpcErr := func(code int, msg string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","error":{"code":` + mustJSON(code) + `,"message":` + mustJSON(msg) + `}}`))
		}
	}
	for _, c := range []struct {
		name  string
		h     http.HandlerFunc
		calls string
		kinds string
	}{
		{"unsupported operation", rpcErr(-32004, "unsupported operation"), "SendStreamingMessage,SendMessage", "started,final"},
		{"method not found", rpcErr(-32601, "method not found"), "SendStreamingMessage,SendMessage", "started,final"},
		{"another error", rpcErr(-32000, "the model refused"), "SendStreamingMessage", "started,error"},
		{"not JSON", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<html>oops"))
		}, "SendStreamingMessage", "started,error"},
		{"JSON that is no answer", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{}}`))
		}, "SendStreamingMessage", "started,error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newFakeGate(t, c.h)
			r := newStreamRig(t, g)
			resp := r.post(t, context.Background(), "hi")
			evs, raw := readAll(t, resp.Body)
			resp.Body.Close()
			if names(evs) != c.kinds || g.seen() != c.calls {
				t.Fatalf("events %s, the gate saw %s", names(evs), g.seen())
			}
			if strings.Contains(raw, "the model refused") || strings.Contains(raw, "oops") {
				t.Fatalf("text of the gate reached the browser: %s", raw)
			}
		})
	}
}

// M4: a fallback that ends in an error is audited as failed
func TestAFallbackThatFailsIsAuditedAsFailed(t *testing.T) {
	g := newFakeGate(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
	g.send = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) }
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "hi")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if names(evs) != "started,error" || !strings.Contains(evs[1].Data, "budget_or_rate_limit") {
		t.Fatalf("events = %s", names(evs))
	}
	if g.seen() != "SendStreamingMessage,SendMessage" {
		t.Fatalf("the gate saw %s", g.seen())
	}
	if a := r.auditOutcome(t); a["outcome"] != "failed" {
		t.Fatalf("audit = %v", a)
	}
}

// the drain arrives while the fallback call is in flight
func TestShutdownDuringTheFallbackCall(t *testing.T) {
	g := newFakeGate(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) })
	var inSend sync.WaitGroup
	inSend.Add(1)
	var once sync.Once
	g.send = func(w http.ResponseWriter, r *http.Request) {
		once.Do(inSend.Done)
		<-r.Context().Done()
	}
	r := newStreamRig(t, g)
	resp := r.post(t, context.Background(), "go")
	defer resp.Body.Close()
	inSend.Wait()
	r.srv.BeginDrain()
	r.srv.CutStreams() // the end of the drain
	evs, _ := readAll(t, resp.Body)
	if names(evs) != "started,error" || !strings.Contains(evs[1].Data, `"code":"server_shutdown"`) {
		t.Fatalf("events = %s", names(evs))
	}
	if g.seen() != "SendStreamingMessage,SendMessage" {
		t.Fatalf("the gate saw %s", g.seen())
	}
	waitFor(t, "the slot", 2*time.Second, func() bool { return r.srv.OpenStreams() == 0 })
	if a := r.auditOutcome(t); a["outcome"] != "failed" {
		t.Fatalf("audit = %v", a)
	}
}

// L5: the fallback fits in what is left of the turn's time
func TestFallbackFitsInTheTurnsTimeBudget(t *testing.T) {
	g := newFakeGate(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(300 * time.Millisecond): // the streamed attempt uses half of the budget, then ends with no byte
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
	})
	g.send = func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() } // the fallback would take for ever
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundTimeout = 600 * time.Millisecond })
	t0 := time.Now()
	resp := r.post(t, context.Background(), "go")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if d := time.Since(t0); d > 1100*time.Millisecond {
		t.Fatalf("the turn took %s: the fallback started a fresh full timeout", d)
	}
	last := evs[len(evs)-1]
	if last.Name != "error" || !strings.Contains(last.Data, `"code":"timeout"`) {
		t.Fatalf("events = %s %s", names(evs), last.Data)
	}
}

// a panic while an event is written frees the slot and stops the helper goroutine
type panicSender struct{}

func (panicSender) Send(context.Context, playground.Request) (playground.Reply, error) {
	return playground.Reply{}, nil
}

func (panicSender) SendStream(_ context.Context, _ playground.Request, h playground.StreamHooks) error {
	_ = h.Emit(playground.Event{Kind: playground.KindStarted, TraceID: "t"})
	panic("boom while an event is written")
}

func TestAPanicFreesTheSlotAndStopsTheHelper(t *testing.T) {
	before := runtime.NumGoroutine()
	r := newRig(t, func(o *rigOpt) {
		o.fake = true
		o.mod = func(so *server.Options) {
			so.Playground, so.PlaygroundStream, so.PlaygroundMaxTurns = panicSender{}, true, 1
			so.StreamHeartbeat = 10 * time.Millisecond
		}
	})
	for i := 0; i < 3; i++ { // the one slot is free again each time
		req, _ := http.NewRequest("POST", r.ts.URL+msgPath, strings.NewReader(`{"message":"hi"}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")
		resp, err := (&http.Client{Transport: &http.Transport{DisableKeepAlives: true}}).Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			if resp.StatusCode == 429 {
				t.Fatalf("turn %d: the slot was not freed after a panic", i)
			}
		}
	}
	if r.srv.OpenStreams() != 0 {
		t.Fatalf("open streams = %d", r.srv.OpenStreams())
	}
	waitFor(t, "goroutines to settle", 3*time.Second, func() bool { return runtime.NumGoroutine() <= before+4 })
}

// Accept: q=0 means "not this type"; the header is read as a list, case-insensitively
func TestAcceptHeaderIsParsed(t *testing.T) {
	for accept, stream := range map[string]bool{
		"text/event-stream":                   true,
		"TEXT/Event-Stream":                   true,
		"application/json, text/event-stream": true,
		"text/event-stream;q=0":               false,
		"text/event-stream; q=0.0":            false,
		"text/event-stream;q=0.5":             true,
		"text/event-stream;q=0, text/html":    false,
		"text/event-stream-not":               false,
		"":                                    false,
		"*/*":                                 false,
		"text/event-stream;q=0, text/event-stream": true,
	} {
		g := newFakeGate(t, slowSSE(fixtureSSE(t, "stream-no-tool.sse"), 0))
		r := newStreamRig(t, g)
		resp, b := r.do(t, "POST", msgPath, map[string]any{"message": "hi"}, "Accept", accept)
		got := resp.Header.Get("Content-Type") == "text/event-stream"
		if got != stream {
			t.Fatalf("Accept %q: stream = %v, want %v (%s)", accept, got, stream, string(b)[:min(len(b), 60)])
		}
	}
}

// L3: one session may hold a quarter of the turns, at least one
func TestPerSessionCapOnStreamedTurns(t *testing.T) {
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-no-tool.sse"))[0]))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundMaxTurns = 8 }) // a quarter: 2
	ctx, cancel := context.WithCancel(context.Background())
	var open []*http.Response
	for i := 0; i < 2; i++ {
		open = append(open, r.post(t, ctx, "hold"))
	}
	// OpenStreams counts a turn before it calls the gate: wait for both calls, or the check of what the gate saw races them
	waitFor(t, "two open streams at the gate", 3*time.Second, func() bool {
		return r.srv.OpenStreams() == 2 && g.seen() == "SendStreamingMessage,SendStreamingMessage"
	})
	resp := r.post(t, context.Background(), "third")
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 429 || errCode(t, b) != "busy" || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("%s %s", resp.Status, b)
	}
	if g.seen() != "SendStreamingMessage,SendStreamingMessage" {
		t.Fatalf("the refused turn reached the gate: %s", g.seen())
	}
	cancel()
	for _, o := range open {
		o.Body.Close()
	}
	waitFor(t, "the slots", 3*time.Second, func() bool { return r.srv.OpenStreams() == 0 })
	g.setStream(slowSSE(fixtureSSE(t, "stream-no-tool.sse"), 0))
	resp = r.post(t, context.Background(), "again")
	evs, _ := readAll(t, resp.Body)
	resp.Body.Close()
	if evs[len(evs)-1].Name != "final" {
		t.Fatalf("after the first two ended: %s", names(evs))
	}
}

// OpenStreams reaching 0 must mean the session slots are free: a client that sees the count drop (or the stream end) sends the next turn at once
func TestOpenStreamsDropsAfterTheSessionSlotIsFree(t *testing.T) {
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-no-tool.sse"))[0]))
	r := newStreamRig(t, g)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := r.post(t, ctx, "hold")
	defer first.Body.Close()
	waitFor(t, "one open stream", 3*time.Second, func() bool { return r.srv.OpenStreams() == 1 })
	unlock := r.srv.HoldSessionLock() // the stream cannot give its session slot back while the test holds this
	cancel()
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		if n := r.srv.OpenStreams(); n != 1 {
			unlock()
			t.Fatalf("OpenStreams = %d while the session slot is still held", n)
		}
		time.Sleep(5 * time.Millisecond)
	}
	unlock()
	waitFor(t, "the stream to end", 3*time.Second, func() bool { return r.srv.OpenStreams() == 0 })
}

func TestPerSessionCapIsAtLeastOne(t *testing.T) {
	g := newFakeGate(t, hangAfter(frames(fixtureSSE(t, "stream-no-tool.sse"))[0]))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundMaxTurns = 2 }) // a quarter of 2 is 0: one
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first := r.post(t, ctx, "hold")
	defer first.Body.Close()
	waitFor(t, "one open stream", 3*time.Second, func() bool { return r.srv.OpenStreams() == 1 })
	resp := r.post(t, context.Background(), "second")
	resp.Body.Close()
	if resp.StatusCode != 429 {
		t.Fatalf("second turn of one session: %s", resp.Status)
	}
}

// the first frame of the stream is a JSON-RPC error: only "not supported" sends the turn again
func TestFirstFrameErrorFallsBackOnlyWhenNotSupported(t *testing.T) {
	first := func(code int, msg string) string {
		return "data: " + `{"jsonrpc":"2.0","id":1,"error":{"code":` + mustJSON(code) + `,"message":` + mustJSON(msg) + `}}` + "\n\n"
	}
	for _, c := range []struct {
		name, frame, calls, kinds string
	}{
		{"not supported", first(-32004, "unsupported operation"), "SendStreamingMessage,SendMessage", "started,final"},
		{"method not found", first(-32601, "method not found"), "SendStreamingMessage,SendMessage", "started,final"},
		{"an internal error", first(-32603, "internal error: the tool ran"), "SendStreamingMessage", "started,error"},
		{"another error", first(-32000, "the model refused"), "SendStreamingMessage", "started,error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := newFakeGate(t, slowSSE(c.frame, 0))
			r := newStreamRig(t, g)
			resp := r.post(t, context.Background(), "hi")
			evs, raw := readAll(t, resp.Body)
			resp.Body.Close()
			if names(evs) != c.kinds || g.seen() != c.calls {
				t.Fatalf("events %s, the gate saw %s", names(evs), g.seen())
			}
			if strings.Contains(raw, "the tool ran") || strings.Contains(raw, "the model refused") {
				t.Fatalf("text of the gate reached the browser: %s", raw)
			}
		})
	}
}
