package playground

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// streamGate is a fake gate for SendStream: it records the request and answers as the test says.
type streamGate struct {
	method, accept, path, user string
	handler                    http.HandlerFunc
}

func (g *streamGate) server(t *testing.T) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Method string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		g.method, g.accept, g.path, g.user = body.Method, r.Header.Get("Accept"), r.URL.Path, r.Header.Get("X-User-Id")
		g.handler(w, r)
	}))
	t.Cleanup(s.Close)
	return s
}

func sseHandler(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(body))
	}
}

// collect runs SendStream and returns what it did.
type streamRun struct {
	events []Event
	opened int
	err    error
}

func runStream(t *testing.T, url string, ctx context.Context) streamRun {
	t.Helper()
	g := newGate(url, tokenFile(t, "tok-1"))
	var r streamRun
	r.err = g.SendStream(ctx, req(), StreamHooks{
		Opened: func() { r.opened++ },
		Emit:   func(e Event) error { r.events = append(r.events, e); return nil },
	})
	return r
}

func TestSendStreamHappyPath(t *testing.T) {
	sg := &streamGate{handler: sseHandler(string(fixture(t, "stream-tools.sse")))}
	srv := sg.server(t)
	r := runStream(t, srv.URL, context.Background())
	if r.err != nil {
		t.Fatal(r.err)
	}
	if sg.method != "SendStreamingMessage" || sg.accept != "text/event-stream" || sg.path != "/agents/kagent/a" || sg.user != "console:x" {
		t.Fatalf("request = %+v", sg)
	}
	if r.opened != 1 {
		t.Fatalf("Opened called %d times, want 1", r.opened)
	}
	if len(r.events) < 5 || r.events[0].Kind != KindStarted || r.events[len(r.events)-1].Kind != KindFinal {
		t.Fatalf("events = %d, first %q", len(r.events), r.events[0].Kind)
	}
	if len(r.events[0].TraceID) != 32 {
		t.Fatalf("started trace id = %q", r.events[0].TraceID)
	}
}

func TestSendStreamFallbackClasses(t *testing.T) {
	refused := `data: {"jsonrpc":"2.0","id":1,"error":{"code":-32004,"message":"not supported"}}` + "\n\n"
	for _, c := range []struct {
		name    string
		h       http.HandlerFunc
		opened  int
		wantMsg string
	}{
		{"403 for the method", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }, 0, ""},
		{"a JSON answer that says the method is not supported", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","error":{"code":-32601,"message":"method not found"}}`))
		}, 0, ""},
		{"a JSON-RPC error as the first frame", sseHandler(refused), 1, ""},
		{"a stream with no byte", sseHandler(""), 1, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			sg := &streamGate{handler: c.h}
			r := runStream(t, sg.server(t).URL, context.Background())
			if !errors.Is(r.err, ErrFallback) {
				t.Fatalf("err = %v, want ErrFallback", r.err)
			}
			if len(r.events) != 0 {
				t.Fatalf("events were sent before a fallback: %+v", r.events)
			}
			if r.opened != c.opened {
				t.Fatalf("Opened = %d, want %d", r.opened, c.opened)
			}
		})
	}
}

func TestSendStreamNoFallbackAfterABytewasRead(t *testing.T) {
	sg := &streamGate{handler: sseHandler(": hb\n\n")} // a comment, then the end: the agent may already be working
	r := runStream(t, sg.server(t).URL, context.Background())
	if errors.Is(r.err, ErrFallback) || !errors.Is(r.err, ErrNoFirstEvent) {
		t.Fatalf("err = %v, want ErrNoFirstEvent and not a fallback", r.err)
	}
	if len(r.events) != 2 || r.events[0].Kind != KindStarted || r.events[1].Kind != KindError {
		t.Fatalf("events = %+v", r.events)
	}
}

func TestSendStreamStatusErrorsAreNotFallbacks(t *testing.T) {
	for code, want := range map[int]string{401: "gate_rejected_token", 404: "agent_not_found", 429: "budget_or_rate_limit", 503: "gate_busy"} {
		sg := &streamGate{handler: func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }}
		r := runStream(t, sg.server(t).URL, context.Background())
		var pe *Error
		if !errors.As(r.err, &pe) || pe.Code != want || errors.Is(r.err, ErrFallback) {
			t.Fatalf("status %d: err = %v, want %s", code, r.err, want)
		}
		if len(r.events) != 0 || r.opened != 0 {
			t.Fatalf("status %d: events %d opened %d", code, len(r.events), r.opened)
		}
	}
}

func TestSendStreamCancelClosesTheUpstreamAndReturns(t *testing.T) {
	var closed atomic.Bool
	sg := &streamGate{handler: func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		_, _ = w.Write([]byte(": hb\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done() // the gate sees its caller go
		closed.Store(true)
	}}
	srv := sg.server(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan streamRun, 1)
	go func() { done <- runStream(t, srv.URL, ctx) }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	select {
	case r := <-done:
		if !errors.Is(r.err, context.Canceled) {
			t.Fatalf("err = %v", r.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SendStream did not return after the context was cancelled")
	}
	deadline := time.Now().Add(3 * time.Second)
	for !closed.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !closed.Load() {
		t.Fatal("the upstream connection was not closed")
	}
}

func TestSendStreamHostileStatusBodyIsNotCopied(t *testing.T) {
	sg := &streamGate{handler: func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(502)
		_, _ = w.Write([]byte("SECRET-FROM-GATE"))
	}}
	r := runStream(t, sg.server(t).URL, context.Background())
	var pe *Error
	if !errors.As(r.err, &pe) || strings.Contains(pe.Message+pe.Detail, "SECRET") {
		t.Fatalf("err = %v", r.err)
	}
}

func TestSendStreamReadsAJSONTaskAsTheAnswer(t *testing.T) {
	sg := &streamGate{handler: func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(completed))
	}}
	r := runStream(t, sg.server(t).URL, context.Background())
	if r.err != nil {
		t.Fatal(r.err)
	}
	if len(r.events) != 2 || r.events[0].Kind != KindStarted || r.events[1].Kind != KindFinal || r.events[0].ContextID != "ctx-1" {
		t.Fatalf("events = %+v", r.events)
	}
	if r.opened != 0 {
		t.Fatalf("Opened = %d", r.opened)
	}
}

func TestSendStreamAnUndecodableOKAnswerIsAnErrorAndNotAFallback(t *testing.T) {
	for _, body := range []string{"<html>", `{"jsonrpc":"2.0","id":"1","error":{"code":-32000,"message":"boom"}}`, `{"result":{}}`} {
		sg := &streamGate{handler: func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(body))
		}}
		r := runStream(t, sg.server(t).URL, context.Background())
		var pe *Error
		if errors.Is(r.err, ErrFallback) || !errors.As(r.err, &pe) || len(r.events) != 2 || r.events[1].Kind != KindError {
			t.Fatalf("%q: err = %v events = %+v", body, r.err, r.events)
		}
	}
}
