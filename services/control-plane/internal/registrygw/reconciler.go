package registrygw

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
)

// Registry is what the reconciler reads from the status controller of the registry (registryctl.Controller) and gives back to it.
type Registry interface {
	Served(ns string) bool
	Profile(ns, name string) (*registry.ItemResult, registryctl.Presence)
	Version(ns, kind, name string) (json.RawMessage, registryctl.Presence)
	OnChange(func(registryctl.Key))
	SetHeld(registryctl.Key, registry.Held)
	SetGatewayFacts(registryctl.Key, registryctl.GatewayFacts)
}

// Caps are the most tool gateways (one pod each) the controller keeps: one served namespace may hold PerNamespace of them, the cluster Total (ADR 0033
// section 7 and Amendment 7, point 4). A gateway that exists is never removed by a cap; a version that has none and would pass a cap is not rendered.
type Caps struct{ PerNamespace, Total int }

// Config of the reconciler.
type Config struct {
	Reg     Registry
	Tools   Adapter
	Kube    Kube
	Caps    Caps
	Log     *slog.Logger
	Backoff time.Duration // the wait after a failed pass or list (10 seconds)
	// AllowedOrigins are the remote origins the operator listed (registry.allowedRemoteOrigins). A server whose host is inside the cluster gets a private
	// endpoint only when its origin is one of them.
	AllowedOrigins []string
}

// Reconciler renders one tool gateway for each served team profile version (ADR 0033 Amendment 7). It is driven by two kinds of event, both of which name
// a profile item and nothing more: the status controller says the result of a profile changed, and the cache of the controller's own gateways says one
// changed. One pass per profile item reads the decision logic, compares what it wants with the gateways it has, and changes the difference.
type Reconciler struct {
	cfg     Config
	allowed map[string]bool

	mu       sync.Mutex
	gws      map[string]*ownGW                     // the controller's own gateways by name
	byProf   map[registryctl.Key]map[string]*ownGW // the same, by profile item, then by version string
	perNS    map[string]int
	waiting  map[registryctl.Key]struct{} // profile items that wait for a free place under a cap
	kids     map[string]*ownKid           // the controller's own children (by kind plural and name), so that a missing one is seen without a request
	kindOK   []bool                       // for each kind, whether its first list was read and its watch is running
	settled  map[registryctl.Key]bool     // profiles that had a full pass in this process: their served version is a fact, not a hint from the stored status
	collided map[string]time.Time         // gateway name -> when a create found the name taken (bounded at 1000)
	warned   map[string]bool              // what was already logged once (a name that is not ours, a collision); bounded

	q      *queue
	syncCh chan struct{}
	once   sync.Once
}

// ownGW is the cache entry of one gateway: who it is for and the object as last seen. obj is what the gateway reports its state from.
type ownGW struct {
	name string
	id   Identity
	uid  string
	obj  kube.Object
}

// ownKid is the cache entry of one child object: the gateway its label names, and the profile version its annotations name.
type ownKid struct {
	gateway string
	id      Identity
}

func profKey(id Identity) registryctl.Key {
	return registryctl.Key{NS: id.Namespace, Kind: api.ToolProfileKind, Name: id.Profile}
}

// New builds the reconciler and registers it with the status controller, so it must be called before that controller runs.
func New(cfg Config) *Reconciler {
	if cfg.Backoff <= 0 {
		cfg.Backoff = 10 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	r := &Reconciler{cfg: cfg, allowed: map[string]bool{}, gws: map[string]*ownGW{}, byProf: map[registryctl.Key]map[string]*ownGW{}, perNS: map[string]int{}, waiting: map[registryctl.Key]struct{}{},
		kids: map[string]*ownKid{}, kindOK: make([]bool, cfg.Kube.Kinds()), warned: map[string]bool{}, collided: map[string]time.Time{}, settled: map[registryctl.Key]bool{}, q: newQueue(), syncCh: make(chan struct{})}
	for _, o := range cfg.AllowedOrigins {
		if n, ok := registry.NormalOrigin(o); ok {
			r.allowed[n] = true
		}
	}
	cfg.Reg.OnChange(func(k registryctl.Key) { r.q.add(k) })
	return r
}

// Ready says whether the first list of every kind of the controller's own objects has been read.
func (r *Reconciler) Ready() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.allSynced()
}

// allSynced says whether every kind is in sync. Callers hold r.mu.
func (r *Reconciler) allSynced() bool {
	for _, ok := range r.kindOK {
		if !ok {
			return false
		}
	}
	return len(r.kindOK) > 0
}

// Run keeps the cache of the controller's own gateways and handles the queue until ctx is done.
func (r *Reconciler) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for kind := 0; kind < r.cfg.Kube.Kinds(); kind++ {
		wg.Add(1)
		go func() { defer wg.Done(); r.reflect(ctx, kind) }()
	}
	defer r.q.stopTimers()
	select {
	case <-ctx.Done():
		wg.Wait()
		return ctx.Err()
	case <-r.syncCh:
	}
	for {
		k, ok := r.q.pop(ctx)
		if !ok {
			wg.Wait()
			return ctx.Err()
		}
		r.handle(ctx, k)
	}
}

// ---- the cache of the controller's own gateways ----

