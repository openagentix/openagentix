package registryctl

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// The calls that resolution reads (ADR 0033 Amendment 6, point 5). Nothing in this release calls them from a controller of agents: they are built and
// tested so that the step that resolves a profile has what it needs.

// memoEntry is a Profile answer kept for one state of the caches.
type memoEntry struct {
	gen  uint64
	at   time.Time
	res  *registry.ItemResult
	pres Presence
	hint string // the version object that only the stored status named as served when this answer was made (see profileEvaluated)
}

// profileMemoTTL bounds how long an answer is reused when nothing changed: the logic reads the clock (a date of a mode entry passes).
const profileMemoTTL = PhaseTTL

// maxProfileMemo bounds the kept answers (a caller can ask for any name).
const maxProfileMemo = 512

// Profile evaluates a ToolProfile and the server versions it pins from the caches now, with the decision logic and the same hold of a stop as the status
// path, and returns the result. The server versions are evaluated again here, not read from what the status path stored, so the answer never lags behind the
// caches. Nothing is written and nothing is stored in the status path's results.
//
// The answer is NotLoaded, with no result, unless the caches of the profile's namespace and of the platform namespace are both in sync: it never answers from a
// namespace that is not. Absent is a loaded namespace with no such profile (the result then says Exists false, and still carries what its versions would be).
// The caller must not change the returned result: the same key in one state of the caches gives the same pointer.
func (c *Controller) Profile(ns, name string) (*registry.ItemResult, Presence) {
	res, pres, _ := c.profile(ns, name)
	return res, pres
}

// profile is Profile with the hint that the answer rests on ("" when it rests on none).
func (c *Controller) profile(ns, name string) (*registry.ItemResult, Presence, string) {
	k := Key{ns, api.ToolProfileKind, name}
	c.mu.Lock()
	if st := c.stores[skey{ns, api.ToolProfileKind}]; st == nil || !c.nsLoaded(ns) || !c.nsLoaded(c.platform) {
		c.mu.Unlock()
		return nil, NotLoaded, ""
	}
	now := c.cfg.Now()
	if m, ok := c.memo[k]; ok && m.gen == c.gen && now.Sub(m.at) >= 0 && now.Sub(m.at) < profileMemoTTL {
		c.mu.Unlock()
		return m.res, m.pres, m.hint
	}
	gen := c.gen
	snap := c.snapshotLocked(k)
	pres := Absent
	if snap.exists {
		pres = Present
	}
	// the server versions the profile pins are evaluated from the caches now, each from its own item
	servers := map[registry.ServerKey]registry.VersionResult{}
	loaded := map[string]bool{}
	type pending struct {
		key  Key
		snap snapshot
		want map[registry.ServerKey]bool
	}
	items := map[Key]*pending{}
	for name := range c.versionsByItem[k] {
		for _, sk := range c.pinsByVersion[vkey{ns, name}] {
			if !c.nsLoaded(sk.Namespace) {
				continue // not loaded: nothing is read from it, and the logic says so (the namespace is not loaded)
			}
			if sk.Namespace != ns {
				loaded[sk.Namespace] = true
			}
			ik := Key{sk.Namespace, api.ToolServerKind, itemOf(sk.Name)}
			p := items[ik]
			if p == nil {
				p = &pending{key: ik, snap: c.snapshotLocked(ik), want: map[registry.ServerKey]bool{}}
				items[ik] = p
			}
			p.want[sk] = true
		}
	}
	if c.platform != ns {
		loaded[c.platform] = true
	}
	c.mu.Unlock()

	for _, p := range items {
		r := c.judgeCached(p.key, p.snap)
		for _, v := range r.Versions {
			if sk := (registry.ServerKey{Namespace: p.key.NS, Name: v.Name}); p.want[sk] {
				servers[sk] = v
			}
		}
	}
	snap.servers = servers
	snap.loaded = snap.loaded[:0]
	for n := range loaded {
		snap.loaded = append(snap.loaded, n)
	}
	sort.Strings(snap.loaded)
	res := c.judgeCached(k, snap)
	out := &res

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.gen == gen { // nothing changed while this was computed: keep it for the next caller of this state
		if c.memoGen != gen || len(c.memo) >= maxProfileMemo { // answers are kept for the present state of the caches only, and never more than a bound
			c.memo = map[Key]memoEntry{}
			c.memoGen = gen
		}
		c.memo[k] = memoEntry{gen: gen, at: now, res: out, pres: pres, hint: snap.hint}
	}
	return out, pres, snap.hint
}

