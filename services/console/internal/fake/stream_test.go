package fake

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/playground"
)

func collect(t *testing.T, p *Playground, r playground.Request) ([]playground.Event, error) {
	t.Helper()
	var evs []playground.Event
	err := p.SendStream(context.Background(), r, playground.StreamHooks{
		Opened:    func() {},
		Emit:      func(e playground.Event) error { evs = append(evs, e); return nil },
		WrapFinal: func(r playground.Reply) any { return r },
	})
	return evs, err
}

func kinds(evs []playground.Event) string {
	var k []string
	for _, e := range evs {
		k = append(k, e.Kind)
	}
	return strings.Join(k, ",")
}

func TestDemoStreamScriptsASteppedTurn(t *testing.T) {
	p := &Playground{Delay: 40 * time.Millisecond}
	t0 := time.Now()
	evs, err := collect(t, p, playground.Request{Namespace: "kagent", Agent: "researcher", UserID: "console:x", Text: "check lodash"})
	if err != nil {
		t.Fatal(err)
	}
	if evs[0].Kind != playground.KindStarted || evs[len(evs)-1].Kind != playground.KindFinal || len(evs[0].TraceID) != 32 {
		t.Fatalf("events = %s", kinds(evs))
	}
	var tools, models int
	for _, e := range evs {
		switch e.Kind {
		case playground.KindTool:
			tools++
		case playground.KindModel:
			models++
		}
	}
	if models < 2 || tools < 4 {
		t.Fatalf("a scripted turn has at least two model calls and a tool with its two phases: %s", kinds(evs))
	}
	rep, ok := evs[len(evs)-1].Final.(playground.Reply)
	if !ok || rep.State != "completed" || !strings.Contains(rep.Answer, "Demo data") || rep.ContextID == "" {
		t.Fatalf("final = %+v", evs[len(evs)-1].Final)
	}
	if time.Since(t0) < 30*time.Millisecond {
		t.Fatal("the turn has no delays: the page cannot be seen to progress")
	}
}

func TestDemoStreamErrorsAndFallback(t *testing.T) {
	p := &Playground{Delay: 10 * time.Millisecond}
	evs, err := collect(t, p, playground.Request{Agent: "researcher", Text: "demo:budget"})
	var pe *playground.Error
	if !errors.As(err, &pe) || pe.Status != 429 || kinds(evs)[len(kinds(evs))-5:] != "error" || evs[0].Kind != playground.KindStarted {
		t.Fatalf("budget: err=%v events=%s", err, kinds(evs))
	}
	evs, err = collect(t, p, playground.Request{Agent: "researcher", Text: "demo:broken"})
	if err == nil || evs[len(evs)-1].Kind != playground.KindError || !strings.Contains(kinds(evs), "tool") {
		t.Fatalf("broken: err=%v events=%s", err, kinds(evs))
	}
	evs, err = collect(t, p, playground.Request{Agent: "researcher", Text: "demo:nostream"})
	if !errors.Is(err, playground.ErrFallback) || len(evs) != 0 {
		t.Fatalf("nostream: err=%v events=%s", err, kinds(evs))
	}
	evs, err = collect(t, p, playground.Request{Agent: "researcher", Text: "demo:failed"})
	if err != nil || evs[len(evs)-1].Kind != playground.KindFinal || evs[len(evs)-1].Final.(playground.Reply).State != "failed" {
		t.Fatalf("failed: err=%v events=%s", err, kinds(evs))
	}
}

func TestDemoStreamStopsWithTheContext(t *testing.T) {
	p := &Playground{Delay: time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	err := p.SendStream(ctx, playground.Request{Agent: "researcher", Text: "hi"}, playground.StreamHooks{Opened: func() {}, Emit: func(playground.Event) error { return nil }})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