func (r *Reconciler) sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

func (r *Reconciler) reflect(ctx context.Context, kind int) {
	for ctx.Err() == nil {
		items, rv, err := r.cfg.Kube.List(ctx, kind)
		if err != nil {
			if ctx.Err() == nil {
				r.cfg.Log.Warn("the list of the registry's tool gateway objects failed: nothing is rendered or removed until it works", "outcome", "list_failed", "kind", kind, "err", err)
				r.setSynced(kind, false)
				r.sleep(ctx, r.cfg.Backoff)
			}
			continue
		}
		r.replace(kind, items)
		for ctx.Err() == nil {
			st, err := r.cfg.Kube.Watch(ctx, kind, rv)
			if err != nil {
				if ctx.Err() == nil {
					r.cfg.Log.Warn("the watch of the registry's tool gateway objects failed", "outcome", "watch_failed", "kind", kind, "err", err)
					r.setSynced(kind, false)
					r.sleep(ctx, r.cfg.Backoff)
				}
				break
			}
			end := r.follow(ctx, kind, st, &rv)
			st.Close()
			if ctx.Err() != nil {
				return
			}
			if !errors.Is(end, io.EOF) {
				r.setSynced(kind, false)
				r.sleep(ctx, r.cfg.Backoff)
				break
			}
			r.sleep(ctx, time.Second)
		}
	}
}

func (r *Reconciler) follow(ctx context.Context, kind int, st *kube.Stream, rv *string) error {
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			st.Close()
		case <-done:
		}
	}()
	for {
		e, err := st.Next()
		if err != nil {
			return err
		}
		if v := e.ResourceVersion(); v != "" {
			*rv = v
		}
		switch e.Type {
		case "ADDED", "MODIFIED":
			r.upsert(kind, e.Object)
		case "DELETED":
			r.remove(kind, e.Object)
		}
	}
}

func (r *Reconciler) setSynced(kind int, v bool) {
	r.mu.Lock()
	r.kindOK[kind] = v
	r.mu.Unlock()
}

// replace sets the cache of one kind to a full list, and queues every profile item that an object of the list or of the old cache names: this is the sweep
// that removes what no longer has a reason (a namespace that is not served any more, a version that was retired while the controller was down) and that
// writes what is missing (a child that was deleted while the controller was down).
func (r *Reconciler) replace(kind int, items []kube.Object) {
	seen := map[string]bool{}
	for _, o := range items {
		seen[kube.Meta(o).String("name")] = true
		r.upsert(kind, o)
	}
	var gone []string
	r.mu.Lock()
	if kind == 0 {
		for n := range r.gws {
			if !seen[n] {
				gone = append(gone, n)
			}
		}
	} else {
		plural := r.plural(kind)
		for key := range r.kids {
			if n, ok := strings.CutPrefix(key, plural+"/"); ok && !seen[n] {
				gone = append(gone, n)
			}
		}
	}
	r.mu.Unlock()
	for _, n := range gone {
		r.remove(kind, kube.Object{"metadata": map[string]any{"name": n}})
	}
	r.mu.Lock()
	r.kindOK[kind] = true
	all := r.allSynced()
	r.mu.Unlock()
	if all {
		r.once.Do(func() { close(r.syncCh) })
	}
}

// plural is the plural name of a kind, as the adapter lists it.
func (r *Reconciler) plural(kind int) string { return r.cfg.Tools.GatewayResources()[kind].Plural }

// warnOnce logs a line the first time it is given the key, and never again (the table is bounded: past the bound a line is logged every time, which is
// better than a table that grows with what other people put in the namespace).
func (r *Reconciler) warnOnce(key string, f func()) {
	r.mu.Lock()
	seen := r.warned[key]
	if !seen && len(r.warned) < 1000 {
		r.warned[key] = true
	}
	r.mu.Unlock()
	if !seen {
		f()
	}
}

func (r *Reconciler) clearWarn(key string) {
	r.mu.Lock()
	delete(r.warned, key)
	r.mu.Unlock()
}

// upsert takes one object of the list or the watch of a kind into the cache. An object that is not exactly one the controller made (the labels, the
// identity annotations, and a name that is the derived name of that identity) is not taken: it is never adopted, never written over and never deleted.
func (r *Reconciler) upsert(kind int, o kube.Object) {
	name := kube.Meta(o).String("name")
	if kind != 0 {
		r.upsertKid(kind, name, o)
		return
	}
	id, ok := r.cfg.Tools.GatewayIdentity(o)
	if !ok {
		r.mu.Lock()
		old := r.gws[name]
		r.mu.Unlock()
		if old != nil {
			r.drop(name) // it was ours and is not any more (its labels or annotations were changed by hand): it is no longer in the cache
		}
		r.warnOnce("foreign/"+name, func() {
			r.cfg.Log.Info("a gateway object in the tools namespace is not one the controller made: it is left alone", "outcome", "object_ignored", "object", name)
		})
		return
	}
	g := &ownGW{name: name, id: id, uid: kube.Meta(o).String("uid"), obj: o}
	r.mu.Lock()
	if old := r.gws[name]; old != nil && !sameVersion(old.id, id) {
		r.mu.Unlock()
		r.warnOnce("twice/"+name, func() {
			r.cfg.Log.Warn("two profile versions name one gateway: the first is kept", "outcome", "gateway_name_collision", "gateway", name)
		})
		return
	}
	r.set(g)
	r.mu.Unlock()
	r.q.add(profKey(id))
}

