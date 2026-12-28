package registryctl

import (
	"context"
	"fmt"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// The phase of a served namespace (ADR 0033 Amendment 6, point 6). The decision logic needs to know whether a namespace is being deleted in two
// cases only: a version is Lapsed (it is reported as NamespaceTerminating, not as Lapsed), and a version this run saw stopped has lost its Retired
// approval (the deletion of a namespace takes the approvals with it, and that must not bring a stopped tool back). The controller asks only then, with
// one GET of the Namespace object by name: never a list and never a watch. A failed read is "unknown", never "not terminating".

// PhaseTTL is how long the answer about a namespace is kept: the controller reads a namespace at most once in this time (error answers included).
const PhaseTTL = 10 * time.Second

// namespaceRes is the Namespace kind: cluster scoped, read by name only.
var namespaceRes = kube.Resource{Version: "v1", Plural: "namespaces", Kind: "Namespace", Namespaced: false}

type phaseEntry struct {
	at          time.Time
	terminating bool
	err         error
}

// Terminating tells whether a served namespace is being deleted: one GET of its Namespace object by name, 404 meaning it is gone (terminating). The
// answer, an error included, is kept for PhaseTTL, and callers that arrive while one read runs share it. An error means the answer is unknown, and a
// caller must never take it for "not terminating". A namespace that is not served is an error without a request.
func (c *Controller) Terminating(ctx context.Context, ns string) (bool, error) {
	lock := c.phaseLock[ns]
	if lock == nil {
		return false, fmt.Errorf("the namespace %s is not served by the registry controller", ns)
	}
	lock.Lock()
	defer lock.Unlock()
	if e := c.phaseFresh(ns); e != nil {
		return e.terminating, e.err
	}
	o, err := c.cfg.Kube.Get(ctx, namespaceRes, "", ns)
	terminating := false
	switch {
	case err == nil:
		st, _ := o["status"].(map[string]any)
		phase, _ := st["phase"].(string)
		terminating = phase == "Terminating" || kube.Meta(o).String("deletionTimestamp") != ""
	case kube.IsNotFound(err):
		terminating, err = true, nil
	default:
		if ctx.Err() != nil {
			return false, ctx.Err() // a stop of the controller is not an answer about the namespace: nothing is kept
		}
		err = fmt.Errorf("the phase of the namespace %s could not be read: %w", ns, err)
	}
	c.mu.Lock()
	prev := c.phases[ns]
	c.phases[ns] = &phaseEntry{at: c.cfg.Now(), terminating: terminating, err: err}
	if prev == nil || prev.terminating != terminating || (prev.err == nil) != (err == nil) {
		c.gen++
		if err != nil {
			c.cfg.Log.Warn("the phase of a registry namespace is unknown: no stop is lifted in it until it can be read", "outcome", "phase_unknown", "namespace", ns, "err", err)
		} else if terminating {
			c.cfg.Log.Info("a registry namespace is being deleted", "outcome", "namespace_terminating", "namespace", ns)
		}
	}
	c.mu.Unlock()
	return terminating, err
}

// phaseFresh is the kept answer about a namespace when it is not older than PhaseTTL, else nil.
func (c *Controller) phaseFresh(ns string) *phaseEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.phases[ns]
	if e == nil {
		return nil
	}
	if d := c.cfg.Now().Sub(e.at); d < 0 || d >= PhaseTTL {
		return nil
	}
	return e
}

// phaseKnown is what a read of the controller's own cache can say about a namespace without a request: the fresh answer, or unknown.
func (c *Controller) phaseKnown(ns string) (terminating, unknown bool) {
	e := c.phaseFresh(ns)
	if e == nil || e.err != nil {
		return false, true
	}
	return e.terminating, false
}

// needsPhase says whether the answer of a namespace could change the result of an item: a version is Lapsed, or a version this run saw stopped is not
// stopped any more. Nothing else in the logic reads the phase, so with neither the controller asks nothing.
func needsPhase(res registry.ItemResult, stopped map[registry.KnownKey]bool) bool {
	for _, v := range res.Versions {
		if v.State == api.StateLapsed {
			return true
		}
		if len(stopped) > 0 && v.State != api.StateRetired && stopped[registry.KnownKey{Kind: v.Kind, Name: v.Name, Hash: v.Hash}] {
			return true
		}
	}
	return false
}
