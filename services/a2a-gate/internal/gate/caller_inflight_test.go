package gate

import (
	"io"
	"net/http"
	"sync"
	"testing"
	"time"
)

func userHdr(u string) map[string]string { return map[string]string{"X-User-Id": u} }

// holdUpstream blocks every request that reaches the runtime until release is called.
func holdUpstream(r *rig) (release func()) {
	ch := make(chan struct{})
	var once sync.Once
	r.handle = func(w http.ResponseWriter, req *http.Request) { <-ch; io.WriteString(w, "{}") }
	return func() { once.Do(func() { close(ch) }) }
}

func waitUpstream(t *testing.T, r *rig, n int) {
	t.Helper()
	for i := 0; i < 300 && len(r.upstreamCalls()) < n; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if got := len(r.upstreamCalls()); got < n {
		t.Fatalf("only %d requests reached the runtime, want %d", got, n)
	}
}

func TestOneCallerCannotTakeEverySharedSlot(t *testing.T) {
	r := newRig(t, func(o *Options) { o.MaxInFlight = 4 }) // a caller without its own cap gets 3 of the 4
	release := holdUpstream(r)
	defer release()
	done := make(chan int, 4)
	for i := 0; i < 3; i++ {
		go func() {
			resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("c"))
			done <- resp.StatusCode
		}()
	}
	waitUpstream(t, r, 3)
	resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("c"))
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("the caller's fourth request: status %d, want 429 with Retry-After", resp.StatusCode)
	}
	// another caller still has the last shared slot
	go func() {
		resp, _ := r.do("POST", agentPath, tokSchedule, userHdr("schedule:x"), msg("c"))
		done <- resp.StatusCode
	}()
	waitUpstream(t, r, 4)
	release()
	for i := 0; i < 4; i++ {
		if st := <-done; st != 200 {
			t.Errorf("held request ended with %d", st)
		}
	}
	var busy int
	for _, l := range r.auditLines() {
		if l["reason"] == "caller_busy" && l["caller"] == "bridge" {
			busy++
		}
	}
	if busy != 1 {
		t.Errorf("caller_busy audit lines = %d, want 1", busy)
	}
	r.handle = nil // the slots come back
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("c")); resp.StatusCode != 200 {
		t.Errorf("after the others finished: %d", resp.StatusCode)
	}
}

func TestCallerRuleSetsItsOwnCap(t *testing.T) {
	r := newRig(t, nil) // the reader rule says maxInFlight 2; the default of 96 of 128 would not stop the third (the cap is per replica)
	release := holdUpstream(r)
	defer release()
	done := make(chan int, 2)
	for i := 0; i < 2; i++ {
		go func() {
			resp, _ := r.do("POST", agentPath, tokReader, userHdr("telegram:1"), msg("c"))
			done <- resp.StatusCode
		}()
	}
	waitUpstream(t, r, 2)
	if resp, _ := r.do("POST", agentPath, tokReader, userHdr("telegram:1"), msg("c")); resp.StatusCode != 429 {
		t.Fatalf("third request of a caller with maxInFlight 2: %d", resp.StatusCode)
	}
	release()
	for i := 0; i < 2; i++ {
		<-done
	}
}

func TestCallerCapAlsoCoversStalledBodies(t *testing.T) {
	// requests whose bodies never arrive hold the caller's slots until the sniff timeout; one more from that caller is refused
	r := newRig(t, func(o *Options) { o.MaxInFlight = 4; o.SniffTimeout = 2 * time.Second })
	for i := 0; i < 3; i++ {
		c := rawConn(t, r.srv.URL)
		defer c.Close()
		io.WriteString(c, "POST "+agentPath+" HTTP/1.1\r\nHost: x\r\nAuthorization: Bearer "+tokBridge+"\r\nX-User-Id: telegram:1\r\nContent-Length: 500\r\n\r\n{")
	}
	time.Sleep(300 * time.Millisecond)
	if resp, _ := r.do("POST", agentPath, tokBridge, userHdr("telegram:1"), msg("c")); resp.StatusCode != 429 {
		t.Fatalf("a caller with three stalled bodies: %d, want 429", resp.StatusCode)
	}
}