func sameVersion(a, b Identity) bool {
	return a.Namespace == b.Namespace && a.Profile == b.Profile && a.Version == b.Version
}

func (r *Reconciler) upsertKid(kind int, name string, o kube.Object) {
	id, gw, ok := r.cfg.Tools.OwnedIdentity(o)
	if !ok {
		r.warnOnce("foreign/"+r.plural(kind)+"/"+name, func() {
			r.cfg.Log.Info("an object in the tools namespace is not one the controller made: it is left alone", "outcome", "object_ignored", "kind", r.plural(kind), "object", name)
		})
		return
	}
	r.mu.Lock()
	r.kids[r.plural(kind)+"/"+name] = &ownKid{gateway: gw, id: id}
	r.mu.Unlock()
	r.q.add(profKey(id))
}

// remove takes a deleted object out of the cache and asks for a pass over its profile item, which writes a child that is missing again.
func (r *Reconciler) remove(kind int, o kube.Object) {
	name := kube.Meta(o).String("name")
	if kind == 0 {
		r.drop(name)
		return
	}
	key := r.plural(kind) + "/" + name
	r.mu.Lock()
	old := r.kids[key]
	delete(r.kids, key)
	r.mu.Unlock()
	if old != nil {
		r.q.add(profKey(old.id))
	}
}

func (r *Reconciler) drop(name string) {
	r.mu.Lock()
	old := r.gws[name]
	r.unset(name)
	r.mu.Unlock()
	if old != nil {
		r.q.add(profKey(old.id))
		r.releasePlaces(old.id.Namespace)
	}
}

// releasePlaces is called when a gateway is gone: a profile item that waits for a place under a cap is asked again. At most maxRelease items are asked, the
// ones of the namespace first, so that one removal costs a bounded number of passes. An item that is still capped puts itself back on the list.
const maxRelease = 20

func (r *Reconciler) releasePlaces(ns string) {
	r.mu.Lock()
	var keys []registryctl.Key
	for k := range r.waiting {
		if k.NS == ns && len(keys) < maxRelease {
			keys = append(keys, k)
		}
	}
	for k := range r.waiting {
		if k.NS != ns && len(keys) < maxRelease {
			keys = append(keys, k)
		}
	}
	r.mu.Unlock()
	for _, k := range keys {
		r.q.add(k)
	}
}

// set and unset keep the three indexes together. Callers hold r.mu.
func (r *Reconciler) set(g *ownGW) {
	r.unset(g.name)
	r.gws[g.name] = g
	k := profKey(g.id)
	if r.byProf[k] == nil {
		r.byProf[k] = map[string]*ownGW{}
	}
	r.byProf[k][g.id.Version] = g
	r.perNS[g.id.Namespace]++
}

func (r *Reconciler) unset(name string) {
	old := r.gws[name]
	if old == nil {
		return
	}
	delete(r.gws, name)
	k := profKey(old.id)
	if cur := r.byProf[k][old.id.Version]; cur == old {
		delete(r.byProf[k], old.id.Version)
		if len(r.byProf[k]) == 0 {
			delete(r.byProf, k)
		}
	}
	if r.perNS[old.id.Namespace]--; r.perNS[old.id.Namespace] <= 0 {
		delete(r.perNS, old.id.Namespace)
	}
}

// ---- one pass ----

func (r *Reconciler) handle(ctx context.Context, k registryctl.Key) {
	r.mu.Lock()
	synced := r.allSynced()
	r.mu.Unlock()
	if !synced {
		r.q.addAfter(k, r.cfg.Backoff) // the list of our own objects is not in sync: what exists is not known, so nothing is created or removed
		return
	}
	if err := r.reconcile(ctx, k); err != nil {
		if ctx.Err() == nil {
			r.cfg.Log.Warn("a pass over a tool profile failed: it is tried again", "outcome", "pass_failed", "namespace", k.NS, "profile", k.Name, "err", err)
			r.q.addAfter(k, r.cfg.Backoff)
		}
	}
}

// deleteByName deletes a gateway the cache knows as the controller's own. An object that is not in the cache is not the controller's (it has no labels, or no
// identity, or a name that does not follow from it), and is never deleted.
func (r *Reconciler) deleteByName(ctx context.Context, name string) error {
	r.mu.Lock()
	known := r.gws[name] != nil
	r.mu.Unlock()
	if !known {
		r.warnOnce("nodelete/"+name, func() {
			r.cfg.Log.Warn("a delete of an object that is not one of the controller's own gateways was refused", "outcome", "delete_refused", "object", name)
		})
		return nil
	}
	err := r.cfg.Kube.DeleteGateway(ctx, name)
	if err != nil && !kube.IsNotFound(err) {
		return err
	}
	r.mu.Lock()
	old := r.gws[name]
	r.unset(name)
	r.mu.Unlock()
	if old != nil {
		r.releasePlaces(old.id.Namespace)
	}
	return nil
}

