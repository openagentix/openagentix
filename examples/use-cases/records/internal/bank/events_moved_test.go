package bank

import (
	"context"
	"testing"

	"github.com/openagentix/openagentix/examples/use-cases/records/internal/core"
)

func TestBankMovedIsTrueOnlyWhenTheCaseLeftItsInitialState(t *testing.T) {
	d, _ := newDomain(t)
	ev, err := core.NewEvents(d.db, d.clock)
	if err != nil {
		t.Fatal(err)
	}
	d.SetEvents(ev)
	ctx := context.Background()
	acc, txn := freeTxn(t, d)
	c, err := d.svc.CreateCase(ctx, NewCase{AccountID: acc, TransactionID: txn, ClaimType: "not_recognised"})
	if err != nil {
		t.Fatal(err)
	}
	if m, err := d.Moved(ctx, c.ID); err != nil || m {
		t.Fatalf("a new case has not moved: %v %v", m, err)
	}
	if _, err := d.db.Exec(`UPDATE cases SET version=version+1 WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := d.Moved(ctx, c.ID); !m {
		t.Fatal("a case whose version changed has moved on")
	}
	if _, err := d.db.Exec(`UPDATE cases SET version=1, status='in_review' WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := d.Moved(ctx, c.ID); !m {
		t.Fatal("a case that is not open has moved on")
	}
	if m, err := d.Moved(ctx, "DSP-2026-9998"); err != nil || m {
		t.Fatalf("an unknown case has not moved: %v %v", m, err)
	}
}
