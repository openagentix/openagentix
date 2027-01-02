package registryctl

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// snapshot is what one evaluation reads, copied out of the cache so that the logic runs without the lock.
type snapshot struct {
	exists    bool
	itemGen   int64
	versions  []registry.Version
	vobj      map[string]*obj // version objects by name
	approvals []registry.Approval
	aobj      map[string]*obj
	orphans   []orphan
	servers   map[registry.ServerKey]registry.VersionResult
	loaded    []string
	known     map[registry.KnownKey]bool
	stopped   map[registry.KnownKey]string // the versions of this item this run saw Retired or Deprecated, with the state (memory that only says no)
	dels      uint64                       // the deletion counter of the namespace when the caches were copied
	usedBy    int32                        // servers: the profiles that pin a version of it
	held      registry.Held                // profiles: what the gateway controller holds back
	facts     *GatewayFacts                // profiles: what the gateway controller knows of the gateways (immutable once stored)
	hint      string                       // profiles: the version object that only the stored status names as served (this process has not evaluated the profile), "" when none
	reach     map[string]string            // servers: status.reachable of each version object
}

type orphan struct {
	name string
	spec api.RegistryApprovalSpec
	obj  *obj
}

func (c *Controller) trace(k Key) {
	if c.cfg.Trace != nil {
		c.cfg.Trace(k)
	}
}

// evaluate runs the decision logic for one item and writes the status of the item, of its versions and of the approvals that name them.
func (c *Controller) evaluate(ctx context.Context, k Key) {
	c.mu.Lock()
	ready := c.ready[k.NS]
	c.mu.Unlock()
	if !ready {
		return // a cache of this namespace (or the platform namespace) is not in sync: nothing is decided from it. The pass that follows a good list queues the key again
	}
	c.trace(k)
	if k.Kind == api.RegistryApprovalKind {
		c.evaluateStray(ctx, k)
		return
	}
	// A profile reads the evaluated server versions it pins. A server version that is in the cache and has no result yet is evaluated first,
	// so that the profile never reads "not there" for something that only waits in the queue.
	if k.Kind == api.ToolProfileKind {
		for _, sk := range c.pinsOf(k) {
			if _, have := c.result(sk); !have && c.hasServerVersion(sk) {
				c.evaluate(ctx, Key{sk.Namespace, api.ToolServerKind, itemOf(sk.Name)})
			}
		}
	}
	snap := c.snapshotOf(k)
	ns := c.cfg.Policy.NamespaceFor(k.NS)
	now := c.cfg.Now()
	res, activeKnown := c.judge(ctx, k, snap, ns)
	if len(res.PolicyProblems) > 0 {
		// the policy was refused at load, so this cannot happen. If it does it is a bug: say so and write no answer that could be read as a yes.
		c.cfg.Log.Error("registry policy has an entry without a normal form at run time: this is a bug, no status is written", "outcome", "policy_problem", "kind", k.Kind, "namespace", k.NS, "item", k.Name)
		return
	}
	if k.Kind == api.ToolServerKind {
		c.storeServerResults(k, res)
	}
	c.remember(k.NS, res, activeKnown)

	stamp := now.UTC().Format(time.RFC3339)
	var failed bool
	write := func(kind, name string, desired map[string]any) {
		if err := c.writeStatus(ctx, k.NS, kind, name, desired); err != nil {
			failed = true
		}
	}
	if snap.exists {
		write(k.Kind, k.Name, c.itemStatus(k, res, snap, stamp))
	}
	vk := versionKindOf(k.Kind)
	for i := range res.Versions {
		v := res.Versions[i]
		o := snap.vobj[v.Name]
		if o == nil {
			continue
		}
		c.noteState(k.NS, vk, v, ns.Mode)
		write(vk, v.Name, c.versionStatus(vk, k.NS, v, o, snap, stamp))
		for _, a := range v.Approvals {
			if ao := snap.aobj[a.Name]; ao != nil {
				write(api.RegistryApprovalKind, a.Name, c.approvalStatus(a, ao, stamp))
			}
		}
	}
	for _, o := range snap.orphans {
		write(api.RegistryApprovalKind, o.name, c.orphanStatus(o, stamp))
	}
	if k.Kind == api.ToolProfileKind {
		c.profileEvaluated(k, res, snap.hint)
	}
	if failed {
		c.retryLater(k)
	}
}