func (r *Reconciler) haveOf(k registryctl.Key) map[string]*ownGW {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]*ownGW, len(r.byProf[k]))
	for v, g := range r.byProf[k] {
		out[v] = g
	}
	return out
}

// unrenderable is a version that is wanted and cannot have a gateway in this release, with the sentence that says why.
type unrenderable string

// wantedVersions picks the versions of an item that get a gateway, from the decision logic: the newest that could be served if nothing held it back, and the
// one it serves now. Versions that cannot be rendered in this release are skipped and held (their sentence is returned).
func (r *Reconciler) wantedVersions(k registryctl.Key, res *registry.ItemResult, have map[string]*ownGW) (want []*registry.VersionResult, skipped map[string]unrenderable, err error) {
	ns := k.NS
	skipped = map[string]unrenderable{}
	var target *registry.VersionResult
	for i := range res.Versions {
		v := &res.Versions[i]
		if !v.CouldServe() || strings.HasPrefix(v.Version, "chart-") {
			continue
		}
		raw, pres := r.cfg.Reg.Version(ns, api.ToolProfileVersionKind, v.Name)
		if pres != registryctl.Present {
			return nil, nil, fmt.Errorf("the profile version %s is not in the cache", v.Name)
		}
		var ps api.ToolProfileVersionSpec
		if json.Unmarshal(raw, &ps) != nil {
			skipped[v.Name] = "the spec of the version cannot be read"
			continue
		}
		if ps.CodeMode {
			skipped[v.Name] = "the version has codeMode on, which a registry tool gateway does not support yet (ADR 0033 Amendment 7): it is not rendered"
			continue
		}
		target = v
		break
	}
	if target != nil {
		want = append(want, target)
	}
	if res.ServedObject != "" && (target == nil || target.Name != res.ServedObject) {
		// The version that is served now keeps its gateway, and gets it made again when it is gone, once this process has made a full pass over the profile: from
		// then on the served version is a fact the status controller evaluated. Before that pass it can be a stale hint from the stored status (after a restart),
		// and a gateway of a version that was retired or replaced is never made again on that word: it is wanted only when it exists.
		if v := res.Version(res.ServedObject); v != nil && !strings.HasPrefix(v.Version, "chart-") && (have[v.Version] != nil || r.isSettled(k)) {
			want = append(want, v)
		}
	}
	return want, skipped, nil
}

func (r *Reconciler) isSettled(k registryctl.Key) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.settled[k]
}

