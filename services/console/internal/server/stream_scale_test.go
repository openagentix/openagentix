package server_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/server"
)

// The cost of an open stream, measured (ADR 0007 Amendment 3, decision 3). One process holds the console, the fake gate and all the clients, so the
// numbers are an upper bound for the console alone. The bounds below are stated with room; the logged numbers are what was measured.

type heapSample struct {
	inuse, alloc uint64
	goroutines   int
}

func heapNow() heapSample {
	runtime.GC()
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return heapSample{m.HeapInuse, m.HeapAlloc, runtime.NumGoroutine()}
}

// peakMeter samples HeapInuse while it runs.
type peakMeter struct {
	stop chan struct{}
	done chan struct{}
	max  atomic.Uint64
}

func startPeak() *peakMeter {
	p := &peakMeter{stop: make(chan struct{}), done: make(chan struct{})}
	go func() {
		defer close(p.done)
		for {
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			if m.HeapInuse > p.max.Load() {
				p.max.Store(m.HeapInuse)
			}
			select {
			case <-p.stop:
				return
			case <-time.After(15 * time.Millisecond):
			}
		}
	}()
	return p
}

func (p *peakMeter) end() uint64 { close(p.stop); <-p.done; return p.max.Load() }

// holdThenFinish is a gate that sends the first frames, holds until released, then sends the rest. finalAnswer, when set, is the text of the final
// frame (so a test can use the largest answer the console reads).
func holdThenFinish(t *testing.T, release chan struct{}, reached *atomic.Int32, finalAnswer string) http.HandlerFunc {
	fx := frames(fixtureSSE(t, "stream-tools.sse"))
	fin := fx[len(fx)-1]
	if finalAnswer != "" {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"task": map[string]any{"id": "task-0001", "contextId": "ctx-0001",
			"status":    map[string]any{"state": "TASK_STATE_COMPLETED"},
			"artifacts": []any{map[string]any{"parts": []any{map[string]any{"text": finalAnswer}}}}}}})
		fin = "data: " + string(b) + "\n\n"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		for _, f := range fx[:len(fx)-1] {
			_, _ = io.WriteString(w, f)
		}
		w.(http.Flusher).Flush()
		reached.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, fin)
	}
}

// drainClient reads a stream in small steps (the client holds almost nothing) and reports whether it saw the first event and a final.
func drainClient(ctx context.Context, url string, first, finals *atomic.Int32, errs *atomic.Int32) {
	b, _ := json.Marshal(map[string]any{"message": "scale"})
	req, _ := http.NewRequestWithContext(ctx, "POST", url+msgPath, bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		errs.Add(1)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		errs.Add(1)
		return
	}
	br := bufio.NewReaderSize(resp.Body, 4096)
	sawFirst, atLineStart := false, true
	for {
		line, err := br.ReadSlice('\n')
		if atLineStart && !sawFirst && strings.HasPrefix(string(line), "event: started") {
			sawFirst = true
			first.Add(1)
		}
		if atLineStart && strings.HasPrefix(string(line), "event: final") {
			finals.Add(1)
		}
		atLineStart = !errors.Is(err, bufio.ErrBufferFull)
		if err != nil && !errors.Is(err, bufio.ErrBufferFull) {
			return
		}
	}
}

func scale(t *testing.T, n, maxTurns int, finalAnswer string) {
	t.Helper()
	release := make(chan struct{})
	var reached, first, finals, errs atomic.Int32
	g := newFakeGate(t, holdThenFinish(t, release, &reached, finalAnswer))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundMaxTurns = maxTurns; o.PlaygroundSessionCap = maxTurns })
	http.DefaultClient.CloseIdleConnections()
	base := heapNow()
	peak := startPeak()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); drainClient(ctx, r.ts.URL, &first, &finals, &errs) }()
	}
	waitFor(t, "all streams open", 30*time.Second, func() bool { return int(reached.Load()) == n && int(first.Load()) == n })
	if r.srv.OpenStreams() != n {
		t.Fatalf("open streams = %d, want %d", r.srv.OpenStreams(), n)
	}
	held := heapNow()
	close(release)
	wg.Wait()
	peakInuse := peak.end()
	after := heapNow()
	if int(finals.Load()) != n || errs.Load() != 0 {
		t.Fatalf("finals %d of %d, errors %d", finals.Load(), n, errs.Load())
	}
	waitFor(t, "the slots to be free", 5*time.Second, func() bool { return r.srv.OpenStreams() == 0 })
	mib := func(b uint64) float64 { return float64(b) / (1 << 20) }
	delta := int64(held.inuse) - int64(base.inuse)
	t.Logf("n=%d final=%dKiB: heap in use at hold +%.1f MiB (%.2f MiB per stream), peak +%.1f MiB, after +%.1f MiB; goroutines base %d, held %d, after %d",
		n, len(finalAnswer)>>10, float64(delta)/(1<<20), float64(delta)/float64(n)/(1<<20), mib(peakInuse)-mib(base.inuse), mib(after.inuse)-mib(base.inuse),
		base.goroutines, held.goroutines, after.goroutines)
	// the bounds: at hold, an open stream costs under 1 MiB in this process (client, console and fake gate together); at the peak with the largest
	// answer, under 12 MiB (the final is held as the reply, as its encoded frame and in the client's buffer); after the end it is given back
	perHold := float64(delta) / float64(n)
	if perHold > 1<<20 {
		t.Errorf("an open stream holds %.2f MiB, bound 1 MiB", perHold/(1<<20))
	}
	if finalAnswer != "" {
		if per := (float64(peakInuse) - float64(base.inuse)) / float64(n); per > 12<<20 {
			t.Errorf("a stream with the largest answer peaks at %.2f MiB each, bound 12 MiB", per/(1<<20))
		}
	}
	if grown := int64(after.goroutines) - int64(base.goroutines); grown > 40 {
		t.Errorf("%d goroutines are left after the streams ended", grown)
	}
}

func TestScale32ConcurrentStreams(t *testing.T) { scale(t, 32, 32, "") }

// the largest answer the console reads (1 MiB) in each of 32 streams that finish together
func TestScale32StreamsWithTheLargestAnswer(t *testing.T) {
	scale(t, 32, 32, strings.Repeat("a", 1000<<10))
}

// 200 streams with maxTurns raised (the tested range of the amendment)
func TestScale200ConcurrentStreams(t *testing.T) {
	if testing.Short() {
		t.Skip("200 streams take a few seconds and many sockets")
	}
	scale(t, 200, 200, "")
}

func TestScaleTurnLimitAboveTheCapIsRefused(t *testing.T) {
	release := make(chan struct{})
	var reached, first, finals, errs atomic.Int32
	g := newFakeGate(t, holdThenFinish(t, release, &reached, ""))
	r := newStreamRig(t, g, func(o *server.Options) { o.PlaygroundMaxTurns = 5; o.PlaygroundSessionCap = 5 })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); drainClient(ctx, r.ts.URL, &first, &finals, &errs) }()
	}
	waitFor(t, "five open", 5*time.Second, func() bool { return first.Load() == 5 })
	resp := r.post(t, context.Background(), "one more")
	resp.Body.Close()
	if resp.StatusCode != 429 {
		t.Fatalf("the sixth turn: %s", resp.Status)
	}
	close(release)
	wg.Wait()
}
