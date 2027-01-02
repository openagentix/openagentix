package registrygw

import "github.com/openagentix/openagentix/services/control-plane/internal/kube"

// DeliverForTest hands the cache one object of a kind as if the watch had sent it.
func (r *Reconciler) DeliverForTest(kind int, o kube.Object) { r.upsert(kind, o) }