func (r *Reconciler) reconcile(ctx context.Context, k registryctl.Key) error {
	r.mu.Lock()
	delete(r.waiting, k)
	r.mu.Unlock()
	have := r.haveOf(k)
	var (
		res     *registry.ItemResult
		want    []*registry.VersionResult
		skipped map[string]unrenderable
	)
	if r.cfg.Reg.Served(k.NS) {
		var pres registryctl.Presence
		res, pres = r.cfg.Reg.Profile(k.NS, k.Name)
		if pres == registryctl.NotLoaded {
			// nothing is known yet: nothing is created and nothing is removed. The caches load, and the status controller calls again when the result changes,
			// which it may not do if it is the same, so this asks once more itself
			r.q.addAfter(k, r.cfg.Backoff)
			return nil
		}
		var err error
		if want, skipped, err = r.wantedVersions(k, res, have); err != nil {
			return err
		}
	}
	wantSet := map[string]bool{}
	for _, v := range want {
		wantSet[v.Version] = true
	}

	// 1. what nobody asks for is removed at once: a retired, blocked, lapsed or gone version, a namespace that is not served. The set of wanted versions is
	// computed from the decision logic at every pass, never from what exists, so a gateway that is gone is not made again unless it is wanted.
	for ver, g := range have {
		if wantSet[ver] {
			continue
		}
		if err := r.deleteByName(ctx, g.name); err != nil {
			return err
		}
		delete(have, ver)
		r.cfg.Log.Info("a tool gateway was removed", "outcome", "gateway_removed", "namespace", k.NS, "profile", k.Name, "version", ver, "gateway", g.name)
	}
	if len(want) == 0 && len(skipped) == 0 {
		r.cfg.Reg.SetHeld(k, nil)
		r.cfg.Reg.SetGatewayFacts(k, registryctl.GatewayFacts{})
		r.mu.Lock()
		delete(r.settled, k)
		r.mu.Unlock()
		return nil
	}

	// 2. what is asked for is made, or written again when its render changed
	held := registry.Held{}
	facts := registryctl.GatewayFacts{Versions: map[string]registryctl.VersionGateway{}, Reach: map[registry.ServerKey]string{}}
	type built struct {
		v    *registry.VersionResult
		out  Rendered
		keys []registry.ServerKey
	}
	var live []built
	for name, why := range skipped {
		held[registry.VersionKey{Kind: api.ToolProfileVersionKind, Name: name}] = string(why)
		facts.Versions[name] = registryctl.VersionGateway{NotRendered: string(why)}
	}
	for _, v := range want {
		gw, keys, why, err := r.build(k, v)
		if err != nil {
			return err
		}
		vk := registry.VersionKey{Kind: api.ToolProfileVersionKind, Name: v.Name}
		if why != "" {
			held[vk] = why
			facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: why}
			continue
		}
		out, err := r.cfg.Tools.GatewayObjects(gw, "")
		if err != nil {
			held[vk] = "the tool gateway cannot be rendered: " + err.Error()
			facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: held[vk]}
			r.cfg.Log.Warn("a tool gateway cannot be rendered", "outcome", "render_failed", "namespace", k.NS, "profile", k.Name, "version", v.Version, "err", err)
			continue
		}
		if msg := r.foreign(gw, out); msg != "" {
			// the name (or the name of a child) is in use by another profile version: nothing is written, nothing of the other is touched
			held[vk] = msg
			facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: msg}
			r.warnOnce("collision/"+gw.Name+"/"+k.NS+"/"+k.Name, func() {
				r.cfg.Log.Warn("a tool gateway is not rendered: its name is in use by another profile version", "outcome", "gateway_name_collision", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
			})
			continue
		}
		cur := have[v.Version]
		r.mu.Lock()
		at, wasTaken := r.collided[gw.Name]
		r.mu.Unlock()
		if wasTaken && time.Since(at) < r.cfg.Backoff {
			// a name was found taken a moment ago: nothing is written again before the backoff, or our own writes would start the pass again and again
			msg := collision(gw)
			held[vk] = msg
			facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: msg}
			r.q.addAfter(k, r.cfg.Backoff)
			continue
		}
		taken := func(err error) bool {
			if !errors.Is(err, errNameTaken) {
				return false
			}
			r.mu.Lock()
			if len(r.collided) >= 1000 {
				r.collided = map[string]time.Time{}
			}
			r.collided[gw.Name] = time.Now()
			r.mu.Unlock()
			r.q.addAfter(k, r.cfg.Backoff)
			msg := collision(gw)
			held[vk] = msg
			facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: msg}
			r.warnOnce("collision/"+gw.Name+"/"+k.NS+"/"+k.Name, func() {
				r.cfg.Log.Warn("a tool gateway is not rendered: a name is in use by an object that the controller did not make", "outcome", "gateway_name_collision", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
			})
			return true
		}
		switch {
		case cur == nil:
			if msg := r.capped(k.NS, v.Version); msg != "" {
				held[vk] = msg
				r.mu.Lock()
				r.waiting[k] = struct{}{}
				r.mu.Unlock()
				facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: msg}
				r.cfg.Log.Info("a tool gateway is not rendered: a cap holds it back", "outcome", "gateway_capped", "namespace", k.NS, "profile", k.Name, "version", v.Version)
				continue
			}
			if err := r.create(ctx, gw, out); err != nil {
				if taken(err) {
					continue
				}
				return err
			}
			r.cfg.Log.Info("a tool gateway was rendered", "outcome", "gateway_rendered", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
		case cur.id.Fingerprint != out.Fingerprint || cur.id.Hash != gw.Hash:
			if err := r.update(ctx, gw, out, cur); err != nil {
				if taken(err) {
					continue
				}
				return err
			}
			r.cfg.Log.Info("a tool gateway was written again: its render changed or it was not complete", "outcome", "gateway_updated", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
		default:
			if missing := r.missing(out); len(missing) > 0 {
				if err := r.writeMissing(ctx, gw, out, cur, missing); err != nil {
					if taken(err) {
						continue
					}
					return err
				}
				r.cfg.Log.Info("a tool gateway object that was missing was written again", "outcome", "gateway_repaired", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name, "objects", len(missing))
			}
		}
		r.mu.Lock()
		delete(r.collided, gw.Name)
		r.mu.Unlock()
		live = append(live, built{v, out, keys})
	}

	// 3. what the gateways report. A version that is wanted and whose gateway is not ready is held while another version of the profile can be served and
	// its gateway is ready: servedVersion moves only after the new gateway works.
	states := map[string]State{}
	for _, b := range live {
		r.mu.Lock()
		g := r.byProf[k][b.v.Version]
		var obj kube.Object
		if g != nil {
			obj = g.obj
		}
		r.mu.Unlock()
		st := r.cfg.Tools.GatewayState(obj, b.out.Entries)
		states[b.v.Name] = st
		facts.Versions[b.v.Name] = registryctl.VersionGateway{Name: gatewayNameOf(b.v.Name, have, r, k, b.v.Version), Tools: b.out.Tools, Ready: st.Ready, Message: st.Message}
		for i, e := range b.out.Entries {
			if i < len(b.keys) {
				facts.Reach[b.keys[i]] = worse(facts.Reach[b.keys[i]], st.Backends[e])
			}
		}
	}
	if len(want) > 0 && res.ServedObject != "" && res.ServedObject != want[0].Name {
		target, served := want[0], res.ServedObject
		ts, okT := states[target.Name]
		ss, okS := states[served]
		if okT && okS && ts.Ready != "True" && ss.Ready == "True" {
			held[registry.VersionKey{Kind: api.ToolProfileVersionKind, Name: target.Name}] = "the tool gateway of version " + target.Version + " is not ready yet: the profile serves version " + res.Version(served).Version + " until it is"
		}
	}
	r.cfg.Reg.SetHeld(k, held)
	r.cfg.Reg.SetGatewayFacts(k, facts)
	r.mu.Lock()
	r.settled[k] = true
	r.mu.Unlock()
	return nil
}

