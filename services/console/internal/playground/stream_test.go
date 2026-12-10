package playground

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"
	"unicode/utf8"
)

const canary = "CANARY-SECRET-7f3a91"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// render is one event as "kind json", the form of the golden files.
func render(t *testing.T, e Event) string {
	t.Helper()
	var b bytes.Buffer
	if err := EncodeEvent(&b, e); err != nil {
		t.Fatalf("encode %+v: %v", e, err)
	}
	s := strings.TrimSuffix(b.String(), "\n\n")
	s = strings.TrimPrefix(s, "event: ")
	return strings.Replace(s, "\ndata: ", " ", 1)
}

type run struct {
	events []Event
	err    error
}

func (r run) lines(t *testing.T) []string {
	var out []string
	for _, e := range r.events {
		out = append(out, render(t, e))
	}
	return out
}

func stream(t *testing.T, in io.Reader, o StreamOptions) run {
	t.Helper()
	var r run
	r.err = Stream(context.Background(), in, o, func(e Event) error { r.events = append(r.events, e); return nil })
	return r
}

func opts() StreamOptions {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return StreamOptions{TraceID: "0123456789abcdef0123456789abcdef", Start: t0, Now: func() time.Time { return t0.Add(1500 * time.Millisecond) }}
}

// frame is one SSE frame holding one JSON-RPC result.
func frame(v any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": v})
	return "data: " + string(b) + "\n\n"
}

func taskFrame(state string, extra map[string]any) string {
	t := map[string]any{"id": "t1", "contextId": "c1", "status": map[string]any{"state": state}}
	for k, v := range extra {
		t[k] = v
	}
	return frame(map[string]any{"task": t})
}

func artifact(meta map[string]any, parts ...map[string]any) string {
	return frame(map[string]any{"artifactUpdate": map[string]any{"taskId": "t1", "contextId": "c1",
		"artifact": map[string]any{"artifactId": "a", "metadata": meta, "parts": parts}}})
}

func callPart(id, name string, args any) map[string]any {
	return map[string]any{"data": map[string]any{"id": id, "name": name, "args": args}}
}
func respPart(id, name string, resp any) map[string]any {
	return map[string]any{"data": map[string]any{"id": id, "name": name, "response": resp}}
}
func textPart(s string) map[string]any { return map[string]any{"text": s} }

var usageMeta = map[string]any{"kagent.dev/a2a/usage": map[string]any{"totalTokenCount": 5}}

