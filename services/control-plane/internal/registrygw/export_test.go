package registrygw

import (
	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
)

// DeliverForTest hands the cache one object of a kind as if the watch had sent it.
func (r *Reconciler) DeliverForTest(kind int, o kube.Object) { r.upsert(kind, o) }

// MarkCountForTest is the number of "may need" marks a definition holds.
func (r *Reconciler) MarkCountForTest(def string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.maybe[def])
}

// MarkIndexSizeForTest is the number of profile items that have a mark in the index by profile.
func (r *Reconciler) MarkIndexSizeForTest() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.maybeBy)
}

// OpenForTest says whether the profile item is open to removal for "nobody needs it".
func (r *Reconciler) OpenForTest(ns, profile string) bool {
	return r.needsOpen(registryctl.Key{NS: ns, Kind: api.ToolProfileKind, Name: profile})
}