func worse(cur, next string) string {
	switch {
	case next == "" || cur == "false":
		return cur
	case next == "false" || cur == "":
		return next
	case cur == "unknown" || next == "unknown":
		return "unknown"
	}
	return cur
}

func gatewayNameOf(_ string, _ map[string]*ownGW, r *Reconciler, k registryctl.Key, version string) string {
	return r.cfg.Tools.GatewayName(k.NS, k.Name, version)
}

// capped says, as a sentence, which cap stops a new gateway in ns, or "" when none does.
func (r *Reconciler) capped(ns, version string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cfg.Caps.PerNamespace > 0 && r.perNS[ns] >= r.cfg.Caps.PerNamespace {
		return fmt.Sprintf("the version %s is not rendered: the cap of %d tool gateways for the namespace %s is reached (controlPlane.registry.maxGatewaysPerNamespace)", version, r.cfg.Caps.PerNamespace, ns)
	}
	if r.cfg.Caps.Total > 0 && len(r.gws) >= r.cfg.Caps.Total {
		return fmt.Sprintf("the version %s is not rendered: the cap of %d tool gateways in the cluster is reached (controlPlane.registry.maxGateways)", version, r.cfg.Caps.Total)
	}
	return ""
}

// build reads the profile version and the server versions it pins from the cache and makes the input of the adapter. why is not empty when the version
// cannot have a gateway in this release. An error means the caches do not have something yet: try again.
func (r *Reconciler) build(k registryctl.Key, v *registry.VersionResult) (Gateway, []registry.ServerKey, string, error) {
	raw, pres := r.cfg.Reg.Version(k.NS, api.ToolProfileVersionKind, v.Name)
	if pres != registryctl.Present {
		return Gateway{}, nil, "", fmt.Errorf("the profile version %s is not in the cache", v.Name)
	}
	var ps api.ToolProfileVersionSpec
	if err := json.Unmarshal(raw, &ps); err != nil {
		return Gateway{}, nil, "the spec of the version cannot be read", nil
	}
	name := r.cfg.Tools.GatewayName(k.NS, k.Name, v.Version)
	g := Gateway{Namespace: k.NS, Profile: k.Name, Version: v.Version, Hash: v.Hash, Name: name, Audience: name}
	idx := map[string]int{}
	var keys []registry.ServerKey
	for _, p := range ps.Servers {
		ref := p.ToolServerVersion
		sk := registry.ServerKey{Namespace: ref.Namespace, Name: ref.Name}
		if i, dup := idx[ref.Namespace+"/"+ref.Name]; dup {
			for _, t := range p.Tools {
				if !contains(g.Servers[i].Tools, t) {
					g.Servers[i].Tools = append(g.Servers[i].Tools, t)
				}
			}
			continue
		}
		sraw, pres := r.cfg.Reg.Version(ref.Namespace, api.ToolServerVersionKind, ref.Name)
		if pres != registryctl.Present {
			return Gateway{}, nil, "", fmt.Errorf("the server version %s/%s is not in the cache", ref.Namespace, ref.Name)
		}
		var ss api.ToolServerVersionSpec
		if err := json.Unmarshal(sraw, &ss); err != nil {
			return Gateway{}, nil, "the spec of a server version cannot be read", nil
		}
		if ss.Source.Remote == nil {
			return Gateway{}, nil, "a server version that comes from an image has no tool gateway from the registry yet (ADR 0033 Amendment 7)", nil
		}
		rm := ss.Source.Remote
		origin, ok := registry.NormalOrigin(rm.URL)
		if !ok {
			return Gateway{}, nil, "the URL of a server version has no normal form", nil
		}
		gs := GatewayServer{Namespace: ref.Namespace, Item: ss.ToolServer, Object: ref.Name, Hash: ref.Hash, URL: rm.URL, Transport: rm.Transport,
			AllowPrivate: registry.InsideCluster(origin) && r.allowed[origin], Tools: append([]string(nil), p.Tools...)}
		if rm.Credential != nil {
			sec, ok := registry.CredentialSecretName(ref.Namespace, ss.ToolServer, rm.URL)
			if !ok {
				return Gateway{}, nil, "the URL of a server version has no normal form", nil
			}
			gs.Credential = &GatewayCredential{Header: rm.Credential.Header, Key: rm.Credential.Key, SecretName: sec}
		}
		idx[ref.Namespace+"/"+ref.Name] = len(g.Servers)
		g.Servers = append(g.Servers, gs)
		keys = append(keys, sk)
	}
	return g, keys, "", nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func kidKey(m kube.Manifest) string {
	return m.Resource.Plural + "/" + kube.Meta(m.Object).String("name")
}

// errNameTaken says that an object at a name of the gateway does not carry the identity of this profile version: the name is read before every first write,
// and a write that the API server refuses for the same reason (the name was taken after the read) gives the same error.
var errNameTaken = errors.New("a name of the gateway is in use by an object that the controller did not make")

// collision is the sentence of a profile version that cannot be rendered because a name is in use. It does not name the other owner.
func collision(g Gateway) string {
	return "NameCollision: the name " + g.Name + " of the tool gateway of version " + g.Version + " is already in use by another profile version or by an object that the controller did not make. Nothing was written over it and nothing of it was changed (ADR 0033 Amendment 7)"
}

// foreign says, as a sentence, that an object of the render already exists under the same name and was made for another profile version, or "" when none was.
// It reads the cache only. The sentence does not name the other version: the status of one team must not tell another who holds a name.
func (r *Reconciler) foreign(g Gateway, out Rendered) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	taken := false
	if o := r.gws[g.Name]; o != nil && (o.id.Namespace != g.Namespace || o.id.Profile != g.Profile || o.id.Version != g.Version) {
		taken = true
	}
	for _, c := range out.Children {
		if kid := r.kids[kidKey(c)]; kid != nil && (kid.gateway != g.Name || kid.id.Namespace != g.Namespace || kid.id.Profile != g.Profile || kid.id.Version != g.Version) {
			taken = true
		}
	}
	if !taken {
		return ""
	}
	return collision(g)
}

