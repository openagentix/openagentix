package bridge

import (
	"testing"

	"github.com/openagentix/openagentix/bridges/telegram/internal/a2a"
)

// The gate refuses a conversation id it cannot use with 403. The bridge must not keep sending that id: the chat would fail on every turn.
func TestAForbiddenAnswerDropsTheStoredConversation(t *testing.T) {
	f := newFakeTelegram(t, "["+upd(1, 5, "one")+"]", "["+upd(2, 5, "two")+"]", "["+upd(3, 5, "three")+"]")
	store := NewMemoryStore()
	store.Set(5, "stale-id")
	agent := &stubAgent{fn: func(n int, ctxID, text string) (string, string, error) {
		if n == 1 {
			return "", "", &a2a.HTTPError{Status: 403}
		}
		return "ok", "fresh-id", nil
	}}
	b := newBridge(f, agent, store)
	runUntil(t, b, func() bool { return len(f.sentMsgs()) >= 3 })
	calls := agent.snapshot()
	if len(calls) != 3 || calls[0].ContextID != "stale-id" {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[1].ContextID != "" {
		t.Fatalf("the next turn after a 403 must start clean, it sent %q", calls[1].ContextID)
	}
	if calls[2].ContextID != "fresh-id" {
		t.Fatalf("the new conversation is kept: %q", calls[2].ContextID)
	}
}

func TestAnotherErrorKeepsTheStoredConversation(t *testing.T) {
	f := newFakeTelegram(t, "["+upd(1, 5, "one")+"]", "["+upd(2, 5, "two")+"]")
	store := NewMemoryStore()
	store.Set(5, "kept-id")
	agent := &stubAgent{fn: func(n int, ctxID, text string) (string, string, error) {
		if n == 1 {
			return "", "", &a2a.HTTPError{Status: 502}
		}
		return "ok", "kept-id", nil
	}}
	b := newBridge(f, agent, store)
	runUntil(t, b, func() bool { return len(f.sentMsgs()) >= 2 })
	if c := agent.snapshot(); len(c) != 2 || c[1].ContextID != "kept-id" {
		t.Fatalf("calls = %+v", c)
	}
}
