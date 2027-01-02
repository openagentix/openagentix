package registrygw

import (
	"fmt"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
)

// noKube is the smallest Kube that New accepts: these tests use the bookkeeping of the waits and nothing else.
type noKube struct{ Kube }

func (noKube) Kinds() int { return 0 }

type noReg struct{ Registry }

func (noReg) OnChange(func(registryctl.Key)) {}

func bare() *Reconciler {
	return New(Config{Reg: noReg{}, Kube: noKube{}, Backoff: 10 * time.Second, MaxBackoff: 10 * time.Minute})
}

var pk = func(n string) registryctl.Key { return registryctl.Key{NS: "team", Kind: "ToolProfile", Name: n} }

// The waits of the refused versions are never cleared as a whole: above any number of refused versions, each one goes on from its own count. (Before, the whole
// table was thrown away at 1,000 entries, and every version then started from the first wait again.)
func TestTheWaitStateOfManyRefusedVersionsIsNeverClearedWhole(t *testing.T) {
	r := bare()
	now := time.Now()
	const n = 1100
	for round := 1; round <= 3; round++ {
		for i := 0; i < n; i++ {
			g := r.holdGate(pk(fmt.Sprintf("p%d", i)), "1", fmt.Sprintf("tp-p%d-x", i), "render-A", "m", now)
			if g.fails != round {
				t.Fatalf("version %d in round %d: %d failures in a row, want %d (the wait state was thrown away)", i, round, g.fails, round)
			}
		}
	}
	if len(r.collided) != n {
		t.Errorf("%d entries for %d versions", len(r.collided), n)
	}
}

// The wait state of a version is removed when its version goes or its profile goes, so the memory follows the versions that exist and nothing needs a global clear.
func TestTheWaitStateOfAVersionIsRemovedWhenItsVersionOrItsProfileGoes(t *testing.T) {
	r := bare()
	now := time.Now()
	p, q := pk("p"), pk("q")
	r.holdGate(p, "1", "tp-p-1", "k", "m", now)
	r.holdGate(p, "2", "tp-p-2", "k", "m", now)
	r.holdGate(q, "1", "tp-q-1", "k", "m", now)
	r.pruneGates(p, map[string]bool{"2": true})
	if _, ok := r.collided["tp-p-1"]; ok {
		t.Error("the state of a version that is not wanted any more is kept")
	}
	if _, ok := r.collided["tp-p-2"]; !ok {
		t.Error("the state of a version that is still wanted is gone")
	}
	if _, ok := r.collided["tp-q-1"]; !ok {
		t.Error("the state of another profile is gone")
	}
	r.pruneGates(p, map[string]bool{})
	if _, ok := r.collided["tp-p-2"]; ok {
		t.Error("the state of a profile that has no wanted version is kept")
	}
	if len(r.collided) != 1 {
		t.Errorf("%d entries left, want 1 (the other profile's)", len(r.collided))
	}
}

// A refused render is checked again at once when anything it is made from changed, and not before its wait has passed when nothing did (ADR 0033 Amendment 9,
// point 4).
func TestAGateHoldsOnlyWhileTheInputsOfTheRenderAreTheSameAndTheWaitHasNotPassed(t *testing.T) {
	now := time.Now()
	g := nextGate(gate{}, false, "render-A", "m", now, 10*time.Second, 10*time.Minute)
	if !g.holds("render-A", now.Add(5*time.Second)) {
		t.Error("not held before the wait has passed, with the same inputs")
	}
	if g.holds("render-A", now.Add(11*time.Second)) {
		t.Error("still held after the wait has passed")
	}
	if g.holds("render-B", now.Add(time.Second)) {
		t.Error("held although an input of the render changed: it must be checked at once")
	}
}