// missing lists the children of a render that the cache does not have.
func (r *Reconciler) missing(out Rendered) []kube.Manifest {
	r.mu.Lock()
	defer r.mu.Unlock()
	var m []kube.Manifest
	for _, c := range out.Children {
		if r.kids[kidKey(c)] == nil {
			m = append(m, c)
		}
	}
	return m
}

// attempt is what one write of a profile version did: which names the preflight found free (so that the objects written there are new), and which objects
// this attempt made, with the uid the API server gave each. Only those are deleted when a write is refused half way.
type attempt struct {
	free map[string]bool
	made []made
}

type made struct {
	m   kube.Manifest
	uid string
}

// preflight reads, from the API server, what is at the name of each manifest that the label-selected cache does not know as the controller's. Nothing is written
// before all of them are known to be free or the controller's own for this profile version (ADR 0033 Amendment 7, point 10). errNameTaken says that a name
// holds an object that does not carry the full identity of this version. A read that fails is returned as it is: nothing was written, and the pass tries again.
func (r *Reconciler) preflight(ctx context.Context, g Gateway, need []kube.Manifest) (*attempt, error) {
	at := &attempt{free: map[string]bool{}}
	for _, m := range need {
		k := kidKey(m)
		r.mu.Lock()
		var known bool
		if m.Resource.Plural == r.plural(0) {
			known = r.gws[g.Name] != nil
		} else {
			known = r.kids[k] != nil
		}
		r.mu.Unlock()
		if known {
			continue
		}
		o, err := r.cfg.Kube.Lookup(ctx, m)
		if err != nil {
			return nil, err
		}
		if o == nil {
			at.free[k] = true
			continue
		}
		id, gw, ok := r.cfg.Tools.OwnedIdentity(o)
		if !ok || gw != g.Name || id.Namespace != g.Namespace || id.Profile != g.Profile || id.Version != g.Version {
			return nil, errNameTaken
		}
	}
	return at, nil
}

// refused says that the API server refused a write because of what is at the name (a conflict) or because an admission guard refused it: an apply over an
// object that the controller did not make is an update that changes its identity, which the guard refuses.
func refused(err error) bool {
	var e *kube.Error
	return errors.As(err, &e) && (e.Code == 409 || e.Code == 403 || e.Code == 422)
}

// write applies one manifest. A refusal is errNameTaken. An object written at a name that the preflight found free is recorded as made by this attempt.
func (r *Reconciler) write(ctx context.Context, at *attempt, m kube.Manifest) (kube.Object, error) {
	o, err := r.cfg.Kube.Apply(ctx, m)
	if err != nil {
		if refused(err) {
			return nil, fmt.Errorf("%w (%d)", errNameTaken, code(err))
		}
		return nil, err
	}
	if at != nil && at.free[kidKey(m)] {
		at.made = append(at.made, made{m: m, uid: kube.Meta(o).String("uid")})
	}
	return o, nil
}

