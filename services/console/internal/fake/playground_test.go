package fake

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/playground"
)

func TestDemoPlaygroundAnswersAndSaysItIsDemoData(t *testing.T) {
	p := &Playground{Delay: time.Millisecond}
	rep, err := p.Send(context.Background(), playground.Request{Namespace: "kagent", Agent: "researcher", UserID: "console:x", Text: "check lodash"})
	if err != nil {
		t.Fatal(err)
	}
	if rep.State != "completed" || !strings.Contains(rep.Answer, "Demo data") || rep.ContextID == "" || len(rep.Tools) == 0 || rep.DurationMs <= 0 {
		t.Fatalf("reply = %+v", rep)
	}
	again, _ := p.Send(context.Background(), playground.Request{Namespace: "kagent", Agent: "researcher", UserID: "console:x", Text: "more", ContextID: rep.ContextID})
	if again.ContextID != rep.ContextID {
		t.Fatalf("a turn that names a context keeps it: %q vs %q", again.ContextID, rep.ContextID)
	}
}

func TestDemoPlaygroundFailures(t *testing.T) {
	p := &Playground{Delay: time.Millisecond}
	_, err := p.Send(context.Background(), playground.Request{Agent: "researcher", Text: "demo:budget"})
	var pe *playground.Error
	if !errors.As(err, &pe) || pe.Status != 429 {
		t.Fatalf("err = %v", err)
	}
	rep, err := p.Send(context.Background(), playground.Request{Agent: "researcher", Text: "demo:failed"})
	if err != nil || rep.State != "failed" || rep.Error == "" || rep.Answer != "" {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
}

func TestDemoPlaygroundStopsWithTheContext(t *testing.T) {
	p := &Playground{Delay: time.Hour}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := p.Send(ctx, playground.Request{Agent: "researcher", Text: "hi"}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}