func kinds(r run) string {
	var k []string
	for _, e := range r.events {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

func TestFixtureGolden(t *testing.T) {
	for _, tc := range []struct{ in, golden string }{
		{"stream-no-tool.sse", "stream-no-tool.events"},
		{"stream-tools.sse", "stream-tools.events"},
	} {
		t.Run(tc.in, func(t *testing.T) {
			r := stream(t, bytes.NewReader(fixture(t, tc.in)), opts())
			if r.err != nil {
				t.Fatal(r.err)
			}
			got := strings.Join(r.lines(t), "\n") + "\n"
			if os.Getenv("UPDATE_GOLDEN") == "1" {
				if err := os.WriteFile("testdata/"+tc.golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want := string(fixture(t, tc.golden))
			if got != want {
				t.Errorf("events differ from %s\n--- got\n%s--- want\n%s", tc.golden, got, want)
			}
		})
	}
}

// The final event must carry what the non-streamed route carries for the same final task: the two paths share one function.
func TestFixtureFinalEqualsNonStreamedReply(t *testing.T) {
	for _, name := range []string{"stream-no-tool.sse", "stream-tools.sse"} {
		t.Run(name, func(t *testing.T) {
			var last string
			for _, l := range strings.Split(string(fixture(t, name)), "\n") {
				if strings.HasPrefix(l, "data: ") {
					last = strings.TrimPrefix(l, "data: ")
				}
			}
			srv := gateServer(t, 200, last, nil)
			defer srv.Close()
			g := &Gate{URL: srv.URL, TokenFile: tokenFile(t, "tok"), Timeout: 5 * time.Second}
			want, err := g.Send(context.Background(), Request{Namespace: "ns", Agent: "a", UserID: "console:x", Text: "hi"})
			if err != nil {
				t.Fatal(err)
			}
			r := stream(t, bytes.NewReader(fixture(t, name)), opts())
			fin := r.events[len(r.events)-1]
			if fin.Kind != KindFinal {
				t.Fatalf("last event is %s", fin.Kind)
			}
			got := fin.Final.(Reply)
			want.DurationMs, got.DurationMs = 0, 0
			if got.TraceID != opts().TraceID {
				t.Errorf("trace id %q", got.TraceID)
			}
			want.TraceID = opts().TraceID
			gb, _ := json.Marshal(got)
			wb, _ := json.Marshal(want)
			if string(gb) != string(wb) {
				t.Errorf("final differs from the non-streamed reply\n got %s\nwant %s", gb, wb)
			}
			if got.Tokens == nil {
				t.Error("the real stream carries token counts; the reply has none")
			}
		})
	}
}

func TestSplitReadsAtEveryOffset(t *testing.T) {
	in := fixture(t, "stream-no-tool.sse")
	want := stream(t, bytes.NewReader(in), opts()).lines(t)
	for k := 0; k <= len(in); k++ {
		r := stream(t, io.MultiReader(bytes.NewReader(in[:k]), bytes.NewReader(in[k:])), opts())
		if r.err != nil || strings.Join(r.lines(t), "|") != strings.Join(want, "|") {
			t.Fatalf("split at %d: err %v events %v", k, r.err, r.lines(t))
		}
	}
	r := stream(t, iotest.OneByteReader(bytes.NewReader(in)), opts())
	if r.err != nil || strings.Join(r.lines(t), "|") != strings.Join(want, "|") {
		t.Fatalf("one byte reads: %v", r.err)
	}
	r = stream(t, iotest.DataErrReader(bytes.NewReader(in)), opts())
	if r.err != nil || strings.Join(r.lines(t), "|") != strings.Join(want, "|") {
		t.Fatalf("data with eof: %v", r.err)
	}
}

func TestCRLFAndMultiLineData(t *testing.T) {
	in := fixture(t, "stream-no-tool.sse")
	want := stream(t, bytes.NewReader(in), opts()).lines(t)
	crlf := bytes.ReplaceAll(in, []byte("\n"), []byte("\r\n"))
	if r := stream(t, bytes.NewReader(crlf), opts()); r.err != nil || strings.Join(r.lines(t), "|") != strings.Join(want, "|") {
		t.Fatalf("crlf: %v %v", r.err, r.lines(t))
	}
	// one JSON object split over several data lines is one frame (joined with a newline, which JSON allows)
	one := taskFrame("TASK_STATE_COMPLETED", nil)
	split := strings.Replace(one, `"result":`, "\ndata: \"result\":", 1)
	split = strings.Replace(split, "data: {\"jsonrpc\"", "data: {\"jsonrpc\"", 1)
	r := stream(t, strings.NewReader(split), opts())
	if r.err != nil || kinds(r) != "started,final" {
		t.Fatalf("multi-line data: err %v kinds %s", r.err, kinds(r))
	}
}

func TestCommentsHeartbeatsAndUnknownKinds(t *testing.T) {
	in := ": hb\n\n" + "event: whatever\nretry: 10\n" + taskFrame("TASK_STATE_SUBMITTED", nil) + ": hb\n\n" +
		frame(map[string]any{"somethingNew": map[string]any{"x": 1}}) +
		frame(map[string]any{"statusUpdate": map[string]any{"taskId": "t1", "status": map[string]any{"state": "TASK_STATE_WORKING",
			"message": map[string]any{"parts": []any{textPart(canary)}}}}}) +
		artifact(nil, textPart("hello")) + ": hb\n" + taskFrame("TASK_STATE_COMPLETED", map[string]any{"artifacts": []any{map[string]any{"parts": []any{textPart("hello")}}}})
	r := stream(t, strings.NewReader(in), opts())
	if r.err != nil || kinds(r) != "started,model,text,final" {
		t.Fatalf("err %v kinds %s", r.err, kinds(r))
	}
}

func TestStepEvents(t *testing.T) {
	in := taskFrame("TASK_STATE_SUBMITTED", nil) +
		artifact(usageMeta, textPart("thinking"), callPart("k1", "get_pods", map[string]any{"ns": canary}), callPart("k2", "get_logs", nil)) +
		artifact(nil, respPart("k1", "get_pods", map[string]any{"output": canary}), respPart("k2", "get_logs", map[string]any{"error": canary})) +
		artifact(usageMeta, textPart("done")) +
		taskFrame("TASK_STATE_COMPLETED", map[string]any{"artifacts": []any{map[string]any{"parts": []any{textPart("done")}}}})
	r := stream(t, strings.NewReader(in), opts())
	want := []string{
		`started {"traceId":"0123456789abcdef0123456789abcdef","contextId":"c1"}`,
		`model {"n":1}`,
		`text {"delta":"thinking"}`,
		`tool {"n":1,"name":"get_pods","phase":"called"}`,
		`tool {"n":2,"name":"get_logs","phase":"called"}`,
		`tool {"n":1,"name":"get_pods","phase":"done","outcome":"ok"}`,
		`tool {"n":2,"name":"get_logs","phase":"done","outcome":"error"}`,
		`model {"n":2}`,
		`text {"delta":"done"}`,
	}
	got := r.lines(t)
	if r.err != nil || len(got) != len(want)+1 || strings.Join(got[:len(want)], "\n") != strings.Join(want, "\n") {
		t.Fatalf("err %v\n%s", r.err, strings.Join(got, "\n"))
	}
	if !strings.HasPrefix(got[len(got)-1], "final {") {
		t.Fatalf("last: %s", got[len(got)-1])
	}
}

func TestRedactionCanary(t *testing.T) {
	// the canary is in tool arguments, tool results, status text, the user's own message, and unknown fields
	in := taskFrame("TASK_STATE_SUBMITTED", map[string]any{"history": []any{map[string]any{"role": "ROLE_USER", "parts": []any{textPart(canary)}}}}) +
		frame(map[string]any{"statusUpdate": map[string]any{"status": map[string]any{"state": "TASK_STATE_WORKING", "message": map[string]any{"parts": []any{textPart(canary)}}}, "metadata": map[string]any{"k": canary}}}) +
		artifact(map[string]any{"kagent.dev/a2a/usage": map[string]any{"x": 1}, "other": canary}, callPart("k1", "tool_a", map[string]any{"password": canary})) +
		artifact(map[string]any{"leak": canary}, respPart("k1", "tool_a", map[string]any{"output": map[string]any{"secret": canary}})) +
		frame(map[string]any{"unknownKind": map[string]any{"v": canary}}) +
		taskFrame("TASK_STATE_COMPLETED", map[string]any{
			"history":   []any{map[string]any{"role": "ROLE_USER", "parts": []any{textPart(canary), callPart("k1", "tool_a", map[string]any{"p": canary})}}},
			"artifacts": []any{map[string]any{"parts": []any{callPart("k1", "tool_a", map[string]any{"p": canary}), respPart("k1", "tool_a", map[string]any{"output": canary}), textPart("the answer")}}},
		})
	r := stream(t, strings.NewReader(in), opts())
	if r.err != nil {
		t.Fatal(r.err)
	}
	var all strings.Builder
	for _, l := range r.lines(t) {
		all.WriteString(l)
	}
	if strings.Contains(all.String(), canary) {
		t.Fatalf("the canary reached an event:\n%s", all.String())
	}
	if !strings.Contains(all.String(), "tool_a") || !strings.Contains(all.String(), "the answer") {
		t.Fatalf("expected events are missing:\n%s", all.String())
	}
}

func TestToolNameCutAndToolCap(t *testing.T) {
	long := strings.Repeat("n", 150)
	in := artifact(nil, callPart("k0", long, nil))
	for i := 1; i < 60; i++ {
		in += artifact(nil, callPart("k"+strings.Repeat("x", i), "t", nil))
	}
	in += artifact(nil, respPart("unseen-id", "t", map[string]any{"output": 1}))
	in += taskFrame("TASK_STATE_COMPLETED", nil)
	r := stream(t, strings.NewReader(in), opts())
	var called int
	for _, e := range r.events {
		if e.Kind == KindTool {
			if len(e.Name) > 100 {
				t.Fatalf("name not cut: %d", len(e.Name))
			}
			if e.Phase == "called" {
				called++
			}
		}
	}
	if called != MaxStreamTools {
		t.Errorf("tools announced: %d, want %d", called, MaxStreamTools)
	}
	if last := r.events[len(r.events)-1]; last.Kind != KindFinal || r.err != nil {
		t.Errorf("a stream past the tool cap still ends with final: %v %v", last.Kind, r.err)
	}
}

func TestEventCapStillSendsFinal(t *testing.T) {
	var b strings.Builder
	for i := 0; i < MaxStreamEvents+500; i++ {
		b.WriteString(artifact(usageMeta))
	}
	b.WriteString(taskFrame("TASK_STATE_COMPLETED", nil))
	r := stream(t, strings.NewReader(b.String()), opts())
	var steps int
	for _, e := range r.events {
		if e.Kind == KindModel {
			steps++
		}
	}
	if steps != MaxStreamEvents {
		t.Errorf("step events %d, want %d", steps, MaxStreamEvents)
	}
	if r.err != nil || r.events[len(r.events)-1].Kind != KindFinal {
		t.Errorf("want a final event, got err %v", r.err)
	}
}

func TestTextCapAndChunking(t *testing.T) {
	big := strings.Repeat("é", 100<<10) // 200 KiB of two-byte runes
	var b strings.Builder
	for i := 0; i < 8; i++ { // 1.6 MiB in sum
		b.WriteString(artifact(nil, textPart(big)))
	}
	b.WriteString(taskFrame("TASK_STATE_COMPLETED", nil))
	r := stream(t, strings.NewReader(b.String()), opts())
	var sum int
	for _, e := range r.events {
		if e.Kind != KindText {
			continue
		}
		if !utf8.ValidString(e.Delta) || len(e.Delta) > 8<<10 {
			t.Fatalf("bad chunk: valid %v len %d", utf8.ValidString(e.Delta), len(e.Delta))
		}
		sum += len(e.Delta)
	}
	if sum > MaxStreamText || sum < MaxStreamText-4 {
		t.Errorf("text bytes %d, want about %d", sum, MaxStreamText)
	}
	if r.err != nil || r.events[len(r.events)-1].Kind != KindFinal {
		t.Errorf("err %v", r.err)
	}
}

func TestOversizeFrameIsBoundedAndErrors(t *testing.T) {
	var read int64
	endless := readerFunc(func(p []byte) (int, error) {
		for i := range p {
			p[i] = 'a'
		}
		read += int64(len(p))
		return len(p), nil
	})
	in := io.MultiReader(strings.NewReader(taskFrame("TASK_STATE_SUBMITTED", nil)+"data: "), endless)
	r := stream(t, in, opts())
	var pe *Error
	if !errors.As(r.err, &pe) || pe.Code != "response_too_large" {
		t.Fatalf("err %v", r.err)
	}
	last := r.events[len(r.events)-1]
	if last.Kind != KindError || last.Code != "response_too_large" || kinds(r) != "started,error" {
		t.Fatalf("events %s", kinds(r))
	}
	if read > MaxFrameBytes+256<<10 {
		t.Errorf("read %d bytes of an endless frame; the bound is %d", read, MaxFrameBytes)
	}
}

func TestTotalStreamBytesCap(t *testing.T) {
	var read int64
	pad := ": " + strings.Repeat("p", 1000) + "\n"
	r := stream(t, readerFunc(func(p []byte) (int, error) {
		read += int64(len(pad))
		return copy(p, pad), nil
	}), opts())
	var pe *Error
	if !errors.As(r.err, &pe) || pe.Code != "response_too_large" || kinds(r) != "started,error" {
		t.Fatalf("err %v events %s", r.err, kinds(r))
	}
	if read > MaxStreamBytes+1<<20 {
		t.Errorf("read %d", read)
	}
}

type readerFunc func(p []byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestMalformedAndEndings(t *testing.T) {
	for _, tc := range []struct {
		name, in string
		want     string // kinds
		code     string
		nothing  bool // ErrNothingRead
		early    bool // ErrNoFirstEvent
		refused  bool
	}{
		{name: "malformed json", in: taskFrame("TASK_STATE_SUBMITTED", nil) + "data: {nope\n\n" + taskFrame("TASK_STATE_COMPLETED", nil), want: "started,error", code: "agent_error"},
		{name: "empty", in: "", nothing: true},
		{name: "only heartbeats", in: ": hb\n\n: hb\n\n", early: true, want: "started,error", code: "gate_unreachable"},
		{name: "only unknown", in: frame(map[string]any{"x": 1}), early: true, want: "started,error", code: "gate_unreachable"},
		{name: "malformed first", in: "data: {nope\n\n", want: "started,error", code: "agent_error"},
		{name: "rpc error first", in: "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32004,\"message\":\"" + canary + "\"}}\n\n", refused: true},
		{name: "other rpc error first", in: "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32000,\"message\":\"" + canary + "\"}}\n\n", want: "started,error", code: "agent_error"},
		{name: "method not found first", in: "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32601,\"message\":\"x\"}}\n\n", refused: true},
		{name: "not supported by its words first", in: "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32000,\"message\":\"Streaming is not supported\"}}\n\n", refused: true},
		{name: "rpc error later", in: taskFrame("TASK_STATE_SUBMITTED", nil) + "data: {\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32000,\"message\":\"" + canary + "\"}}\n\n", want: "started,error", code: "agent_error"},
		{name: "ends without final", in: taskFrame("TASK_STATE_SUBMITTED", nil) + artifact(usageMeta), want: "started,model,error", code: "gate_unreachable"},
		{name: "truncated last frame", in: taskFrame("TASK_STATE_SUBMITTED", nil) + strings.TrimSuffix(taskFrame("TASK_STATE_COMPLETED", nil), "\n\n"), want: "started,error", code: "gate_unreachable"},
		{name: "stops after final", in: taskFrame("TASK_STATE_COMPLETED", nil) + artifact(usageMeta) + "data: {nope\n\n", want: "started,final"},
		{name: "failed task is a final", in: taskFrame("TASK_STATE_FAILED", map[string]any{"status": map[string]any{"state": "TASK_STATE_FAILED", "message": map[string]any{"parts": []any{textPart("model said no")}}}}), want: "started,final"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := stream(t, strings.NewReader(tc.in), opts())
			switch {
			case tc.nothing:
				if !errors.Is(r.err, ErrNothingRead) || errors.Is(r.err, ErrNoFirstEvent) || len(r.events) != 0 {
					t.Fatalf("err %v events %s", r.err, kinds(r))
				}
				return
			case tc.refused:
				if !errors.Is(r.err, ErrNotSupported) || len(r.events) != 0 {
					t.Fatalf("err %v events %s", r.err, kinds(r))
				}
				return
			}
			if kinds(r) != tc.want {
				t.Fatalf("kinds %s, want %s (err %v)", kinds(r), tc.want, r.err)
			}
			if tc.early != errors.Is(r.err, ErrNoFirstEvent) || errors.Is(r.err, ErrNothingRead) {
				t.Fatalf("fallback class wrong for err %v (ErrNoFirstEvent want %v)", r.err, tc.early)
			}
			last := r.events[len(r.events)-1]
			if tc.code != "" {
				var pe *Error
				if !errors.As(r.err, &pe) || pe.Code != tc.code || last.Code != tc.code || last.Message != pe.Message {
					t.Fatalf("err %v last %+v", r.err, last)
				}
				if strings.Contains(last.Message, canary) {
					t.Fatal("text of the runtime's error reached the event")
				}
			} else if r.err != nil {
				t.Fatal(r.err)
			}
		})
	}
}

func TestFailedTaskFinalIsToday(t *testing.T) {
	in := taskFrame("TASK_STATE_FAILED", map[string]any{"status": map[string]any{"state": "TASK_STATE_FAILED", "message": map[string]any{"parts": []any{textPart("429 budget")}}}})
	r := stream(t, strings.NewReader(in), opts())
	rep := r.events[len(r.events)-1].Final.(Reply)
	if rep.State != "failed" || !strings.Contains(rep.Error, "budget") || rep.Tools == nil {
		t.Fatalf("%+v", rep)
	}
}

func TestFinalWrap(t *testing.T) {
	o := opts()
	o.WrapFinal = func(r Reply) any { return map[string]any{"state": r.State, "agent": "a"} }
	r := stream(t, strings.NewReader(taskFrame("TASK_STATE_COMPLETED", nil)), o)
	if got := render(t, r.events[len(r.events)-1]); got != `final {"agent":"a","state":"completed"}` {
		t.Fatal(got)
	}
}

func TestEmitErrorStopsTheStream(t *testing.T) {
	boom := errors.New("slow reader")
	n := 0
	in := taskFrame("TASK_STATE_SUBMITTED", nil) + artifact(usageMeta) + artifact(usageMeta) + taskFrame("TASK_STATE_COMPLETED", nil)
	err := Stream(context.Background(), strings.NewReader(in), opts(), func(Event) error {
		n++
		if n == 2 {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) || n != 2 {
		t.Fatalf("err %v after %d events", err, n)
	}
}

func TestContextCancelStopsPromptly(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _, _ = pw.Write([]byte(taskFrame("TASK_STATE_SUBMITTED", nil))) }()
	var got []Event
	done := make(chan error, 1)
	go func() {
		done <- Stream(ctx, pr, opts(), func(e Event) error {
			got = append(got, e)
			if e.Kind == KindStarted {
				cancel()
			}
			return nil
		})
	}()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Stream did not stop after the context was canceled")
	}
	if kinds(run{events: got}) != "started" {
		t.Fatalf("events after cancel: %s", kinds(run{events: got}))
	}
}

func TestDeadlineIsATimeoutEvent(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	go func() { _, _ = pw.Write([]byte(taskFrame("TASK_STATE_SUBMITTED", nil))) }()
	var r run
	r.err = Stream(ctx, pr, opts(), func(e Event) error { r.events = append(r.events, e); return nil })
	var pe *Error
	if !errors.As(r.err, &pe) || pe.Code != "timeout" || kinds(r) != "started,error" {
		t.Fatalf("err %v kinds %s", r.err, kinds(r))
	}
}

func TestEncoderHostileText(t *testing.T) {
	hostile := "line one\n\nevent: final\ndata: {\"state\":\"completed\"}\r\n\r\nid: 9\n: x  \x00\x1b[0m"
	var b bytes.Buffer
	if err := EncodeEvent(&b, Event{Kind: KindText, Delta: hostile}); err != nil {
		t.Fatal(err)
	}
	out := b.String()
	if strings.Count(out, "\n\n") != 1 || !strings.HasSuffix(out, "\n\n") {
		t.Fatalf("not exactly one frame: %q", out)
	}
	lines := strings.Split(strings.TrimSuffix(out, "\n\n"), "\n")
	if len(lines) != 2 || lines[0] != "event: text" || !strings.HasPrefix(lines[1], "data: ") || strings.ContainsAny(out, "\r") {
		t.Fatalf("lines %q", lines)
	}
	var back struct{ Delta string }
	if err := json.Unmarshal([]byte(strings.TrimPrefix(lines[1], "data: ")), &back); err != nil || back.Delta != hostile {
		t.Fatalf("round trip: %v", err)
	}
	// the same text through the full path: agent text with frame syntax is one text event
	in := taskFrame("TASK_STATE_SUBMITTED", nil) + artifact(nil, textPart(hostile)) + taskFrame("TASK_STATE_COMPLETED", map[string]any{"artifacts": []any{map[string]any{"parts": []any{textPart(hostile)}}}})
	r := stream(t, strings.NewReader(in), opts())
	var all bytes.Buffer
	for _, e := range r.events {
		if err := EncodeEvent(&all, e); err != nil {
			t.Fatal(err)
		}
	}
	frames := strings.Split(strings.TrimSuffix(all.String(), "\n\n"), "\n\n")
	if len(frames) != 4 { // started, model, text, final
		t.Fatalf("frames %d: %q", len(frames), all.String())
	}
	for _, f := range frames {
		for _, l := range strings.Split(f, "\n") {
			if !strings.HasPrefix(l, "event: ") && !strings.HasPrefix(l, "data: ") {
				t.Fatalf("a line that is neither event nor data: %q", l)
			}
		}
	}
}

func TestEncoderLimitsAndKinds(t *testing.T) {
	var b bytes.Buffer
	if err := EncodeEvent(&b, Event{Kind: KindText, Delta: strings.Repeat("a", MaxEventBytes)}); !errors.Is(err, ErrEventTooLarge) || b.Len() != 0 {
		t.Fatalf("err %v, wrote %d bytes", err, b.Len())
	}
	if err := EncodeEvent(&b, Event{Kind: "x\ndata: {}"}); err == nil || b.Len() != 0 {
		t.Fatal("an unknown kind must not be written")
	}
	if err := EncodeEvent(&b, Event{Kind: KindTool, N: 1, Name: "t", Phase: "called"}); err != nil || b.String() != "event: tool\ndata: {\"n\":1,\"name\":\"t\",\"phase\":\"called\"}\n\n" {
		t.Fatalf("%v %q", err, b.String())
	}
	b.Reset()
	if err := EncodeEvent(&b, Event{Kind: KindError, Code: "timeout", Message: "m"}); err != nil || b.String() != "event: error\ndata: {\"code\":\"timeout\",\"message\":\"m\"}\n\n" {
		t.Fatalf("%v %q", err, b.String())
	}
	b.Reset()
	if err := WriteHeartbeat(&b); err != nil || b.String() != ": hb\n\n" {
		t.Fatalf("%v %q", err, b.String())
	}
	// a final may be larger than a step event, up to its own bound
	b.Reset()
	if err := EncodeEvent(&b, Event{Kind: KindFinal, Final: Reply{State: "completed", Answer: strings.Repeat("a", 200<<10)}}); err != nil {
		t.Fatal(err)
	}
}

func TestUsageNestedAsTheRuntimeSendsIt(t *testing.T) {
	m := map[string]any{"https://kagent.dev/extensions/usage/v1": map[string]any{"inputTokens": 10.0, "outputTokens": 2.0, "totalTokens": 12.0}}
	if u := usage(m); u == nil || u.Input != 10 || u.Output != 2 || u.Total != 12 {
		t.Fatalf("%+v", u)
	}
}

func TestSendStillWorksWithSharedBuilder(t *testing.T) {
	srv := gateServer(t, 200, completed, nil)
	defer srv.Close()
	g := &Gate{URL: srv.URL, TokenFile: tokenFile(t, "tok"), Timeout: 5 * time.Second}
	rep, err := g.Send(context.Background(), Request{Namespace: "ns", Agent: "a", UserID: "console:x", Text: "hi"})
	if err != nil || rep.State != "completed" || len(rep.Tools) == 0 {
		t.Fatalf("%v %+v", err, rep)
	}
}

func FuzzStream(f *testing.F) {
	if b, err := os.ReadFile("testdata/stream-no-tool.sse"); err == nil {
		f.Add(b)
	}
	f.Add([]byte(": hb\n\ndata: {\"result\":{\"task\":{\"status\":{\"state\":\"TASK_STATE_COMPLETED\"}}}}\n\n"))
	f.Add([]byte("data: a\r\ndata: b\r\n\r\nevent: x\n\n"))
	f.Add([]byte("data"))
	f.Fuzz(func(t *testing.T, in []byte) {
		var n int
		var bytesOut int
		err := Stream(context.Background(), bytes.NewReader(in), opts(), func(e Event) error {
			n++
			var b bytes.Buffer
			if err := EncodeEvent(&b, e); err != nil {
				t.Fatalf("an emitted event cannot be encoded: %v", err)
			}
			if bytes.Count(b.Bytes(), []byte("\n\n")) != 1 {
				t.Fatalf("not one frame: %q", b.Bytes())
			}
			bytesOut += b.Len()
			return nil
		})
		_ = err
		if bytesOut > 4*len(in)+MaxStreamText*8+4096 {
			t.Fatalf("output %d bytes from %d bytes of input", bytesOut, len(in))
		}
	})
}
