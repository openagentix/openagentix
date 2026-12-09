package playground

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
)

// bigFinal is a final task frame of about 1 MiB: the answer (500 KiB) twice, once in an artifact and once in the history, as a long turn has it.
func bigFinal() string {
	big := strings.Repeat("a", 500<<10)
	return taskFrame("TASK_STATE_COMPLETED", map[string]any{
		"artifacts": []any{map[string]any{"parts": []any{textPart(big)}}},
		"history":   []any{map[string]any{"role": "ROLE_USER", "parts": []any{textPart(big)}}},
	})
}

// maxStreamPeak is the bound on the live heap that one stream adds while it reads, maps and encodes a 1 MiB final frame (the measured number
// is in the log line of the test and in the pull request). maxStreamAlloc bounds all bytes allocated for it.
const (
	maxStreamPeak = 4 << 20
	// measured for a 1 MiB final frame: 3.04 MiB allocated and a peak live heap of 2.06 MiB (2.5 to 3.0 MiB in some runs: the sample counts garbage the collector has not freed yet); with -race
	// 4.03 MiB and 2.52 MiB. The bounds have room for that.
	maxStreamAlloc = 6 << 20
)

// heapPeak runs f and returns the highest live heap it saw above the heap before, sampled while f runs with the collector set to run often,
// and the bytes allocated in all.
func heapPeak(f func()) (peak, allocated uint64) {
	old := debug.SetGCPercent(5)
	defer debug.SetGCPercent(old)
	runtime.GC()
	var base runtime.MemStats
	runtime.ReadMemStats(&base)
	stop, done := make(chan struct{}), make(chan uint64)
	go func() {
		var hi uint64
		var m runtime.MemStats
		for {
			select {
			case <-stop:
				done <- hi
				return
			default:
				runtime.ReadMemStats(&m)
				if m.HeapAlloc > hi {
					hi = m.HeapAlloc
				}
				runtime.Gosched()
			}
		}
	}()
	f()
	close(stop)
	hi := <-done
	var after runtime.MemStats
	runtime.ReadMemStats(&after)
	if hi > base.HeapAlloc {
		peak = hi - base.HeapAlloc
	}
	return peak, after.TotalAlloc - base.TotalAlloc
}