// judgeCached is judge for a caller that makes no request: the phase of the namespace is the controller's kept answer when it is valid for this snapshot
// by the rule in phase.go, else unknown. An unknown phase can only hold a stop, never lift one.
func (c *Controller) judgeCached(k Key, snap snapshot) registry.ItemResult {
	ns := c.cfg.Policy.NamespaceFor(k.NS)
	term, unknown, ok := c.phaseKept(k.NS, snap.dels)
	if !ok {
		term, unknown = false, true
	}
	ns.Terminating, ns.TerminatingUnknown = term, unknown
	return registry.EvaluateItem(c.itemInput(k, snap, ns))
}

// OnChange registers f to be called with the key of a ToolProfile whenever the result the controller evaluated for it differs from the last one it
// evaluated, and for the first evaluation of each profile. f runs on the evaluation goroutine, after the status of the item was written, without a lock
// of the controller held: it must be quick and must not block. Register before Run.
func (c *Controller) OnChange(f func(Key)) {
	c.mu.Lock()
	c.onChange = append(c.onChange, f)
	c.mu.Unlock()
}

// profileEvaluated tells the callbacks of OnChange when the evaluated result of a profile is new, and keeps the two facts about the served version that the
// gateway controller asks for (ProfileServed). hint is the version object that the stored status alone named as served when this result was decided ("" when
// it did not, see servedNow).
//
// The served version rests on the stored status when this is the first result of the profile in this process, the stored status named that very version, and
// no report of its gateway has been seen: the result then says "served" because the hint lifted the hold on that version, not because anything showed it works.
// The mark is kept until the served version is another one or its gateway reports ready. Nothing of a profile is kept once the profile is gone, so the
// memory is bounded by the profiles that exist.
func (c *Controller) profileEvaluated(k Key, res registry.ItemResult, hint string) {
	b, err := json.Marshal(res)
	sum := sha256.Sum256(b)
	c.mu.Lock()
	prev, had := c.profHash[k]
	if !res.Exists {
		delete(c.lastServed, k)
		delete(c.storedServed, k)
		delete(c.profHash, k)
		c.gen++
		if !had {
			c.mu.Unlock()
			return
		}
		cbs := slices.Clone(c.onChange)
		c.mu.Unlock()
		for _, f := range cbs {
			c.callOnChange(f, k)
		}
		return
	}
	_, seen := c.lastServed[k]
	ready := false
	if f := c.facts[k]; f != nil {
		ready = f.Versions[res.ServedObject].Ready == "True"
	}
	was := c.storedServed[k]
	switch {
	case !seen && hint != "" && hint == res.ServedObject && !ready:
		c.storedServed[k] = hint
	case was != "" && (was != res.ServedObject || ready):
		delete(c.storedServed, k)
	}
	if c.lastServed[k] != res.ServedObject || !seen || c.storedServed[k] != was {
		c.lastServed[k] = res.ServedObject
		c.gen++
	}
	changed := err != nil || !had || prev != sum
	if err == nil {
		c.profHash[k] = sum
	}
	cbs := slices.Clone(c.onChange)
	c.mu.Unlock()
	if !changed {
		return
	}
	for _, f := range cbs {
		c.callOnChange(f, k)
	}
}

// callOnChange runs one callback. A panic in it is recovered and logged with the key: the controller goes on.
func (c *Controller) callOnChange(f func(Key), k Key) {
	defer func() {
		if r := recover(); r != nil {
			c.cfg.Log.Error("an OnChange callback panicked: the controller goes on", "outcome", "callback_panic", "namespace", k.NS, "kind", k.Kind, "name", k.Name, "panic", fmt.Sprint(r))
		}
	}()
	f(k)
}
