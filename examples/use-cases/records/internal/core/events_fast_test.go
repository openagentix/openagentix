package core

import (
	"context"
	"net/http"
	"testing"
)

// A real run can finish before the gate answers (the stub model, a short case). Then the task is already COMPLETED at submit time, but it is a new task and
// the case has moved on: that is a delivered event, not a run to repeat. Only a case that is unchanged is asked again.
func TestAFastRunThatMovedTheCaseOnIsDeliveredNotRepeated(t *testing.T) {
	r := newEvRig(t, func(_ int, _ gateReq, w http.ResponseWriter) { answer(w, "TASK_STATE_COMPLETED") }, func(c *SenderConfig) {
		c.Moved = func(context.Context, string) (bool, error) { return true, nil }
	})
	r.enqueue("SVC-2026-0056")
	r.step()
	r.step()
	if n := len(r.gate.requests()); n != 1 {
		t.Fatalf("a fast run that moved the case on was sent again (%d requests)", n)
	}
	rows := r.rows()
	if len(rows) != 1 || rows[0].Status != "done" || rows[0].State != "TASK_STATE_COMPLETED" {
		t.Fatalf("rows %+v", rows)
	}
}

func TestACompletedTaskForAnUnchangedCaseIsAskedAgain(t *testing.T) {
	r := newEvRig(t, func(n int, _ gateReq, w http.ResponseWriter) {
		if n == 1 {
			answerTask(w, "task-from-hours-ago", "TASK_STATE_COMPLETED")
			return
		}
		answer(w, "TASK_STATE_SUBMITTED")
	}, func(c *SenderConfig) {
		c.Moved = func(context.Context, string) (bool, error) { return false, nil }
	})
	r.enqueue("SVC-2026-0056")
	r.step()
	r.step()
	ids := messageIDsOf(r)
	if len(ids) != 2 || ids[1] != r.mid("SVC-2026-0056", 2) {
		t.Fatalf("an unchanged case with a completed task must be asked again under a new attempt id: %v", ids)
	}
}

func TestATaskIdSeenForAnotherEventIsAskedAgainEvenIfTheCaseMoved(t *testing.T) {
	r := newEvRig(t, func(n int, _ gateReq, w http.ResponseWriter) {
		if n <= 2 {
			answerTask(w, "task-the-same", "TASK_STATE_COMPLETED")
			return
		}
		answer(w, "TASK_STATE_SUBMITTED")
	}, func(c *SenderConfig) {
		c.Moved = func(context.Context, string) (bool, error) { return true, nil }
	})
	r.enqueue("SVC-2026-0056")
	r.enqueue("SVC-2026-0057")
	r.step()
	r.step()
	var asked bool
	for _, x := range r.rows() {
		if x.Subject == "SVC-2026-0057" && x.Attempt == 2 {
			asked = true
		}
	}
	if !asked {
		t.Fatalf("a task id already seen for another event is the runtime's answer for an old id, whatever the case says: %+v", r.rows())
	}
}

func TestWithoutAMovedCheckACompletedTaskIsAskedAgain(t *testing.T) {
	r := newEvRig(t, func(n int, _ gateReq, w http.ResponseWriter) {
		if n == 1 {
			answerTask(w, "task-old", "TASK_STATE_COMPLETED")
			return
		}
		answer(w, "TASK_STATE_SUBMITTED")
	}, nil)
	r.enqueue("SVC-2026-0056")
	r.step()
	r.step()
	if n := len(r.gate.requests()); n != 2 {
		t.Fatalf("with no way to look at the case the sender keeps the safe behaviour (ask again): %d requests", n)
	}
}

func TestACheckThatFailsIsTreatedAsUnchanged(t *testing.T) {
	r := newEvRig(t, func(n int, _ gateReq, w http.ResponseWriter) {
		if n == 1 {
			answerTask(w, "task-old", "TASK_STATE_COMPLETED")
			return
		}
		answer(w, "TASK_STATE_SUBMITTED")
	}, func(c *SenderConfig) {
		c.Moved = func(context.Context, string) (bool, error) { return true, context.DeadlineExceeded }
	})
	r.enqueue("SVC-2026-0056")
	r.step()
	r.step()
	if n := len(r.gate.requests()); n != 2 {
		t.Fatalf("a failed look at the case must not mark the event delivered: %d requests", n)
	}
}