// itemInput is the input of the decision logic for one item, with the namespace as the caller knows it.
func (c *Controller) itemInput(k Key, snap snapshot, ns registry.Namespace) registry.ItemInput {
	return registry.ItemInput{
		Namespace: ns, PlatformNamespace: c.platform, Policy: c.pol, Now: c.cfg.Now(),
		Kind: k.Kind, Name: k.Name, Exists: snap.exists, Versions: snap.versions, Approvals: snap.approvals,
		Known: snap.known, Stopped: snap.stopped, Seeds: c.seeds, Servers: snap.servers, LoadedNamespaces: snap.loaded, Held: snap.held,
	}
}

// judge runs the decision logic for one item, once, with the phase of its namespace: a kept answer that is valid for the snapshot, else one read (see
// phase.go). activeKnown is true when the answer says the namespace is not being deleted, which is the only answer that lets the memory of stops go.
func (c *Controller) judge(ctx context.Context, k Key, snap snapshot, ns registry.Namespace) (res registry.ItemResult, activeKnown bool) {
	term, unknown := c.phaseFor(ctx, k.NS, snap.dels)
	ns.Terminating, ns.TerminatingUnknown = term, unknown
	return registry.EvaluateItem(c.itemInput(k, snap, ns)), !term && !unknown
}

// evaluateStray writes the status of an approval that names no version kind: there is no version for it to count for.
func (c *Controller) evaluateStray(ctx context.Context, k Key) {
	c.mu.Lock()
	o := c.stores[skey{k.NS, api.RegistryApprovalKind}].objs[k.Name]
	c.mu.Unlock()
	if o == nil {
		return
	}
	stamp := c.cfg.Now().UTC().Format(time.RFC3339)
	if err := c.writeStatus(ctx, k.NS, api.RegistryApprovalKind, k.Name, c.orphanStatus(orphan{name: k.Name, spec: specOfApproval(o), obj: o}, stamp)); err != nil {
		c.retryLater(k)
	}
}

// retryLater queues the key again after the backoff. There is at most one pending retry per key: a second failure of the same object while a retry
// waits adds nothing. The entry goes away when the timer fires.
func (c *Controller) retryLater(k Key) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.retries[k]; ok {
		return
	}
	c.retries[k] = c.cfg.AfterFunc(c.cfg.Backoff, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.retries, k)
		c.enqueue(k)
	})
}

func (c *Controller) pinsOf(k Key) []registry.ServerKey {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []registry.ServerKey
	for name := range c.versionsByItem[k] {
		out = append(out, c.pinsByVersion[vkey{k.NS, name}]...)
	}
	return out
}

func (c *Controller) result(sk registry.ServerKey) (registry.VersionResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.serverRes[sk]
	return r, ok
}

func (c *Controller) hasServerVersion(sk registry.ServerKey) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stores[skey{sk.Namespace, api.ToolServerVersionKind}]
	return st != nil && c.ready[sk.Namespace] && st.objs[sk.Name] != nil
}

// snapshotOf copies what the logic needs for one item out of the cache and the indexes. Its cost is the versions and approvals of this one item.
func (c *Controller) snapshotOf(k Key) snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked(k)
}

