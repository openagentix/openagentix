package equipment

import (
	"context"
	"testing"
)

func TestMovedIsTrueOnlyWhenTheCaseLeftItsInitialState(t *testing.T) {
	d, _ := withEvents(t)
	ctx := context.Background()
	c, _, err := d.svc.CreateFault(ctx, "KT260-00130", "E-322")
	if err != nil {
		t.Fatal(err)
	}
	if m, err := d.Moved(ctx, c.ID); err != nil || m {
		t.Fatalf("a new case has not moved: %v %v", m, err)
	}
	if _, err := d.db.Exec(`UPDATE service_cases SET version=version+1 WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := d.Moved(ctx, c.ID); !m {
		t.Fatal("a case whose version changed has moved on")
	}
	if _, err := d.db.Exec(`UPDATE service_cases SET version=1, status='in_review' WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if m, _ := d.Moved(ctx, c.ID); !m {
		t.Fatal("a case that is not open has moved on")
	}
	if m, err := d.Moved(ctx, "SVC-2026-9998"); err != nil || m {
		t.Fatalf("an unknown case (a store that was reset) has not moved: %v %v", m, err)
	}
}