func code(err error) int {
	var e *kube.Error
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// rollback deletes what this attempt made, newest first, each by its uid: an object that somebody else made at the name in the meantime has another uid and is
// left as it is. Nothing of the controller's stays that refers to an object it did not make.
func (r *Reconciler) rollback(ctx context.Context, g Gateway, at *attempt) {
	if at == nil {
		return
	}
	for i := len(at.made) - 1; i >= 0; i-- {
		x := at.made[i]
		if x.uid == "" {
			continue
		}
		err := r.cfg.Kube.DeleteIfUID(ctx, x.m, x.uid)
		if err != nil && !kube.IsNotFound(err) {
			r.cfg.Log.Warn("an object of a tool gateway that was refused could not be removed: it is tried once and not again", "outcome", "rollback_failed", "namespace", g.Namespace, "profile", g.Profile, "version", g.Version, "kind", x.m.Resource.Plural, "err", err)
			continue
		}
		r.mu.Lock()
		if x.m.Resource.Plural == r.plural(0) {
			r.unset(g.Name)
		} else {
			delete(r.kids, kidKey(x.m))
		}
		r.mu.Unlock()
	}
	at.made = nil
}

// create makes a gateway that the controller does not have: all seven names are read first, then the gateway is applied (without its seal), the other six are
// applied with the gateway as their owner, and the seal is written last. A gateway without the seal is written again by the next pass. A write that the API
// server refuses (the name was taken after the read) removes what this attempt made and reports errNameTaken.
func (r *Reconciler) create(ctx context.Context, g Gateway, out Rendered) error {
	need := append([]kube.Manifest{out.Draft}, out.Children...)
	at, err := r.preflight(ctx, g, need)
	if err != nil {
		return err
	}
	o, err := r.write(ctx, at, out.Draft)
	if err != nil {
		r.rollback(ctx, g, at)
		return err
	}
	uid := kube.Meta(o).String("uid")
	if uid == "" {
		if o, err = r.cfg.Kube.GetGateway(ctx, g.Name); err != nil {
			r.rollback(ctx, g, at)
			return err
		}
		uid = kube.Meta(o).String("uid")
	}
	// the cache learns of it at once, so that the count of a cap and a second pass see it before the watch does
	r.mu.Lock()
	r.set(&ownGW{name: g.Name, id: identityOf(g, Rendered{}), obj: out.Draft.Object, uid: uid})
	r.mu.Unlock()
	return r.finish(ctx, g, out, uid, at)
}

// update writes the children first and the gateway (with its seal) last, so that a failure half way leaves the old seal, and the next pass does it again. A
// child that the cache does not have is read by name first, like a new one.
func (r *Reconciler) update(ctx context.Context, g Gateway, out Rendered, cur *ownGW) error {
	uid := cur.uid
	if uid == "" {
		o, err := r.cfg.Kube.GetGateway(ctx, g.Name)
		if err != nil {
			return err
		}
		uid = kube.Meta(o).String("uid")
	}
	at, err := r.preflight(ctx, g, out.Children)
	if err != nil {
		return err
	}
	return r.finish(ctx, g, out, uid, at)
}

// writeMissing writes the children that the cache does not have, and leaves the gateway as it is. Each name is read before it is written again: the child was
// deleted, and what is there now may be somebody else's.
func (r *Reconciler) writeMissing(ctx context.Context, g Gateway, out Rendered, cur *ownGW, missing []kube.Manifest) error {
	if cur.uid == "" {
		return errors.New("the tool gateway has no uid yet")
	}
	owned, err := r.cfg.Tools.GatewayObjects(g, cur.uid)
	if err != nil {
		return err
	}
	want := map[string]bool{}
	for _, m := range missing {
		want[kidKey(m)] = true
	}
	var some []kube.Manifest
	for _, c := range owned.Children {
		if want[kidKey(c)] {
			some = append(some, c)
		}
	}
	at, err := r.preflight(ctx, g, some)
	if err != nil {
		return err
	}
	if err := r.writeChildren(ctx, g, some, at); err != nil {
		if errors.Is(err, errNameTaken) {
			r.rollback(ctx, g, at)
		}
		return err
	}
	return nil
}

// finish writes the children of a render (with the owner uid) and then the seal.
func (r *Reconciler) finish(ctx context.Context, g Gateway, out Rendered, uid string, at *attempt) error {
	if uid == "" {
		r.rollback(ctx, g, at)
		return errors.New("the tool gateway has no uid yet")
	}
	owned, err := r.cfg.Tools.GatewayObjects(g, uid)
	if err != nil {
		r.rollback(ctx, g, at)
		return err
	}
	if err := r.writeChildren(ctx, g, owned.Children, at); err != nil {
		if errors.Is(err, errNameTaken) {
			r.rollback(ctx, g, at)
		}
		return err // no seal: the gateway is not complete, and the next pass writes it again
	}
	if _, err := r.write(ctx, nil, out.Primary); err != nil {
		if errors.Is(err, errNameTaken) {
			r.rollback(ctx, g, at)
		}
		return err
	}
	r.mu.Lock()
	if c := r.gws[g.Name]; c != nil {
		c.id.Fingerprint = out.Fingerprint
		c.uid = uid
	}
	r.mu.Unlock()
	return nil
}

// writeChildren applies every child it is given and goes on after one that fails, so that one bad write does not hold back the others. A refusal stops it at
// once (errNameTaken): nothing more is written that could refer to the object at that name. It returns the first error. A child that was written is in the
// cache at once, and is not written again by the pass that follows.
func (r *Reconciler) writeChildren(ctx context.Context, g Gateway, children []kube.Manifest, at *attempt) error {
	var first error
	for _, m := range children {
		if _, err := r.write(ctx, at, m); err != nil {
			if errors.Is(err, errNameTaken) {
				return err
			}
			if first == nil {
				first = err
			}
			continue
		}
		r.mu.Lock()
		r.kids[kidKey(m)] = &ownKid{gateway: g.Name, id: Identity{Namespace: g.Namespace, Profile: g.Profile, Version: g.Version}}
		r.mu.Unlock()
	}
	return first
}

func identityOf(g Gateway, out Rendered) Identity {
	return Identity{Namespace: g.Namespace, Profile: g.Profile, Version: g.Version, Hash: g.Hash, Fingerprint: out.Fingerprint}
}

// Enqueue asks for one pass over a profile item. The events ask for passes by themselves; this is for a caller that has a reason of its own (and for tests).
func (r *Reconciler) Enqueue(namespace, profile string) {
	r.q.add(registryctl.Key{NS: namespace, Kind: api.ToolProfileKind, Name: profile})
}