// snapshotLocked is snapshotOf for a caller that holds c.mu.
func (c *Controller) snapshotLocked(k Key) snapshot {
	s := snapshot{dels: c.dels[k.NS], vobj: map[string]*obj{}, aobj: map[string]*obj{}}
	vk := versionKindOf(k.Kind)
	if it := c.stores[skey{k.NS, k.Kind}].objs[k.Name]; it != nil && k.Name != "" {
		s.exists, s.itemGen = true, it.Gen
	}
	vst := c.stores[skey{k.NS, vk}]
	ast := c.stores[skey{k.NS, api.RegistryApprovalKind}]
	names := make([]string, 0, len(c.versionsByItem[k]))
	for name := range c.versionsByItem[k] {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		o := vst.objs[name]
		if o == nil {
			continue
		}
		s.vobj[name] = o
		for h := range c.known[okey{k.NS, vk, name}] {
			if s.known == nil {
				s.known = map[registry.KnownKey]bool{}
			}
			s.known[registry.KnownKey{Kind: vk, Name: name, Hash: h}] = true
		}
		for h, state := range c.retiredSeen[okey{k.NS, vk, name}] {
			if s.stopped == nil {
				s.stopped = map[registry.KnownKey]string{}
			}
			s.stopped[registry.KnownKey{Kind: vk, Name: name, Hash: h}] = state
		}
		s.versions = append(s.versions, registry.Version{Kind: vk, Name: name, Created: o.Created, Spec: o.Spec})
		for an := range c.appsBySubject[subj{k.NS, vk, name}] {
			if ao := ast.objs[an]; ao != nil {
				s.aobj[an] = ao
				s.approvals = append(s.approvals, registry.Approval{Name: an, Created: ao.Created, Spec: specOfApproval(ao)})
			}
		}
	}
	for sj := range c.subjectsByItem[k] {
		if sj.Kind == vk && s.vobj[sj.Name] != nil {
			continue
		}
		for an := range c.appsBySubject[sj] {
			if ao := ast.objs[an]; ao != nil {
				s.orphans = append(s.orphans, orphan{an, specOfApproval(ao), ao})
			}
		}
	}
	sort.Slice(s.orphans, func(i, j int) bool { return s.orphans[i].name < s.orphans[j].name })
	if k.Kind == api.ToolProfileKind {
		s.servers = map[registry.ServerKey]registry.VersionResult{}
		loaded := map[string]bool{}
		for name := range c.versionsByItem[k] {
			for _, sk := range c.pinsByVersion[vkey{k.NS, name}] {
				if r, ok := c.serverRes[sk]; ok {
					s.servers[sk] = r
				}
				if c.ready[sk.Namespace] && sk.Namespace != k.NS {
					loaded[sk.Namespace] = true
				}
			}
		}
		if c.ready[c.platform] && c.platform != k.NS {
			loaded[c.platform] = true
		}
		for n := range loaded {
			s.loaded = append(s.loaded, n)
		}
		sort.Strings(s.loaded)
	}
	if k.Kind == api.ToolServerKind {
		profiles := map[Key]bool{}
		for name := range c.versionsByItem[k] {
			for v := range c.pinnedBy[registry.ServerKey{Namespace: k.NS, Name: name}] {
				profiles[Key{v.NS, api.ToolProfileKind, itemOf(v.Name)}] = true
			}
		}
		s.usedBy = int32(len(profiles))
		s.reach = map[string]string{}
		for name := range c.versionsByItem[k] {
			s.reach[name] = c.reachOf(registry.ServerKey{Namespace: k.NS, Name: name})
		}
	}
	if k.Kind == api.ToolProfileKind {
		if h := c.held[k]; len(h) > 0 {
			s.held = make(registry.Held, len(h))
			for vk, m := range h {
				s.held[vk] = m
			}
		}
		s.facts = c.facts[k]
		if c.cfg.GatewayGate {
			last, fromStore := c.servedNow(k)
			if fromStore {
				s.hint = last
			}
			for name := range c.versionsByItem[k] {
				if name == last {
					continue
				}
				if c.seededVersion(k.NS, versionOf(name, k.Name)) {
					continue // the chart's own gateway serves it (no gateway of this controller will ever report on it): nothing to wait for (ADR 0033 Amendment 11)
				}
				if g, ok := s.facts.version(name); ok && g.Ready == "True" {
					continue
				}
				if s.held == nil {
					s.held = registry.Held{}
				}
				vk := registry.VersionKey{Kind: api.ToolProfileVersionKind, Name: name}
				if _, set := s.held[vk]; !set {
					if last == "" {
						s.held[vk] = "the tool gateway of the version " + versionOf(name, k.Name) + " is not ready yet, and the profile serves the version once it is"
					} else {
						s.held[vk] = "the tool gateway of the version " + versionOf(name, k.Name) + " is not ready yet, and the profile keeps serving the version it serves now until it is"
					}
				}
			}
		}
	}
	return s
}

// servedNow is the version object a profile item serves now: the one it served when it was last evaluated, and, in a process that has not evaluated it yet
// (a restart), the one its stored status says (fromStore is then true). A version other than this one is not served until the tool gateway controller says its
// gateway is ready, so a restart with no facts in memory holds every other version back instead of letting it through (ADR 0033 Amendment 7). Callers hold c.mu.
func (c *Controller) servedNow(k Key) (obj string, fromStore bool) {
	if _, seen := c.lastServed[k]; seen {
		return c.lastServed[k], false
	}
	it := c.stores[skey{k.NS, k.Kind}].objs[k.Name]
	if it == nil || len(it.Status) == 0 {
		return "", false
	}
	var st struct {
		ServedVersion string `json:"servedVersion"`
	}
	if json.Unmarshal(it.Status, &st) != nil || st.ServedVersion == "" {
		return "", false
	}
	return k.Name + "." + st.ServedVersion, true
}

