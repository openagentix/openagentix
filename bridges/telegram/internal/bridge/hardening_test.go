package bridge

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/bridges/telegram/internal/a2a"
	"github.com/openagentix/openagentix/bridges/telegram/internal/telegram"
)

type errString string

func (e errString) Error() string { return string(e) }

func TestFailedTurnLogsNoAgentText(t *testing.T) {
	for name, agentErr := range map[string]error{
		"rpc error":   &a2a.RPCError{Code: -32000, Message: "SENTINEL-TEXT"},
		"failed task": errString(`a2a: task ended in "TASK_STATE_FAILED"`),
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeTelegram(t, "["+upd(1, 5, "question")+"]")
			agent := &stubAgent{fn: func(int, string, string) (string, string, error) { return "", "", agentErr }}
			var buf syncBuf
			b := newBridge(f, agent, NewMemoryStore())
			b.Log = jsonLogger(&buf, slog.LevelDebug)
			runUntil(t, b, func() bool { return len(f.sentMsgs()) >= 1 && len(turnRecords(t, &buf)) >= 1 })
			if strings.Contains(buf.String(), "SENTINEL-TEXT") {
				t.Fatalf("agent text in the log:\n%s", buf.String())
			}
			if !strings.Contains(buf.String(), "agent call failed") {
				t.Fatalf("the failure is not logged:\n%s", buf.String())
			}
		})
	}
}

// The error of a real client holds no agent text either (a2a/log_hygiene_test.go); this checks the line the bridge writes
// from an RPCError whose text a test cannot hide: the log gets the error's own text.
func TestRPCErrorTextIsTheCodeOnly(t *testing.T) {
	e := &a2a.RPCError{Code: -32000, Message: "SENTINEL-TEXT"}
	if strings.Contains(e.Error(), "SENTINEL-TEXT") || !strings.Contains(e.Error(), "-32000") {
		t.Fatalf("Error() = %q", e.Error())
	}
}

func TestTurnLineHasNoContextIDAtInfo(t *testing.T) {
	f := newFakeTelegram(t, "["+upd(1, 5, "q")+"]")
	agent := &stubAgent{fn: func(int, string, string) (string, string, error) { return "r", "SENTINEL-CONTEXT", nil }}
	var buf syncBuf
	b := newBridge(f, agent, NewMemoryStore())
	b.Log = jsonLogger(&buf, slog.LevelInfo)
	runUntil(t, b, func() bool { return len(turnRecords(t, &buf)) >= 1 })
	if strings.Contains(buf.String(), "SENTINEL-CONTEXT") || strings.Contains(buf.String(), `"context_id"`) {
		t.Fatalf("context id in the log:\n%s", buf.String())
	}
	h, _ := turnRecords(t, &buf)[0]["context_hash"].(string)
	if !hex8.MatchString(h) {
		t.Fatalf("context_hash = %q, want a short hash", h)
	}
}

// newTestDispatcher builds a dispatcher whose turn slot is already taken, so a worker never gets to run: the queue
// stays as dispatch left it.
func newTestDispatcher(b *Bridge) (*dispatcher, func()) {
	ctx, cancel := context.WithCancel(context.Background())
	d := &dispatcher{b: b, ctx: ctx, turnCtx: ctx, sem: make(chan struct{}, 1), queues: map[int64][]telegram.Update{}}
	d.sem <- struct{}{}
	return d, func() { cancel(); d.wg.Wait() }
}

func textUpdate(id, chat int64) telegram.Update {
	return telegram.Update{UpdateID: id, Message: &telegram.Message{Chat: telegram.Chat{ID: chat}, Text: "x"}}
}

func (d *dispatcher) queued(chat int64) (n int, has bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	q, has := d.queues[chat]
	return len(q), has
}

func TestRouteDoesNotQueueChatsThatAreNotAllowed(t *testing.T) {
	b := &Bridge{Log: discardLogger(), Allowed: map[int64]bool{5: true}}
	d, stop := newTestDispatcher(b)
	defer stop()
	for i := int64(0); i < 10000; i++ {
		b.route(d, textUpdate(i, 1000+i))
	}
	d.mu.Lock()
	n := len(d.queues)
	d.mu.Unlock()
	if n != 0 {
		t.Fatalf("%d chats that are not allowed got a queue", n)
	}
	b.route(d, textUpdate(10001, 5))
	if _, has := d.queued(5); !has {
		t.Fatal("an allowed chat has no queue")
	}
	b.AllowAll = true
	b.route(d, textUpdate(10002, 77))
	if _, has := d.queued(77); !has {
		t.Fatal("AllowAll must let every chat through")
	}
}

