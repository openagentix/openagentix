package registryctl

import (
	"context"
	"fmt"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
)

// The phase of a served namespace (ADR 0033 Amendment 6, point 6).
//
// Why an answer "not terminating" is valid by what the controller has seen and not by time. A stop must never go back to a yes because the namespace is
// being deleted: the deletion of a namespace takes its approvals with it, and a deleted Retired approval looks like a break-glass deletion. So the
// controller must know, for every evaluation, whether the namespace is terminating. The facts that make this safe:
//   - A namespace is given its deletion timestamp before any object in it is deleted.
//   - A GET of the Namespace object by name, with no resourceVersion, is a consistent read: it shows every change made before it started.
//   - The controller counts, for each served namespace, the objects its caches lose (a deleted event, an object that a new list no longer has, an
//     object that begins to be deleted). The counter goes up under the same lock that guards the caches.
//
// An answer records the counter as it was just before its GET started. A snapshot of the caches records the counter at the moment it is copied. An
// answer "not terminating" is valid for a snapshot only when its counter is not lower than the snapshot's: then the read was made after every deletion
// the snapshot contains, and a namespace that was terminating at that deletion would have said so. No clock takes part in this. After a deletion is seen
// the next evaluation reads again, once, and the answer is kept for the evaluations that follow until the next deletion.
//
// An answer "terminating" and an answer that is an error only ever say no (nothing is lifted), so they are kept for PhaseTTL: this bounds the requests
// while a namespace is being deleted or cannot be read. A namespace whose phase was never read with success in this process is not evaluated at all
// (see readFirstPhase), so the memory of stops, which a restart loses, cannot be missed by a read made before the lists.

// PhaseTTL is how long an answer "terminating", or an error, is kept.
const PhaseTTL = 10 * time.Second

// namespaceRes is the Namespace kind: cluster scoped, read by name only.
var namespaceRes = kube.Resource{Version: "v1", Plural: "namespaces", Kind: "Namespace", Namespaced: false}

type phaseEntry struct {
	ctr         uint64 // the deletion counter of the namespace just before the read began
	at          time.Time
	terminating bool
	err         error
}

// phaseKept is the kept answer when it is valid for a snapshot taken at deletion counter snapCtr. ok is false when there is none.
func (c *Controller) phaseKept(ns string, snapCtr uint64) (terminating, unknown, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.phases[ns]
	if e == nil {
		return false, false, false
	}
	age := c.cfg.Now().Sub(e.at)
	fresh := age >= 0 && age < PhaseTTL
	switch {
	case e.err != nil:
		return false, true, fresh
	case e.terminating:
		return true, false, fresh
	}
	return false, false, e.ctr >= snapCtr
}

// phaseFor gives the phase of a namespace for a snapshot taken at deletion counter snapCtr: a kept answer when it is valid for it, else one GET of the
// Namespace object by name. Callers that arrive while a read runs wait for it and use its answer only if it is valid for their own snapshot. A 404 means
// the namespace is gone, which is terminating. Any other error is unknown, never "not terminating".
func (c *Controller) phaseFor(ctx context.Context, ns string, snapCtr uint64) (terminating, unknown bool) {
	return c.readPhase(ctx, ns, snapCtr, false)
}

// readPhase is phaseFor; force skips a kept answer that is an error, for the retry of the first read.
func (c *Controller) readPhase(ctx context.Context, ns string, snapCtr uint64, force bool) (terminating, unknown bool) {
	lock := c.phaseLock[ns]
	if lock == nil {
		return false, true // not a served namespace: no request
	}
	lock.Lock()
	defer lock.Unlock()
	if t, u, ok := c.phaseKept(ns, snapCtr); ok && !(force && u) {
		return t, u
	}
	c.mu.Lock()
	ctr := c.dels[ns]
	c.mu.Unlock()
	o, err := c.cfg.Kube.Get(ctx, namespaceRes, "", ns)
	terminating = false
	switch {
	case err == nil:
		st, _ := o["status"].(map[string]any)
		phase, _ := st["phase"].(string)
		terminating = phase == "Terminating" || kube.Meta(o).String("deletionTimestamp") != ""
	case kube.IsNotFound(err):
		terminating, err = true, nil
	default:
		if ctx.Err() != nil {
			return false, true // a stop of the controller is not an answer about the namespace: nothing is kept
		}
		err = fmt.Errorf("the phase of the namespace %s could not be read: %w", ns, err)
	}
	c.mu.Lock()
	prev := c.phases[ns]
	c.phases[ns] = &phaseEntry{ctr: ctr, at: c.cfg.Now(), terminating: terminating, err: err}
	if prev == nil || prev.terminating != terminating || (prev.err == nil) != (err == nil) {
		c.gen++
		if err != nil {
			c.cfg.Log.Warn("the phase of a registry namespace is unknown: no stop is lifted in it until it can be read", "outcome", "phase_unknown", "namespace", ns, "err", err)
		} else if terminating {
			c.cfg.Log.Info("a registry namespace is being deleted", "outcome", "namespace_terminating", "namespace", ns)
		}
	}
	c.mu.Unlock()
	return terminating, err != nil
}

// Terminating tells whether a served namespace is being deleted, for the state of the caches now. An error means the answer is unknown, and a caller
// must never take it for "not terminating". A namespace that is not served is an error without a request.
func (c *Controller) Terminating(ctx context.Context, ns string) (bool, error) {
	if c.phaseLock[ns] == nil {
		return false, fmt.Errorf("the namespace %s is not served by the registry controller", ns)
	}
	c.mu.Lock()
	ctr := c.dels[ns]
	c.mu.Unlock()
	t, u := c.phaseFor(ctx, ns, ctr)
	if u {
		return false, fmt.Errorf("the phase of the namespace %s is not known", ns)
	}
	return t, nil
}

// readFirstPhase reads the phase of a namespace once its caches are in sync, and again after the backoff until a read works. Until it has, the
// namespace is not loaded: nothing is evaluated from it and the readiness page names it. It runs once for each served namespace.
func (c *Controller) readFirstPhase(ctx context.Context, ns string) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-c.phaseKick[ns]:
		}
		for ctx.Err() == nil {
			c.mu.Lock()
			done, synced, ctr := c.phaseRead[ns], c.nsSynced(ns), c.dels[ns]
			c.mu.Unlock()
			if done || !synced {
				break
			}
			if _, unknown := c.readPhase(ctx, ns, ctr, true); !unknown {
				c.mu.Lock()
				c.phaseRead[ns] = true
				c.gen++
				c.checkReady()
				c.mu.Unlock()
				return
			}
			t := time.NewTimer(c.cfg.Backoff)
			select {
			case <-ctx.Done():
			case <-t.C:
			}
			t.Stop()
		}
	}
}

// stateRank orders the states a stop memory holds: nothing, Deprecated, Retired.
func stateRank(state string) int {
	switch state {
	case api.StateRetired:
		return 2
	case api.StateDeprecated:
		return 1
	}
	return 0
}