// storeServerResults keeps the evaluated server versions for the profiles that pin them, and queues the profiles of every version whose result changed.
func (c *Controller) storeServerResults(k Key, res registry.ItemResult) {
	c.mu.Lock()
	defer c.mu.Unlock()
	old := c.serverKeysOf[k]
	next := make([]registry.ServerKey, 0, len(res.Versions))
	changed := map[registry.ServerKey]bool{}
	for _, sk := range old {
		changed[sk] = true // gone unless the item still has it below
	}
	for _, v := range res.Versions {
		sk := registry.ServerKey{Namespace: k.NS, Name: v.Name}
		next = append(next, sk)
		if prev, ok := c.serverRes[sk]; ok && reflect.DeepEqual(prev, v) {
			delete(changed, sk)
			continue
		}
		c.serverRes[sk] = v
		changed[sk] = true
	}
	still := map[registry.ServerKey]bool{}
	for _, sk := range next {
		still[sk] = true
	}
	for _, sk := range old {
		if !still[sk] {
			delete(c.serverRes, sk)
		}
	}
	c.serverKeysOf[k] = next
	for sk := range changed {
		for v := range c.pinnedBy[sk] {
			c.enqueue(Key{v.NS, api.ToolProfileKind, itemOf(v.Name)})
		}
	}
}

// remember keeps, for this run only, which content was counted as approved. The logic uses it only to call a version Lapsed instead of Draft.
func (c *Controller) remember(ns string, res registry.ItemResult, activeKnown bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, v := range res.Versions {
		if v.Hash == "" {
			continue
		}
		if v.State == api.StateApproved || v.State == api.StateDeprecated {
			if !c.known[okey{ns, v.Kind, v.Name}][v.Hash] {
				if c.known[okey{ns, v.Kind, v.Name}] == nil {
					c.known[okey{ns, v.Kind, v.Name}] = map[string]bool{}
				}
				c.known[okey{ns, v.Kind, v.Name}][v.Hash] = true
				c.gen++
			}
		}
		// The memory of stops (ADR 0033 Amendment 6, point 6): a version counted as Retired or Deprecated is remembered with that state. An entry goes
		// down (or goes away) only in an evaluation that had a valid answer "not terminating" for its own snapshot: then the approvals that are left decide.
		ok := okey{ns, v.Kind, v.Name}
		cur, was := "", c.retiredSeen[ok][v.Hash]
		if stateRank(v.State) > 0 {
			cur = v.State
		}
		next := was
		switch {
		case activeKnown:
			next = cur
		case stateRank(cur) > stateRank(was):
			next = cur
		}
		if next != was {
			if next == "" {
				delete(c.retiredSeen[ok], v.Hash)
				if len(c.retiredSeen[ok]) == 0 {
					delete(c.retiredSeen, ok)
				}
			} else {
				if c.retiredSeen[ok] == nil {
					c.retiredSeen[ok] = map[string]string{}
				}
				c.retiredSeen[ok][v.Hash] = next
			}
			c.gen++
		}
	}
}

// noteState logs one line when the state of a version differs from the last one this run computed: kind, namespace, name, state, the approval
// that decided it and the mode. Never a user name and never a credential.
func (c *Controller) noteState(ns, kind string, v registry.VersionResult, mode string) {
	key := okey{ns, kind, v.Name}
	c.mu.Lock()
	prev, had := c.lastState[key]
	c.lastState[key] = v.State
	c.mu.Unlock()
	if had && prev == v.State {
		return
	}
	level := c.cfg.Log.Info
	if !had {
		level = c.cfg.Log.Debug
	}
	level("registry version state", "outcome", "state", "kind", kind, "namespace", ns, "name", v.Name, "state", v.State, "approval", v.DecidedBy, "mode", mode, "blocked", v.Blocked)
}

// writeStatus patches the status of one object when, and only when, it differs from the status the controller computed. A found status is
// never an input to a decision: keys it has that the computed one has not are removed, values that differ are overwritten.
//
// A status the API server refuses as invalid (422) is never sent again as it is: sending it again cannot change the answer. The object gets the smallest
// valid status instead, which says that its state cannot be reported and carries no accepted, approved or served value. It is logged once, with the
// name and nothing of the content. The full status is tried again the next time the object is evaluated, which a change of the object causes.
func (c *Controller) writeStatus(ctx context.Context, ns, kind, name string, desired map[string]any) error {
	key := okey{ns, kind, name}
	err := c.send(ctx, key, desired)
	if err == nil {
		c.mu.Lock()
		delete(c.refused, key)
		c.mu.Unlock()
		return nil
	}
	if !kube.IsInvalid(err) {
		return err
	}
	c.mu.Lock()
	first := !c.refused[key]
	c.refused[key] = true
	o := c.stores[skey{ns, kind}].objs[name]
	c.mu.Unlock()
	if first {
		c.cfg.Log.Error("the API server refused the status of a registry object: it is reported as not reportable until the object changes", "outcome", "status_refused", "kind", kind, "namespace", ns, "name", name)
	}
	if o == nil {
		return nil
	}
	return c.send(ctx, key, cannotReport(kind, o, c.cfg.Now().UTC().Format(time.RFC3339)))
}

