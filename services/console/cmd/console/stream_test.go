package main

import (
	"bufio"
	"net/http"
	"strings"
	"testing"
	"time"
)

// SIGTERM during a streamed turn: the stream ends with an error event (server_shutdown) inside the 10 s drain, not with a cut connection (ADR 0024, Amendment 3).
func TestStopEndsAnOpenStreamWithAShutdownEvent(t *testing.T) {
	addr, _, stop := start(t, map[string]string{"CONSOLE_DEV_FAKE": "1", "CONSOLE_ADDR": "127.0.0.1:0", "CONSOLE_DEV_FAKE_SETTLE": "0", "CONSOLE_PLAYGROUND_STREAM": "1"})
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
	if time.Since(t0) > 5*time.Second {
		t.Fatalf("the stream took %s to end", time.Since(t0))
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
