package playground

import (
	"context"
	"strings"
	"testing"
)

// The gate binds a conversation id (ADR 0006 Amendment 3): the id it hands back can be the client's 128 characters, a dot and 24 more.
var boundLong = strings.Repeat("c", 128) + "." + strings.Repeat("0", 24)

func TestAJSONTurnKeepsAnIDOf153Characters(t *testing.T) {
	body := strings.Replace(completed, `"contextId":"ctx-1"`, `"contextId":"`+boundLong+`"`, 1)
	srv := gateServer(t, 200, body, nil)
	defer srv.Close()
	rep, err := newGate(srv.URL, tokenFile(t, "t")).Send(context.Background(), req())
	if err != nil || rep.ContextID != boundLong {
		t.Fatalf("err=%v contextId=%q", err, rep.ContextID)
	}
}

func TestAStreamedTurnKeepsAnIDOf153Characters(t *testing.T) {
	in := taskFrame("TASK_STATE_SUBMITTED", map[string]any{"contextId": boundLong}) + taskFrame("TASK_STATE_COMPLETED", map[string]any{"contextId": boundLong})
	r := stream(t, strings.NewReader(in), opts())
	if r.err != nil {
		t.Fatal(r.err)
	}
	var started, final string
	for _, e := range r.events {
		switch e.Kind {
		case KindStarted:
			started = e.ContextID
		case KindFinal:
			final = e.Final.(Reply).ContextID
		}
	}
	if started != boundLong || final != boundLong {
		t.Fatalf("started %q, final %q", started, final)
	}
}