// cannotReport is the smallest valid status: one condition that says the state is not known to the reader of the status. It names no state, hash,
// approval, version or served value.
func cannotReport(kind string, o *obj, stamp string) map[string]any {
	typ := "Accepted"
	if kind == api.ToolServerKind || kind == api.ToolProfileKind {
		typ = "Ready"
	}
	return map[string]any{"observedGeneration": o.Gen, "conditions": []any{map[string]any{
		"type": typ, "status": "Unknown", "reason": "Unknown", "observedGeneration": o.Gen, "lastTransitionTime": stamp,
		"message": "the API server refused the status of this object, so the controller cannot report its state. The state is not known from this status",
	}}}
}

// send patches the difference between the status found in the cache and want, and does nothing when there is none.
func (c *Controller) send(ctx context.Context, key okey, desired map[string]any) error {
	ns, kind, name := key.NS, key.Kind, key.Name
	c.mu.Lock()
	o := c.stores[skey{ns, kind}].objs[name]
	c.mu.Unlock()
	if o == nil {
		return nil // gone
	}
	want := normalize(desired)
	var found map[string]any
	if len(o.Status) > 0 {
		_ = json.Unmarshal(o.Status, &found)
	}
	patch, changed := diffPatch(want, found)
	sum := hashOf(want)
	if !changed {
		c.mu.Lock()
		c.desired[key] = sum
		c.mu.Unlock()
		return nil
	}
	if err := c.pace(ctx); err != nil {
		return err
	}
	// The status we are about to write is recorded first: the watch can deliver the event of this very write before the patch call returns, and
	// that event must be recognised as ours, not queued as somebody else's edit.
	c.mu.Lock()
	c.desired[key] = sum
	c.mu.Unlock()
	if err := c.cfg.Kube.PatchMerge(ctx, resourceFor(kind), ns, name, "status", kube.Object{"status": patch}); err != nil {
		c.mu.Lock()
		delete(c.desired, key)
		c.mu.Unlock()
		if kube.IsNotFound(err) {
			return nil
		}
		if !kube.IsInvalid(err) {
			c.cfg.Log.Warn("registry status write failed", "outcome", "status_failed", "kind", kind, "namespace", ns, "name", name, "err", err)
		}
		return err
	}
	return nil
}

// pace spaces two status patches by 1/StatusRate seconds.
func (c *Controller) pace(ctx context.Context) error {
	if c.cfg.StatusRate <= 0 {
		return ctx.Err()
	}
	gap := time.Duration(float64(time.Second) / c.cfg.StatusRate)
	c.mu.Lock()
	wait := time.Until(c.lastPatchTime.Add(gap))
	c.lastPatchTime = time.Now().Add(max(wait, 0))
	c.mu.Unlock()
	if wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
	return ctx.Err()
}

func hashOf(m map[string]any) [32]byte {
	b, _ := json.Marshal(m)
	return sha256.Sum256(b)
}

// normalize puts a status through JSON, so that numbers and lists compare the way a found status does.
func normalize(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// diffPatch returns the merge patch that turns found into want: a changed value is written, a key that only found has is set to null (removed).
// Lists are replaced as a whole. changed is false when found already equals want.
func diffPatch(want, found map[string]any) (map[string]any, bool) {
	patch := map[string]any{}
	for k, w := range want {
		f, ok := found[k]
		wm, wIsMap := w.(map[string]any)
		fm, fIsMap := f.(map[string]any)
		switch {
		case ok && wIsMap && fIsMap:
			if sub, ch := diffPatch(wm, fm); ch {
				patch[k] = sub
			}
		case !ok || !reflect.DeepEqual(w, f):
			patch[k] = w
		}
	}
	for k := range found {
		if _, ok := want[k]; !ok {
			patch[k] = nil
		}
	}
	return patch, len(patch) > 0
}

func (c *Controller) String() string {
	return fmt.Sprintf("registry controller (%d namespaces)", len(c.served))
}

// seededVersion says whether a version string is a chart-seeded one: a chart- version of the platform namespace (the guard reserves the prefix to the platform
// approver identities, and the decision logic serves one only when its hash is in the seed list). The controller renders no tool gateway for it: the chart does.
func (c *Controller) seededVersion(ns, version string) bool {
	return ns == c.platform && strings.HasPrefix(version, "chart-")
}