func TestStreamMemory(t *testing.T) {
	in := bigFinal()
	if len(in) < 1000<<10 || len(in) > MaxFrameBytes {
		t.Fatalf("test frame is %d bytes", len(in))
	}
	var final Event
	run := func() {
		err := Stream(context.Background(), strings.NewReader(in), opts(), func(e Event) error {
			if e.Kind == KindFinal {
				final = e
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	run() // warm up
	var peak, alloc uint64
	for i := 0; i < 3; i++ { // the highest of three runs: a sample can miss the top
		p, a := heapPeak(run)
		peak, alloc = max(peak, p), max(alloc, a)
	}
	t.Logf("a stream with a %d byte final frame: peak live heap %.2f MiB, %.2f MiB allocated in all (the final event is %.2f MiB)",
		len(in), float64(peak)/(1<<20), float64(alloc)/(1<<20), float64(len(final.Encoded))/(1<<20))
	if peak > maxStreamPeak || alloc > maxStreamAlloc {
		t.Errorf("peak %d (bound %d), allocated %d (bound %d)", peak, maxStreamPeak, alloc, maxStreamAlloc)
	}
	if final.Encoded == nil {
		t.Fatal("the final event has no encoded frame")
	}
	// the route writes the encoded frame as it is: no second encode
	var w bytes.Buffer
	if err := EncodeEvent(&w, final); err != nil || !bytes.Equal(w.Bytes(), final.Encoded) {
		t.Fatalf("EncodeEvent did not write the encoded frame: %v", err)
	}
}

func TestEncodedFinalEqualsEncodingTheValue(t *testing.T) {
	r := stream(t, bytes.NewReader(fixture(t, "stream-tools.sse")), opts())
	fin := r.events[len(r.events)-1]
	if fin.Encoded == nil {
		t.Fatal("no encoded frame")
	}
	again := fin
	again.Encoded = nil
	var a, b bytes.Buffer
	if err := EncodeEvent(&a, fin); err != nil {
		t.Fatal(err)
	}
	if err := EncodeEvent(&b, again); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Fatal("the encoded frame differs from encoding the value")
	}
}

func TestOneMiBLineWithoutNewlineIsBounded(t *testing.T) {
	var read int64
	endless := readerFunc(func(p []byte) (int, error) {
		for i := range p {
			p[i] = 'x'
		}
		read += int64(len(p))
		return len(p), nil
	})
	r := stream(t, endless, opts())
	var pe *Error
	if !errors.As(r.err, &pe) || pe.Code != "response_too_large" || read > MaxFrameBytes+256<<10 {
		t.Fatalf("err %v, read %d", r.err, read)
	}
}

// M2: fallback is safe only when nothing was read.
func TestFallbackClasses(t *testing.T) {
	boom := errors.New("connection reset")
	for _, tc := range []struct {
		name  string
		r     io.Reader
		class error // ErrNothingRead or ErrNoFirstEvent
	}{
		{"no byte, eof", strings.NewReader(""), ErrNothingRead},
		{"no byte, reset", readerFunc(func([]byte) (int, error) { return 0, boom }), ErrNothingRead},
		{"a comment, then eof", strings.NewReader(": hb\n\n"), ErrNoFirstEvent},
		{"a comment, then reset", io.MultiReader(strings.NewReader(": hb\n\n"), readerFunc(func([]byte) (int, error) { return 0, boom })), ErrNoFirstEvent},
		{"half a frame, then eof", strings.NewReader("data: {\"result\""), ErrNoFirstEvent},
		{"a frame of an unknown kind, then eof", strings.NewReader(frame(map[string]any{"x": 1})), ErrNoFirstEvent},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := stream(t, tc.r, opts())
			other := ErrNothingRead
			if tc.class == ErrNothingRead {
				other = ErrNoFirstEvent
			}
			if !errors.Is(r.err, tc.class) || errors.Is(r.err, other) {
				t.Fatalf("err %v", r.err)
			}
			if tc.class == ErrNothingRead && len(r.events) != 0 {
				t.Fatalf("an event was sent: %s", kinds(r))
			}
			if tc.class == ErrNoFirstEvent {
				var pe *Error
				if kinds(r) != "started,error" || !errors.As(r.err, &pe) || pe.Code != "gate_unreachable" {
					t.Fatalf("kinds %s err %v", kinds(r), r.err)
				}
			}
		})
	}
}

// L1
func TestToolNamesAndContextIDAreSafe(t *testing.T) {
	hostile := "get‮gnp.exe\x00\x1b[31m\nname <b>"
	long := strings.Repeat("n", 300)
	in := taskFrame("TASK_STATE_SUBMITTED", map[string]any{"contextId": strings.Repeat("c", 129)}) +
		artifact(nil, callPart("k1", hostile, nil), callPart("k2", long, nil), callPart("k3", "ok_name-1.2:x/y", nil)) +
		taskFrame("TASK_STATE_COMPLETED", map[string]any{"contextId": "ctx‮1",
			"artifacts": []any{map[string]any{"parts": []any{callPart("k1", hostile, nil), callPart("k3", "ok_name-1.2:x/y", nil)}}}})
	r := stream(t, strings.NewReader(in), opts())
	if r.err != nil {
		t.Fatal(r.err)
	}
	names := map[int]string{}
	for _, e := range r.events {
		switch e.Kind {
		case KindStarted:
			if e.ContextID != "" {
				t.Errorf("a context id over 128 characters was passed on")
			}
		case KindTool:
			names[e.N] = e.Name
		case KindFinal:
			rep := e.Final.(Reply)
			if rep.ContextID != "" {
				t.Errorf("an unsafe context id in the reply: %q", rep.ContextID)
			}
			if rep.Tools[0].Name != names[1] {
				t.Errorf("the final tool name %q differs from the event name %q", rep.Tools[0].Name, names[1])
			}
		}
	}
	if names[1] != "get_gnp.exe___31m_name__b_" || names[2] != strings.Repeat("n", 100) || names[3] != "ok_name-1.2:x/y" {
		t.Fatalf("names %q", names)
	}
	for _, n := range names {
		for _, c := range n {
			if !safeChar(c) {
				t.Fatalf("unsafe character %q in %q", c, n)
			}
		}
	}
}

func toolLines(r run) []string {
	var out []string
	for _, e := range r.events {
		if e.Kind == KindTool {
			out = append(out, e.Phase+":"+e.Name+":"+e.Outcome)
		}
	}
	return out
}

// L2
func TestToolResultOrderAndDuplicates(t *testing.T) {
	done := taskFrame("TASK_STATE_COMPLETED", nil)
	ok := map[string]any{"output": 1}
	for _, tc := range []struct {
		name, in string
		want     string
	}{
		{"duplicate result", artifact(nil, callPart("k1", "a", nil)) + artifact(nil, respPart("k1", "a", ok)) + artifact(nil, respPart("k1", "a", map[string]any{"error": "x"})) + done,
			"called:a: done:a:ok"},
		{"duplicate call", artifact(nil, callPart("k1", "a", nil)) + artifact(nil, callPart("k1", "a", nil)) + artifact(nil, respPart("k1", "a", ok)) + done,
			"called:a: done:a:ok"},
		{"result before call", artifact(nil, respPart("k1", "a", ok)) + artifact(nil, callPart("k1", "a", nil)) + done,
			"called:a: done:a:ok"},
		{"result before call, same update", artifact(nil, respPart("k1", "a", ok), callPart("k1", "a", nil)) + done,
			"called:a: done:a:ok"},
		{"result with no call is announced at final", artifact(nil, respPart("k9", "b", map[string]any{"error": "x"})) + done,
			"called:b: done:b:error"},
		{"call with no result is done unknown at final", artifact(nil, callPart("k1", "a", nil)) + done,
			"called:a: done:a:unknown"},
		{"empty id: done unknown at final", artifact(nil, callPart("", "a", nil)) + artifact(nil, respPart("", "a", ok)) + done,
			"called:a: done:a:unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := stream(t, strings.NewReader(taskFrame("TASK_STATE_SUBMITTED", nil)+tc.in), opts())
			if r.err != nil {
				t.Fatal(r.err)
			}
			if got := strings.Join(toolLines(r), " "); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
	// the memory of early results is bounded
	var b strings.Builder
	for i := 0; i < MaxStreamTools*3; i++ {
		b.WriteString(artifact(nil, respPart("r"+strings.Repeat("x", i+1), "t", ok)))
	}
	r := stream(t, strings.NewReader(b.String()+done), opts())
	if n := len(toolLines(r)); n != 2*MaxStreamTools {
		t.Fatalf("tool lines %d, want %d", n, 2*MaxStreamTools)
	}
}

// L4
func TestUsageOneSourceAndTotal(t *testing.T) {
	nested := map[string]any{usageKey: map[string]any{"inputTokens": 100.0, "outputTokens": 20.0, "totalTokens": 5.0}}
	if u := usage(nested); u == nil || u.Total != 120 {
		t.Fatalf("a total below input+output must be raised: %+v", u)
	}
	mixed := map[string]any{usageKey: map[string]any{"inputTokens": 10.0}, usagePrefix + "outputTokens": 999.0}
	if u := usage(mixed); u == nil || u.Output != 0 || u.Input != 10 {
		t.Fatalf("one source only: %+v", u)
	}
	flat := map[string]any{usagePrefix + "inputTokens": 7.0, usagePrefix + "outputTokens": 3.0}
	if u := usage(flat); u == nil || u.Total != 10 {
		t.Fatalf("%+v", u)
	}
	if usage(map[string]any{}) != nil {
		t.Fatal("no usage must be nil")
	}
}

// M3: the sanitiser keeps only what it knows.
func TestSanitiserIsAnAllowlist(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	script, _ := filepath.Abs("../../../../hack/sanitise-a2a-stream.py")
	if _, err := os.Stat(script); err != nil {
		t.Skip("the script is not in this checkout")
	}
	names := filepath.Join(t.TempDir(), "names")
	_ = os.WriteFile(names, []byte("get_pods\n"), 0o600)
	const secret = "canary-for-the-sanitiser-test"
	hostile := `id: ` + secret + "\n" +
		`data: {"jsonrpc":"2.0","id":1,"result":{"task":{"id":"` + secret + `","contextId":"` + secret + `","status":{"state":"` + secret + `","message":{"parts":[{"text":"` + secret + `"}]}},` +
		`"metadata":{"` + secret + `":"` + secret + `","kagent.dev/a2a/user-id":"` + secret + `","https://kagent.dev/extensions/usage/v1":{"inputTokens":` + "1234567" + `,"` + secret + `":"` + secret + `"}},` +
		`"artifacts":[{"parts":[{"data":{"name":"get_pods","id":"` + secret + `","args":{"` + secret + `":"` + secret + `"}},"metadata":{"kagent.dev/a2a/part-type":"` + secret + `"}},` +
		`{"data":{"name":"` + secret + `","id":"x","response":{"` + secret + `":"` + secret + `"}}}]}],"error":{"message":"` + secret + `"}}}}` + "\n\n"
	out := filepath.Join(t.TempDir(), "out.sse")
	cmd := exec.Command(py, "-I", script, "--tool-names", names, "--out", out)
	cmd.Stdin = strings.NewReader(hostile)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("sanitiser failed: %v\n%s", err, b)
	}
	got, _ := os.ReadFile(out)
	if bytes.Contains(got, []byte(secret)) {
		t.Fatalf("the canary survived:\n%s", got)
	}
	for _, want := range []string{"get_pods", "TASK_STATE_", "inputTokens"} {
		if want != "TASK_STATE_" && !bytes.Contains(got, []byte(want)) {
			t.Errorf("%q was dropped:\n%s", want, got)
		}
	}
	// a file part is refused, and no output file is left behind
	bad := filepath.Join(t.TempDir(), "bad.sse")
	cmd = exec.Command(py, "-I", script, "--tool-names", names, "--out", bad)
	cmd.Stdin = strings.NewReader(`data: {"result":{"task":{"artifacts":[{"parts":[{"file":{"uri":"https://x/` + secret + `"}}]}]}}}` + "\n\n")
	if err := cmd.Run(); err == nil {
		t.Fatal("a file part must be refused")
	}
	if _, err := os.Stat(bad); err == nil {
		t.Fatal("a failed run left an output file")
	}
}
