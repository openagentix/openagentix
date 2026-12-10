package main

import (
	"bufio"
	"net/http"
	"strings"
	"testing"
	"time"
)

// SIGTERM during a streamed turn that is longer than the drain (1 s here): the stream is not cut at once; at the end of the drain it ends with an error event
// (server_shutdown), not with a cut connection (ADR 0024 amendment of 2026-12-10, ADR 0007 Amendment 3).
func TestStopEndsAnOpenStreamWithAShutdownEvent(t *testing.T) {
	addr, _, stop := start(t, map[string]string{"CONSOLE_DEV_FAKE": "1", "CONSOLE_ADDR": "127.0.0.1:0", "CONSOLE_DEV_FAKE_SETTLE": "0", "CONSOLE_PLAYGROUND_STREAM": "1", "CONSOLE_DRAIN_SECONDS": "1"})
	req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/agents/researcher/messages", strings.NewReader(`{"message":"hello"}`))
	req.Header.Set("Authorization", "Bearer demo-token")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	lines := make(chan string, 256)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	for started := false; !started; {
		select {
		case l := <-lines:
			started = strings.HasPrefix(l, "event: started") // the stream starts with a comment line
		case <-time.After(3 * time.Second):
			t.Fatal("no first event")
		}
	}
	t0 := time.Now()
	go stop()
	var all []string
	for l := range lines {
		all = append(all, l)
	}
	if d := time.Since(t0); d < 700*time.Millisecond || d > 4*time.Second {
		t.Fatalf("the stream took %s to end: it should run on until the 1 s drain is over", d)
	}
	joined := strings.Join(all, "\n")
	if !strings.Contains(joined, "event: error") || !strings.Contains(joined, `"code":"server_shutdown"`) || strings.Contains(joined, "event: final") {
		t.Fatalf("the stream did not end with the shutdown error:\n%s", joined)
	}
}

func TestDemoStreamIsOffUnlessAsked(t *testing.T) {
	addr, _, stop := start(t, map[string]string{"CONSOLE_DEV_FAKE": "1", "CONSOLE_ADDR": "127.0.0.1:0", "CONSOLE_DEV_FAKE_SETTLE": "0"})
	defer stop()
	req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/agents/assistant/messages", strings.NewReader(`{"message":"hello"}`))
	req.Header.Set("Authorization", "Bearer demo-token")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("content type %q", ct)
	}
}

// SIGTERM during a streamed turn that is shorter than the drain: the stream runs to its final event, and the process stops after it.
func TestStopLetsAnOpenStreamFinishWithinTheDrain(t *testing.T) {
	addr, _, stop := start(t, map[string]string{"CONSOLE_DEV_FAKE": "1", "CONSOLE_ADDR": "127.0.0.1:0", "CONSOLE_DEV_FAKE_SETTLE": "0", "CONSOLE_PLAYGROUND_STREAM": "1", "CONSOLE_DRAIN_SECONDS": "20"})
	req, _ := http.NewRequest("POST", "http://"+addr+"/api/v1/agents/researcher/messages", strings.NewReader(`{"message":"hello"}`))
	req.Header.Set("Authorization", "Bearer demo-token")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := make(chan string, 256)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	for started := false; !started; {
		select {
		case l := <-lines:
			started = strings.HasPrefix(l, "event: started")
		case <-time.After(3 * time.Second):
			t.Fatal("no first event")
		}
	}
	go stop()
	var all []string
	for l := range lines {
		all = append(all, l)
	}
	joined := strings.Join(all, "\n")
	if !strings.Contains(joined, "event: final") || strings.Contains(joined, "server_shutdown") {
		t.Fatalf("the stream in flight did not run to its final event:\n%s", joined)
	}
}
