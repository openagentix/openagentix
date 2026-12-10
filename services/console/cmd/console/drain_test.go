package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A rolling restart sends SIGTERM while a Playground turn is in flight: the server stops accepting and lets that turn finish (ADR 0024).
// The demo Playground answers after 700 ms; the stop comes 150 ms after the request starts.
func TestStopDrainsAPlaygroundTurnInFlight(t *testing.T) {
	addr, _, stop := start(t, map[string]string{"CONSOLE_DEV_FAKE": "1", "CONSOLE_ADDR": "127.0.0.1:0", "CONSOLE_DEV_FAKE_SETTLE": "0"})
	type result struct {
		code int
		body string
		err  error
	}
	res := make(chan result, 1)
	go func() {
		req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/agents/assistant/messages", strings.NewReader(`{"message":"hello"}`))
		req.Header.Set("Authorization", "Bearer demo-token")
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			res <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		res <- result{code: resp.StatusCode, body: string(b)}
	}()
	time.Sleep(150 * time.Millisecond)
	stop() // SIGTERM: returns when run has returned
	r := <-res
	if r.err != nil || r.code != 200 || !strings.Contains(r.body, "answer") {
		t.Fatalf("the turn in flight was cut: %+v", r)
	}
	if _, err := http.Get("http://" + addr + "/healthz"); err == nil {
		t.Fatal("the server still accepts connections after the stop")
	}
}
