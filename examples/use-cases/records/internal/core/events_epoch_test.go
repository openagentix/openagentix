package core

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func messageIDsOf(r *evRig) []string {
	var ids []string
	for _, q := range r.gate.requests() {
		var m struct {
			Params struct{ Message struct{ MessageID string } }
		}
		if err := json.Unmarshal([]byte(q.Body), &m); err != nil {
			r.t.Fatal(err)
		}
		ids = append(ids, m.Params.Message.MessageID)
	}
	return ids
}

// A record id can come back (a store reset, a restore, two environments on one platform) and the runtime keeps one run for each message id and user:
// the message id carries a store epoch, so a new store never repeats an id of an old one.
func TestTwoStoresThatIssueTheSameCaseIdSendDifferentMessageIds(t *testing.T) {
	a := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { answer(w, "TASK_STATE_SUBMITTED") }, nil)
	b := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { answer(w, "TASK_STATE_SUBMITTED") }, nil)
	a.enqueue("SVC-2026-0056")
	b.enqueue("SVC-2026-0056")
	a.step()
	b.step()
	ia, ib := messageIDsOf(a), messageIDsOf(b)
	if len(ia) != 1 || len(ib) != 1 || ia[0] == ib[0] {
		t.Fatalf("the same case id in two stores must not give the same message id: %v %v", ia, ib)
	}
	if a.ev.Epoch() == b.ev.Epoch() {
		t.Fatal("two stores have the same epoch")
	}
	for _, id := range append(ia, ib...) {
		if !taskIDRe.MatchString(id) || !strings.HasPrefix(id, "case-SVC-2026-0056.") {
			t.Errorf("message id %q is outside the gate's rule or lost the readable record id", id)
		}
	}
}

func TestTheSameStoreRepeatingAnEventSendsTheSameMessageId(t *testing.T) {
	r := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }, nil)
	r.enqueue("SVC-2026-0056")
	r.step()
	r.now = r.now.Add(10 * time.Minute)
	r.step()
	ids := messageIDsOf(r)
	if len(ids) != 2 || ids[0] != ids[1] || ids[0] != r.mid("SVC-2026-0056", 1) {
		t.Fatalf("a retry of one event must keep its message id (the runtime's de-duplication protects against a double send): %v", ids)
	}
}

func TestTheEpochIsKeptWithTheStoreAndNewForANewStore(t *testing.T) {
	r := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { answer(w, "TASK_STATE_SUBMITTED") }, nil)
	first := r.ev.Epoch()
	again, err := NewEvents(r.db, r.clock) // the same store opened again (a restart of the pod with its store)
	if err != nil {
		t.Fatal(err)
	}
	if again.Epoch() != first || len(first) < 12 {
		t.Fatalf("epoch %q then %q", first, again.Epoch())
	}
}

func TestTheLongestMessageIdStaysInsideTheGatesRule(t *testing.T) {
	r := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { answer(w, "TASK_STATE_SUBMITTED") }, nil)
	id := messageID(r.ev.Epoch(), EventRow{Subject: "ZZZ-9999-9999", Attempt: 99999})
	if !taskIDRe.MatchString(id) || len(id) > 128 {
		t.Fatalf("%q (%d) is outside 1 to 128 of A-Za-z0-9._:-", id, len(id))
	}
}

// The runtime answers a repeat of a message id with the first task. An answer that is already over at submit time, or a task id that the sender has
// seen for another event, is not a run that started: the event is sent again under a new attempt id.
func TestAnOldCompletedTaskIsNotAStartedRun(t *testing.T) {
	r := newEvRig(t, func(n int, _ gateReq, w http.ResponseWriter) {
		if n == 1 {
			answerTask(w, "task-from-hours-ago", "TASK_STATE_COMPLETED")
			return
		}
		answer(w, "TASK_STATE_SUBMITTED")
	}, nil)
	r.enqueue("SVC-2026-0056")
	r.step()
	r.step()
	ids := messageIDsOf(r)
	if len(ids) != 2 || ids[1] != r.mid("SVC-2026-0056", 2) {
		t.Fatalf("a completed task at submit time must be asked again under a new attempt id: %v", ids)
	}
	rows := r.rows()
	if len(rows) != 2 || rows[1].Status != "done" || rows[1].State != "TASK_STATE_SUBMITTED" {
		t.Fatalf("rows %+v", rows)
	}
	if strings.Contains(r.logs.String(), "Work case") || strings.Contains(r.logs.String(), tokenCanary) {
		t.Error("the log holds text or a token")
	}
	if !strings.Contains(r.logs.String(), "did not start") {
		t.Errorf("the not-started answer is not logged: %s", r.logs.String())
	}
}

func TestATaskIdSeenForAnotherEventIsNotAStartedRun(t *testing.T) {
	r := newEvRig(t, func(n int, _ gateReq, w http.ResponseWriter) {
		if n <= 2 {
			answerTask(w, "task-the-same", "TASK_STATE_WORKING")
			return
		}
		answer(w, "TASK_STATE_SUBMITTED")
	}, nil)
	r.enqueue("SVC-2026-0056")
	r.enqueue("SVC-2026-0057")
	r.step() // 0056 gets the task; 0057 gets the same task id again
	r.step()
	var asked bool
	for _, x := range r.rows() {
		if x.Subject == "SVC-2026-0057" && x.Attempt == 2 && x.Status == "done" {
			asked = true
		}
	}
	if !asked {
		t.Fatalf("0057 kept a task id seen for another event as delivered: %+v", r.rows())
	}
}

func TestAnOldTaskOnTheLastAttemptIsGivenUpNotCalledDelivered(t *testing.T) {
	r := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { answerTask(w, "task-old", "TASK_STATE_COMPLETED") }, nil)
	r.enqueue("SVC-2026-0056")
	for i := 0; i < 5; i++ {
		r.step()
	}
	rows := r.rows()
	if len(rows) != 3 || rows[2].Status != "dead" {
		t.Fatalf("after the last attempt an answer that never started a run must be dead: %+v", rows)
	}
}

// The sweep: a case whose event was marked delivered and that did not change is asked again after the set time.
func TestSweepCatchesADeliveredEventWhoseCaseNeverChanged(t *testing.T) {
	r := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { answer(w, "TASK_STATE_WORKING") }, nil)
	r.enqueue("SVC-2026-0056")
	r.step()
	if rows := r.rows(); len(rows) != 1 || rows[0].Status != "done" {
		t.Fatalf("%+v", rows)
	}
	r.unwork = []string{"SVC-2026-0056"}
	r.now = r.now.Add(31 * time.Minute)
	r.step()
	ids := messageIDsOf(r)
	if len(ids) != 2 || ids[1] != r.mid("SVC-2026-0056", 2) {
		t.Fatalf("a delivered but never worked case was not asked again: %v", ids)
	}
}