func TestBacklogOfOneChatIsCapped(t *testing.T) {
	var buf syncBuf
	now := time.Unix(1_000_000, 0)
	b := &Bridge{Log: jsonLogger(&buf, slog.LevelInfo), AllowAll: true, MaxChatBacklog: 3, Now: func() time.Time { return now }}
	d, stop := newTestDispatcher(b)
	defer stop()
	for i := int64(0); i < 20; i++ {
		b.route(d, textUpdate(i, 5))
	}
	if got, _ := d.queued(5); got != 3 {
		t.Fatalf("backlog = %d, want 3", got)
	}
	// 20 updates: the first one is the worker's own, 3 wait, 16 are dropped
	if n := b.Dropped(); n != 16 {
		t.Fatalf("dropped = %d, want 16", n)
	}
	lines := func() int { return strings.Count(buf.String(), "dropping messages") }
	if lines() != 1 {
		t.Fatalf("log lines in one window = %d, want 1:\n%s", lines(), buf.String())
	}
	if strings.Contains(buf.String(), `"chat_id"`) {
		t.Fatalf("raw chat id in the log:\n%s", buf.String())
	}
	now = now.Add(2 * time.Minute)
	b.route(d, textUpdate(100, 5))
	if lines() != 2 || b.Dropped() != 17 {
		t.Fatalf("next window: %d lines, %d dropped:\n%s", lines(), b.Dropped(), buf.String())
	}
	if !strings.Contains(buf.String(), `"dropped_since_last_line":1`) {
		t.Fatalf("the line holds the count of its window:\n%s", buf.String())
	}
}

func TestBacklogCapDefaultAndOtherChatsUnaffected(t *testing.T) {
	b := &Bridge{Log: discardLogger(), AllowAll: true}
	d, stop := newTestDispatcher(b)
	defer stop()
	for i := int64(0); i < 100; i++ {
		b.route(d, textUpdate(i, 5))
	}
	b.route(d, textUpdate(1000, 6))
	n5, _ := d.queued(5)
	_, has6 := d.queued(6)
	if n5 != defaultMaxChatBacklog || !has6 {
		t.Fatalf("backlog of chat 5 = %d (want %d); chat 6 queued: %v", n5, defaultMaxChatBacklog, has6)
	}
}

func TestNumberOfChatsWithAWorkerIsCappedWithAllowAll(t *testing.T) {
	var buf syncBuf
	now := time.Unix(1_000_000, 0)
	b := &Bridge{Log: jsonLogger(&buf, slog.LevelInfo), AllowAll: true, MaxActiveChats: 5, Now: func() time.Time { return now }}
	d, stop := newTestDispatcher(b)
	defer stop()
	for i := int64(0); i < 50; i++ {
		b.route(d, textUpdate(i, 777000+i))
	}
	d.mu.Lock()
	n := len(d.queues)
	d.mu.Unlock()
	if n != 5 {
		t.Fatalf("chats with a worker = %d, want 5", n)
	}
	if b.Dropped() != 45 {
		t.Fatalf("dropped = %d, want 45", b.Dropped())
	}
	if c := strings.Count(buf.String(), "dropping messages"); c != 1 {
		t.Fatalf("log lines in one window = %d:\n%s", c, buf.String())
	}
	// Look for a chat id in the fields that could hold one. The time and the chat hash are digits
	// and hex letters that can contain "777" by chance, so a text search over the whole line is wrong.
	var rec map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &rec); err != nil {
		t.Fatalf("log line is not one JSON object: %v\n%s", err, buf.String())
	}
	if _, has := rec["chat_id"]; has {
		t.Fatalf("a chat id is in the log:\n%s", buf.String())
	}
	if h, _ := rec["chat_hash"].(string); len(h) != 8 || strings.Trim(h, "0123456789abcdef") != "" {
		t.Fatalf("chat_hash %q is not an 8 character hex hash:\n%s", h, buf.String())
	}
	delete(rec, "time")
	delete(rec, "chat_hash")
	if rest, _ := json.Marshal(rec); strings.Contains(string(rest), "777") {
		t.Fatalf("a chat id is in the log:\n%s", buf.String())
	}
	// a chat that already has a worker still queues
	b.route(d, textUpdate(100, 777000))
	if got, _ := d.queued(777000); got != 1 {
		t.Fatalf("a chat that already has a worker could not queue: %d", got)
	}
}
