package registrygw

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// Registry is what the reconciler reads from the status controller of the registry (registryctl.Controller) and gives back to it.
type Registry interface {
	Served(ns string) bool
	// ProfileServed is the result for a profile item, and a mark: stored is true when the served version of the result rests on the version that the stored
	// status names in a process that has not seen its gateway report ready. A stored served version keeps the gateway it has and never causes one to be made.
	ProfileServed(ns, name string) (res *registry.ItemResult, pres registryctl.Presence, stored bool)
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
	Backoff time.Duration // the first wait after a failed pass, a refused render or a taken name, and the wait after a failed list (10 seconds)
	// MaxBackoff is the longest wait of a version whose pass fails, whose render the cluster refuses or whose name is taken again and again: the wait doubles
	// from Backoff to this (10 minutes), and starts again from Backoff when the inputs of the render change (ADR 0033 Amendment 9).
	MaxBackoff time.Duration
	// StartSpread spreads the first check of the versions that have no gateway over this time after the start (0 is off). After a restart every version that
	// was refused before is refused again, and with no spread all of them would be checked in the same instant. main sets it to Backoff. Jitter returns a number
	// from 0 up to 1 (a test sets it; the default is a random one).
	StartSpread time.Duration
	Jitter      func() float64
	// AllowedOrigins are the remote origins the operator listed (registry.allowedRemoteOrigins). A server whose host is inside the cluster gets a private
	// endpoint only when its origin is one of them.
	AllowedOrigins []string
	// Link, when set, makes the reconciler write one link object for each gateway, in AgentsNamespace (ADR 0033 Amendment 10, point 6). The Kube it is given must
	// list the link kind last (NewKube's extra kinds). Nil: no link, as before Amendment 10.
	Link            LinkAdapter
	AgentsNamespace string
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
	waiting  map[registryctl.Key]struct{}          // profile items that wait for a free place under a cap
	kids     map[string]*ownKid                    // the controller's own children (by kind plural and name), so that a missing one is seen without a request
	kindOK   []bool                                // for each kind, whether its first list was read and its watch is running
	collided map[string]gate                       // gateway name -> when a name of the gateway was found taken or its render was refused, when it may be tried again, and the sentence of the status (bounded at 1000)
	runAt    time.Time                             // when Run started
	spread   map[registryctl.Key]time.Time         // profile item -> not before when its first check was put off, in the window of the start
	passFail map[registryctl.Key]int               // profile item -> passes that failed in a row (removed at the first pass that works, so bounded by the profiles that exist)
	warned   map[string]bool                       // what was already logged once (a name that is not ours, a collision); bounded
	need     map[string]needEntry                  // definition -> the profile version it needs a gateway for (Amendment 10, point 5); bounded by the definitions
	needBy   map[registryctl.Key]map[string]string // profile item -> definition -> version; the same, by profile item
	wrote    map[string][]string                   // gateway name -> the resourceVersions that the controller's own writes of it returned, oldest first (at most maxWrote): an event that carries an older one of them is stale
	known    bool                                  // the needs are complete: the core finished one full pass in this process (NeedsKnown); until then no gateway is removed for "nobody needs it"
	maybe    map[string]map[registryctl.Key]bool   // definition -> the profile items it may need (its answer was Unknown); cleared by a definite answer; bounded by the definitions
	maybeBy  map[registryctl.Key]map[string]bool   // the same, by profile item
	memo     map[string]gwMemo                     // gateway name -> what the last pass saw of it (tool names, ready); bounded by the gateways, removed with them
	onGW     func(registryctl.Key)                 // called when what the linker reads of a gateway changed

	q      *queue
	syncCh chan struct{}
	once   sync.Once
}

// needEntry is the profile version that one definition needs a gateway for.
type needEntry struct{ ns, profile, version string }

// gwMemo is what a render of a gateway says that the linker needs: the entries it must have ready, and the tool names as an agent sees them.
type gwMemo struct {
	prof  registryctl.Key
	hash  string
	seal  string
	ready bool
	tools []string
}

// ownGW is the cache entry of one gateway: who it is for and the object as last seen. obj is what the gateway reports its state from.
type ownGW struct {
	name string
	id   Identity
	uid  string
	obj  kube.Object
}

// gate is what the reconciler keeps of a gateway whose render was refused or whose name was found taken: nothing is checked or written for the same render again
// before until, or the pass would start again and again. Each failure of the same render doubles the wait (backoff.go); a render with other inputs starts over.
type gate struct {
	at    time.Time
	until time.Time
	prof  registryctl.Key // the profile item of the version, so that the state goes with it
	ver   string          // the version string, so that the state goes with the version
	key   string          // the inputs of the render (renderKey)
	fails int             // failures in a row of this render
	msg   string
}

// ownKid is the cache entry of one child object: the gateway its label names, the profile version its annotations name, its uid, and the uid of the owner its
// first owner reference names ("" when it has none). The clean-up deletes by that uid, and leaves to the cluster's garbage collection the children that name
// the gateway it deletes.
type ownKid struct {
	gateway string
	id      Identity
	uid     string
	owner   string
}

func profKey(id Identity) registryctl.Key {
	return registryctl.Key{NS: id.Namespace, Kind: api.ToolProfileKind, Name: id.Profile}
}

// New builds the reconciler and registers it with the status controller, so it must be called before that controller runs.
func New(cfg Config) *Reconciler {
	if cfg.Backoff <= 0 {
		cfg.Backoff = 10 * time.Second
	}
	if cfg.MaxBackoff < cfg.Backoff {
		cfg.MaxBackoff = max(cfg.Backoff, 10*time.Minute)
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	r := &Reconciler{cfg: cfg, allowed: map[string]bool{}, gws: map[string]*ownGW{}, byProf: map[registryctl.Key]map[string]*ownGW{}, perNS: map[string]int{}, waiting: map[registryctl.Key]struct{}{},
		kids: map[string]*ownKid{}, kindOK: make([]bool, cfg.Kube.Kinds()), warned: map[string]bool{}, need: map[string]needEntry{}, needBy: map[registryctl.Key]map[string]string{}, memo: map[string]gwMemo{}, maybe: map[string]map[registryctl.Key]bool{}, maybeBy: map[registryctl.Key]map[string]bool{}, wrote: map[string][]string{}, collided: map[string]gate{}, passFail: map[registryctl.Key]int{}, q: newQueue(), syncCh: make(chan struct{})}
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
	r.mu.Lock()
	r.runAt = time.Now()
	r.mu.Unlock()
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

// resources are the kinds of the controller's own objects for a gateway: the adapter's seven, and the link when there is one.
func (r *Reconciler) resources() []kube.Resource {
	rs := r.cfg.Tools.GatewayResources()
	if r.cfg.Link != nil {
		rs = append(append([]kube.Resource(nil), rs...), r.cfg.Link.LinkResource())
	}
	return rs
}

// linkKind is the number of the link kind, -1 when there is none.
func (r *Reconciler) linkKind() int {
	if r.cfg.Link == nil {
		return -1
	}
	return len(r.cfg.Tools.GatewayResources())
}

// namespaceOf is the namespace of a kind: the tools namespace, and the agents namespace for the link.
func (r *Reconciler) namespaceOf(kind int) string {
	if kind == r.linkKind() {
		return r.cfg.AgentsNamespace
	}
	return ""
}

// plural is the plural name of a kind, as the adapter lists it.
func (r *Reconciler) plural(kind int) string { return r.resources()[kind].Plural }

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
	if r.staleEvent(name, o) {
		r.mu.Unlock() // a late copy of a version that the controller's own later write replaced: the cache keeps what the write made
		return
	}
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

// ownerUID is the uid that the first owner reference of an object names, "" when it has none.
func ownerUID(o kube.Object) string {
	refs, _ := kube.Meta(o)["ownerReferences"].([]any)
	if len(refs) == 0 {
		return ""
	}
	ref, _ := refs[0].(map[string]any)
	uid, _ := ref["uid"].(string)
	return uid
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
	r.kids[r.plural(kind)+"/"+name] = &ownKid{gateway: gw, id: id, uid: kube.Meta(o).String("uid"), owner: ownerUID(o)}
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
	delete(r.wrote, name)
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
	err := r.reconcile(ctx, k)
	r.mu.Lock()
	n := 0
	if err == nil {
		delete(r.passFail, k)
	} else if ctx.Err() == nil {
		r.passFail[k]++
		n = r.passFail[k]
	}
	r.mu.Unlock()
	if err != nil && ctx.Err() == nil {
		wait := waitAfter(n, r.cfg.Backoff, r.cfg.MaxBackoff)
		r.cfg.Log.Warn("a pass over a tool profile failed: it is tried again, and the wait grows with each failure in a row", "outcome", "pass_failed", "namespace", k.NS, "profile", k.Name, "err", err, "wait", wait.String())
		r.q.addAfter(k, wait)
	}
}

// deleteByName deletes a gateway the cache knows as the controller's own, by the uid the cache holds: the request carries it as a precondition. An object that is
// not in the cache is not the controller's (it has no labels, or no identity, or a name that does not follow from it), and is never deleted; an object at the
// name that has another uid than the cache holds is not deleted either (the watch tells the cache what is there now).
func (r *Reconciler) deleteByName(ctx context.Context, name string) error {
	r.mu.Lock()
	known := r.gws[name]
	r.mu.Unlock()
	if known == nil {
		r.warnOnce("nodelete/"+name, func() {
			r.cfg.Log.Warn("a delete of an object that is not one of the controller's own gateways was refused", "outcome", "delete_refused", "object", name)
		})
		return nil
	}
	return r.deleteOwn(ctx, known)
}

// deleteOwn deletes a gateway of the cache by its uid, and forgets it when it is gone.
func (r *Reconciler) deleteOwn(ctx context.Context, g *ownGW) error {
	if g.uid == "" {
		return fmt.Errorf("the tool gateway %s has no uid in the cache yet: it is not deleted by name", g.name)
	}
	err := r.cfg.Kube.DeleteIfUID(ctx, r.manifestOf(0, g.name), g.uid)
	if err != nil && !kube.IsNotFound(err) {
		return err
	}
	r.mu.Lock()
	cur := r.gws[g.name]
	if cur == g {
		r.unset(g.name)
	}
	r.mu.Unlock()
	if cur == g {
		r.releasePlaces(g.id.Namespace)
	}
	return nil
}

// manifestOf names an object of a kind (by its number) for a delete: a resource and a name, and nothing else.
func (r *Reconciler) manifestOf(kind int, name string) kube.Manifest {
	return kube.Manifest{Resource: r.resources()[kind], Namespace: r.namespaceOf(kind), Object: kube.Object{"metadata": map[string]any{"name": name}}}
}

// clean is the rule that a profile version with a taken name keeps no object of the controller (ADR 0033 Amendment 8): it deletes the gateway of the version by
// the uid the cache holds, and the cluster's garbage collection removes the children that name it as their owner. A child of the version that does not name the
// gateway it deletes (no owner reference, or the gateway is not the controller's any more) is deleted by the uid the cache holds for it. It never deletes by name,
// so an object that somebody else made at a name is left as it is. Every failure is returned, and the pass is tried again at the backoff: the rule is checked by
// every pass, it is not in the memory of one attempt.
func (r *Reconciler) clean(ctx context.Context, g Gateway) error {
	type kid struct{ kind, name, uid, owner string }
	r.mu.Lock()
	var own *ownGW
	if o := r.gws[g.Name]; o != nil && o.id.Namespace == g.Namespace && o.id.Profile == g.Profile && o.id.Version == g.Version {
		own = o
	}
	var kids []kid
	for key, k := range r.kids {
		if k.gateway != g.Name || k.id.Namespace != g.Namespace || k.id.Profile != g.Profile || k.id.Version != g.Version {
			continue
		}
		if plural, name, ok := strings.Cut(key, "/"); ok {
			kids = append(kids, kid{plural, name, k.uid, k.owner})
		}
	}
	r.mu.Unlock()
	var errs []error
	deleted := ""
	if own != nil {
		if err := r.deleteOwn(ctx, own); err != nil {
			errs = append(errs, err)
		} else {
			deleted = own.uid
		}
	}
	for _, k := range kids {
		if deleted != "" && k.owner == deleted {
			continue // the cluster's garbage collection removes it with the gateway
		}
		if k.uid == "" {
			errs = append(errs, fmt.Errorf("the %s %s has no uid in the cache: it is not deleted by name", k.kind, k.name))
			continue
		}
		var m kube.Manifest
		for i, res := range r.resources() {
			if res.Plural == k.kind {
				m = r.manifestOf(i, k.name)
			}
		}
		if m.Resource.Plural == "" {
			continue
		}
		err := r.cfg.Kube.DeleteIfUID(ctx, m, k.uid)
		if err != nil && !kube.IsNotFound(err) {
			errs = append(errs, err)
			continue
		}
		r.mu.Lock()
		if cur := r.kids[k.kind+"/"+k.name]; cur != nil && cur.uid == k.uid {
			delete(r.kids, k.kind+"/"+k.name)
		}
		r.mu.Unlock()
	}
	if len(errs) > 0 {
		r.cfg.Log.Warn("the clean-up of a tool gateway whose name is taken failed: it is tried again", "outcome", "cleanup_failed", "namespace", g.Namespace, "profile", g.Profile, "version", g.Version, "err", errors.Join(errs...))
	}
	return errors.Join(errs...)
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
func (r *Reconciler) wantedVersions(k registryctl.Key, res *registry.ItemResult, have map[string]*ownGW, stored bool) (want []*registry.VersionResult, skipped map[string]unrenderable, err error) {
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
		// The version that is served now keeps its gateway, and gets it made again when it is gone, unless its serving rests on the stored status alone (stored:
		// after a restart, with no report of its gateway yet in this process). The stored word is a hint, and a gateway of a version that was retired or replaced
		// is never made again on it: such a version is wanted only when its gateway exists. The status controller marks each profile, and the mark goes when the
		// gateway of the version reports ready or another version is served (ADR 0033 Amendment 8).
		if v := res.Version(res.ServedObject); v != nil && !strings.HasPrefix(v.Version, "chart-") && (have[v.Version] != nil || !stored) {
			want = append(want, v)
		}
	}
	// the versions that agents need (Amendment 10, point 5): one that a definition names or keeps, as long as what already uses it may keep using it (a retired,
	// blocked or gone version is never rendered, whatever an agent says)
	for _, ver := range r.neededVersions(k) {
		v := res.Version(api.VersionObjectName(k.Name, ver))
		if v == nil || !v.KeepRunning.Allowed || strings.HasPrefix(ver, "chart-") || slices.ContainsFunc(want, func(w *registry.VersionResult) bool { return w.Name == v.Name }) {
			continue
		}
		raw, pres := r.cfg.Reg.Version(ns, api.ToolProfileVersionKind, v.Name)
		var ps api.ToolProfileVersionSpec
		if pres != registryctl.Present || json.Unmarshal(raw, &ps) != nil || ps.CodeMode {
			continue
		}
		want = append(want, v)
	}
	return want, skipped, nil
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
		var (
			pres   registryctl.Presence
			stored bool
		)
		res, pres, stored = r.cfg.Reg.ProfileServed(k.NS, k.Name)
		if pres == registryctl.NotLoaded {
			// nothing is known yet: nothing is created and nothing is removed. The caches load, and the status controller calls again when the result changes,
			// which it may not do if it is the same, so this asks once more itself
			r.q.addAfter(k, r.cfg.Backoff)
			return nil
		}
		var err error
		if want, skipped, err = r.wantedVersions(k, res, have, stored); err != nil {
			return err
		}
	}
	wantSet := map[string]bool{}
	for _, v := range want {
		wantSet[v.Version] = true
	}
	r.pruneGates(k, wantSet) // the wait state of a version that is not wanted any more, or of a profile that is gone, is removed with it

	// 1. what nobody asks for is removed at once: a retired, blocked, lapsed or gone version, a namespace that is not served. The set of wanted versions is
	// computed from the decision logic at every pass, never from what exists, so a gateway that is gone is not made again unless it is wanted.
	// The restart rule (Amendment 10, point 12): the needs of the agents are in memory, so until the core has finished one full pass in this process (and for a
	// profile that a definition without an answer may need), a gateway that only a need could keep is not removed for "nobody needs it". A stop of the decision
	// logic (retired, blocked, gone, a namespace that is not served) does not depend on needs and removes at once.
	retain := r.retained(k, res, have)
	for ver, g := range have {
		if wantSet[ver] {
			continue
		}
		if retain[ver] {
			r.warnOnce("retain/"+g.name, func() {
				r.cfg.Log.Info("a tool gateway is kept until the needs of the agents are known", "outcome", "gateway_retained", "namespace", k.NS, "profile", k.Name, "version", ver, "gateway", g.name)
			})
			continue
		}
		if err := r.deleteByName(ctx, g.name); err != nil {
			return err
		}
		delete(have, ver)
		r.cfg.Log.Info("a tool gateway was removed", "outcome", "gateway_removed", "namespace", k.NS, "profile", k.Name, "version", ver, "gateway", g.name)
	}
	// a link whose version is not wanted goes too: a link has no owner reference, so it does not go with its gateway. This rule also removes an orphan (a link
	// whose gateway is gone, by a crash or by hand) at the start, when every cache is in sync (Amendment 10, point 6).
	keepLinks := wantSet
	if len(retain) > 0 {
		keepLinks = map[string]bool{}
		for v := range wantSet {
			keepLinks[v] = true
		}
		for v := range retain {
			keepLinks[v] = true
		}
	}
	if err := r.removeLinks(ctx, k, keepLinks); err != nil {
		return err
	}
	if len(want) == 0 && len(skipped) == 0 {
		r.forgetMemo(k, nil)
		r.cfg.Reg.SetHeld(k, nil)
		r.cfg.Reg.SetGatewayFacts(k, registryctl.GatewayFacts{})
		return nil
	}

	// 2. what is asked for is made, or written again when its render changed
	held := registry.Held{}
	facts := registryctl.GatewayFacts{Versions: map[string]registryctl.VersionGateway{}, Reach: map[registry.ServerKey]string{}}
	type built struct {
		v    *registry.VersionResult
		gw   Gateway
		out  Rendered
		keys []registry.ServerKey
	}
	var live []built
	var cleanErr error // what the clean-up of a taken name could not delete: the pass is tried again at the backoff after the status was written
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
		out, err := r.render(gw, "")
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
		key := renderKey(gw, out)
		r.mu.Lock()
		gt, gated := r.collided[gw.Name]
		r.mu.Unlock()
		if gated && gt.holds(key, time.Now()) {
			// a name was found taken, or the render was refused, a moment ago, and nothing that the render is made from has changed: nothing is checked or
			// written again before the wait has passed, and the wait grows with each failure in a row
			held[vk] = gt.msg
			facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: gt.msg}
			r.q.addAfter(k, time.Until(gt.until))
			continue
		}
		// stopped is called with the error of a check or a write. A name that is taken (read by the preflight, a 409, or the chart's own refusal to take an
		// object) removes every object of the controller for the version (clean): the rule is checked by every pass, and a failed delete is returned and tried
		// again. A refusal that the render causes (403, 422) of the check (nothing was written) writes and deletes nothing, and a complete gateway stays as it
		// was. A refusal of a real write, after a check that accepted it, keeps a complete gateway and removes one that was never complete.
		stopped := func(err error) bool {
			var msg string
			var cleanNow bool
			var rr *renderRefused
			switch {
			case errors.Is(err, errNameTaken):
				msg, cleanNow = collision(gw), true
				r.warnOnce("collision/"+gw.Name+"/"+k.NS+"/"+k.Name, func() {
					r.cfg.Log.Warn("a tool gateway is not rendered: a name is in use by an object that the controller did not make", "outcome", "gateway_name_collision", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
				})
			case errors.As(err, &rr):
				msg = refusal(gw, rr)
				if !rr.checked {
					r.mu.Lock()
					c := r.gws[gw.Name]
					r.mu.Unlock()
					cleanNow = c != nil && c.id.Fingerprint == "" // a gateway that was never complete
				}
				r.cfg.Log.Warn("a tool gateway is refused by the cluster: it is tried again at a longer wait each time", "outcome", "render_refused", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name, "code", rr.code, "policy", rr.sentence, "checked", rr.checked)
			default:
				return false
			}
			ng := r.holdGate(k, v.Version, gw.Name, key, msg, time.Now())
			r.q.addAfter(k, time.Until(ng.until))
			held[vk] = msg
			facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: msg}
			if cleanNow {
				if cerr := r.clean(ctx, gw); cerr != nil {
					cleanErr = errors.Join(cleanErr, cerr)
				}
			}
			return true
		}
		if cur == nil {
			if d := r.startDelay(k); d > 0 {
				// the first check of a version with no gateway is put off by a random part of the start window, so that the checks of all versions that a restart
				// finds refused are not sent in one instant
				held[vk] = "the tool gateway of version " + v.Version + " is checked a moment after the controller starts (the first checks are spread over " + r.cfg.StartSpread.String() + ")"
				facts.Versions[v.Name] = registryctl.VersionGateway{NotRendered: held[vk]}
				r.q.addAfter(k, d)
				continue
			}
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
				if stopped(err) {
					continue
				}
				return err
			}
			r.cfg.Log.Info("a tool gateway was rendered", "outcome", "gateway_rendered", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
		case cur.id.Fingerprint != out.Fingerprint || cur.id.Hash != gw.Hash:
			if err := r.update(ctx, gw, out, cur); err != nil {
				if stopped(err) {
					continue
				}
				return err
			}
			r.cfg.Log.Info("a tool gateway was written again: its render changed or it was not complete", "outcome", "gateway_updated", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
		default:
			if missing := r.missing(out); len(missing) > 0 {
				if err := r.writeMissing(ctx, gw, out, cur, missing); err != nil {
					if stopped(err) {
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
		live = append(live, built{v, gw, out, keys})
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
		r.remember(k, b.gw.Name, gwMemo{prof: k, hash: b.gw.Hash, seal: b.out.Fingerprint, ready: st.Ready == "True", tools: b.out.Tools})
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
	names := map[string]bool{}
	for _, b := range live {
		names[b.gw.Name] = true
	}
	r.forgetMemo(k, names)
	r.cfg.Reg.SetHeld(k, held)
	r.cfg.Reg.SetGatewayFacts(k, facts)
	return cleanErr
}

// ---- what the linker reads (registrylink.Gateways) ----

// OnGatewayChange registers the function that is called with a profile item when what the linker reads of one of its gateways changed (it is ready, it is not,
// its tool names changed, it is gone). It is called from a pass, never with a lock held. Set it before Run.
func (r *Reconciler) OnGatewayChange(f func(registryctl.Key)) { r.onGW = f }

// remember keeps what a pass saw of a gateway, and tells the linker when it differs from what was there.
func (r *Reconciler) remember(k registryctl.Key, name string, m gwMemo) {
	r.mu.Lock()
	old, had := r.memo[name]
	r.memo[name] = m
	r.mu.Unlock()
	if r.onGW != nil && (!had || old.ready != m.ready || old.seal != m.seal || old.hash != m.hash || !slices.Equal(old.tools, m.tools)) {
		r.onGW(k)
	}
}

// forgetMemo removes what is kept of the gateways of a profile item that a pass does not list (keep), and tells the linker.
func (r *Reconciler) forgetMemo(k registryctl.Key, keep map[string]bool) {
	r.mu.Lock()
	gone := false
	for n, m := range r.memo {
		if m.prof == k && !keep[n] {
			delete(r.memo, n)
			gone = true
		}
	}
	r.mu.Unlock()
	if gone && r.onGW != nil {
		r.onGW(k)
	}
}

// Name is the derived name of the gateway of a profile version.
func (r *Reconciler) Name(ns, profile, version string) string {
	return r.cfg.Tools.GatewayName(ns, profile, version)
}

// Gateway says what the linker may read of a gateway of the controller's own: its identity (from the object in the tools namespace), and whether it is complete
// (sealed), reports ready and has its link. ok is false when there is no such gateway in the cache.
func (r *Reconciler) Gateway(name string) (registrylink.GatewayFact, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	g := r.gws[name]
	if g == nil {
		return registrylink.GatewayFact{}, false
	}
	f := registrylink.GatewayFact{Namespace: g.id.Namespace, Profile: g.id.Profile, Version: g.id.Version, Hash: g.id.Hash}
	m, ok := r.memo[name]
	linked := true
	if r.cfg.Link != nil {
		kid := r.kids[r.plural(r.linkKind())+"/"+name]
		linked = kid != nil && kid.gateway == name && sameVersion(kid.id, g.id)
	}
	if ok && g.id.Fingerprint != "" && g.id.Fingerprint == m.seal && m.hash == g.id.Hash && linked {
		f.Ready, f.Tools = m.ready, slices.Clone(m.tools)
	}
	return f, true
}

// needsOpen says whether a gateway of the profile item may be removed because no definition needs it: the needs are known, and no definition without an
// answer may need the profile.
func (r *Reconciler) needsOpen(k registryctl.Key) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.known && len(r.maybeBy[k]) == 0
}

// retained lists the versions of a profile item whose gateway or link the restart rule keeps although nothing wants them: those the decision logic would let
// keep running (so a need could hold them). res is nil for a namespace that is not served, which keeps nothing.
func (r *Reconciler) retained(k registryctl.Key, res *registry.ItemResult, have map[string]*ownGW) map[string]bool {
	if res == nil || r.needsOpen(k) {
		return nil
	}
	out := map[string]bool{}
	mark := func(ver string) {
		if v := res.Version(api.VersionObjectName(k.Name, ver)); v != nil && v.KeepRunning.Allowed && !strings.HasPrefix(ver, "chart-") {
			out[ver] = true
		}
	}
	for ver := range have {
		mark(ver)
	}
	r.mu.Lock()
	for _, kid := range r.kids {
		if kid.id.Namespace == k.NS && kid.id.Profile == k.Name {
			mark(kid.id.Version)
		}
	}
	r.mu.Unlock()
	return out
}

// NeedsKnown is told by the core: true after a full pass over every definition in this process gave every definition that names a tool profile an answer,
// false when the core could not list the definitions. While it is false no gateway is removed for "nobody needs it". When it turns true every profile item that
// has a gateway or a link is looked at again, so that what nobody needs goes.
func (r *Reconciler) NeedsKnown(known bool) {
	r.mu.Lock()
	was := r.known
	r.known = known
	var keys []registryctl.Key
	if known && !was {
		seen := map[registryctl.Key]bool{}
		for k := range r.byProf {
			seen[k] = true
		}
		for _, kid := range r.kids {
			seen[registryctl.Key{NS: kid.id.Namespace, Kind: api.ToolProfileKind, Name: kid.id.Profile}] = true
		}
		for k := range seen {
			keys = append(keys, k)
		}
	}
	r.mu.Unlock()
	for _, k := range keys {
		r.q.add(k)
	}
}

// SetMayNeed says that a definition has no answer, so it may need a gateway of each profile item in marks: none is removed for "nobody needs it" until the
// definition has an answer (Need or Release). It replaces the marks the definition had with this set, in one step under the lock: a profile that is in both sets
// is never without its mark in between, and only a profile that lost its mark is put in the queue, so that what nobody needs goes. Repeated calls never pile up
// marks (ADR 0033 Amendment 12, point 8); the set is cut at maxMarks, which the linker does not reach (it names two).
func (r *Reconciler) SetMayNeed(def string, marks []registrylink.Mark) {
	want := map[registryctl.Key]bool{}
	for _, m := range marks {
		if len(want) < maxMarks {
			want[registryctl.Key{NS: m.Namespace, Kind: api.ToolProfileKind, Name: m.Profile}] = true
		}
	}
	r.mu.Lock()
	var lost []registryctl.Key
	for k := range r.maybe[def] {
		if !want[k] {
			lost = append(lost, k)
			delete(r.maybeBy[k], def)
			if len(r.maybeBy[k]) == 0 {
				delete(r.maybeBy, k)
			}
		}
	}
	if len(want) == 0 {
		delete(r.maybe, def)
	} else {
		r.maybe[def] = want
		for k := range want {
			if r.maybeBy[k] == nil {
				r.maybeBy[k] = map[string]bool{}
			}
			r.maybeBy[k][def] = true
		}
	}
	r.mu.Unlock()
	for _, k := range lost {
		r.q.add(k)
	}
}

// maxMarks bounds the marks of one definition.
const maxMarks = 4

// dropMaybe removes every mark of a definition and returns the profile items that had one. Callers hold r.mu.
func (r *Reconciler) dropMaybe(def string) []registryctl.Key {
	var keys []registryctl.Key
	for k := range r.maybe[def] {
		keys = append(keys, k)
		delete(r.maybeBy[k], def)
		if len(r.maybeBy[k]) == 0 {
			delete(r.maybeBy, k)
		}
	}
	delete(r.maybe, def)
	return keys
}

// Need says that a definition needs the gateway of a profile version (and replaces what it needed before); Release withdraws it. A change asks for a pass over
// the profile items it concerns, so that a gateway is made for a version an agent names, and goes when nobody needs it any more and it is not served.
func (r *Reconciler) Need(def, ns, profile, version string) {
	e := needEntry{ns, profile, version}
	r.mu.Lock()
	for _, mk := range r.dropMaybe(def) {
		defer r.q.add(mk)
	}
	old, had := r.need[def]
	if had && old == e {
		r.mu.Unlock()
		return
	}
	r.need[def] = e
	r.dropNeedIndex(def, old, had)
	k := registryctl.Key{NS: ns, Kind: api.ToolProfileKind, Name: profile}
	if r.needBy[k] == nil {
		r.needBy[k] = map[string]string{}
	}
	r.needBy[k][def] = version
	r.mu.Unlock()
	r.q.add(k)
	if had {
		r.q.add(registryctl.Key{NS: old.ns, Kind: api.ToolProfileKind, Name: old.profile})
	}
}

// Release withdraws what a definition needed.
func (r *Reconciler) Release(def string) {
	r.mu.Lock()
	for _, mk := range r.dropMaybe(def) {
		defer r.q.add(mk)
	}
	old, had := r.need[def]
	delete(r.need, def)
	r.dropNeedIndex(def, old, had)
	r.mu.Unlock()
	if had {
		r.q.add(registryctl.Key{NS: old.ns, Kind: api.ToolProfileKind, Name: old.profile})
	}
}

// dropNeedIndex removes a definition from the index by profile item. Callers hold r.mu.
func (r *Reconciler) dropNeedIndex(def string, old needEntry, had bool) {
	if !had {
		return
	}
	k := registryctl.Key{NS: old.ns, Kind: api.ToolProfileKind, Name: old.profile}
	delete(r.needBy[k], def)
	if len(r.needBy[k]) == 0 {
		delete(r.needBy, k)
	}
}

// neededVersions lists the versions of a profile item that definitions need, each once, sorted.
func (r *Reconciler) neededVersions(k registryctl.Key) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, v := range r.needBy[k] {
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// removeLinks deletes, by the uid the cache holds, every link of the profile item whose version is not in wanted. It never deletes by name.
func (r *Reconciler) removeLinks(ctx context.Context, k registryctl.Key, wanted map[string]bool) error {
	kind := r.linkKind()
	if kind < 0 {
		return nil
	}
	plural := r.plural(kind)
	type link struct{ name, uid string }
	var gone []link
	r.mu.Lock()
	for key, kid := range r.kids {
		if n, ok := strings.CutPrefix(key, plural+"/"); ok && kid.id.Namespace == k.NS && kid.id.Profile == k.Name && !wanted[kid.id.Version] {
			gone = append(gone, link{n, kid.uid})
		}
	}
	r.mu.Unlock()
	var errs []error
	for _, l := range gone {
		if l.uid == "" {
			errs = append(errs, fmt.Errorf("the link %s has no uid in the cache: it is not deleted by name", l.name))
			continue
		}
		if err := r.cfg.Kube.DeleteIfUID(ctx, r.manifestOf(kind, l.name), l.uid); err != nil && !kube.IsNotFound(err) {
			errs = append(errs, err)
			continue
		}
		r.mu.Lock()
		if cur := r.kids[plural+"/"+l.name]; cur != nil && cur.uid == l.uid {
			delete(r.kids, plural+"/"+l.name)
		}
		r.mu.Unlock()
		r.cfg.Log.Info("a link of a tool gateway was removed", "outcome", "link_removed", "namespace", k.NS, "profile", k.Name, "link", l.name)
	}
	return errors.Join(errs...)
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
	g := Gateway{Namespace: k.NS, Profile: k.Name, Version: v.Version, Hash: v.Hash, Name: name, Audience: name, LinkFingerprint: r.linkFingerprint(name, name)}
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

// render is the adapter's render with the link added: the link is an object in another namespace, with no owner reference (an owner cannot be in another
// namespace), so it is added to the children as it is.
func (r *Reconciler) render(g Gateway, ownerUID string) (Rendered, error) {
	out, err := r.cfg.Tools.GatewayObjects(g, ownerUID)
	if err != nil || r.cfg.Link == nil {
		return out, err
	}
	out.Children = append(out.Children, r.linkManifest(g))
	return out, nil
}

// linkManifest is the link of a gateway: named as the gateway, in the agents namespace, with the identity labels and annotations of every object of the gateway.
func (r *Reconciler) linkManifest(g Gateway) kube.Manifest {
	res := r.cfg.Link.LinkResource()
	meta := map[string]any{"name": g.Name, "namespace": r.cfg.AgentsNamespace,
		"labels":      map[string]any{"app.kubernetes.io/managed-by": "openagentix-control-plane", "openagentix.io/registry-gateway": g.Name},
		"annotations": map[string]any{"openagentix.io/registry-namespace": g.Namespace, "openagentix.io/registry-profile": g.Profile, "openagentix.io/registry-version": g.Version}}
	o := kube.Object{"apiVersion": res.APIVersion(), "kind": res.Kind, "metadata": meta, "spec": r.cfg.Link.LinkSpec(r.cfg.Tools.LinkURL(g.Name), g.Audience)}
	return kube.Manifest{Resource: res, Namespace: r.cfg.AgentsNamespace, Object: o}
}

// linkFingerprint is what the seal of the gateway holds of the link: a hash of its spec.
func (r *Reconciler) linkFingerprint(name, audience string) string {
	if r.cfg.Link == nil {
		return ""
	}
	b, _ := json.Marshal(r.cfg.Link.LinkSpec(r.cfg.Tools.LinkURL(name), audience))
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])[:16]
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
	return "NameCollision: a name that the tool gateway of version " + g.Version + " needs is in use by an object that the controller did not make. The controller keeps no objects for this version until the name is free (ADR 0033 Amendment 8)"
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

// preflight reads, from the API server, what is at the name of each manifest that the label-selected cache does not know as the controller's. Nothing is written
// before all of them are known to be free or the controller's own for this profile version (ADR 0033 Amendment 7, point 10). errNameTaken says that a name
// holds an object that does not carry the full identity of this version. A read that fails is returned as it is: nothing was written, and the pass tries again.
func (r *Reconciler) preflight(ctx context.Context, g Gateway, need []kube.Manifest) (present map[string]bool, err error) {
	present = map[string]bool{}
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
			continue
		}
		id, gw, ok := r.cfg.Tools.OwnedIdentity(o)
		if !ok || gw != g.Name || id.Namespace != g.Namespace || id.Profile != g.Profile || id.Version != g.Version {
			return nil, errNameTaken
		}
		present[k] = true
	}
	return present, nil
}

// denialTakesObject is the sentence of the chart's gateway guard that refuses an update of an object that does not carry the controller's labels: an apply over an
// object that somebody else made at the name. The guard test checks that the chart has it.
const denialTakesObject = "a gateway object: an update may not change a label or the registry namespace, profile or version, and may not take an object that does not carry the labels already (no object is adopted or given to another profile version)"

// renderRefused is a refusal of a write that the controller's own render causes: the API server said 403 or 422 (an admission policy of the chart, a schema that
// changed upstream, a right that is missing) and not that the name is taken. sentence is the chart's own sentence when the API server gave one, else "".
type renderRefused struct {
	code     int
	sentence string
	// checked is true when the refusal is the answer to a dry run: nothing was written.
	checked bool
}

func (e *renderRefused) Error() string { return fmt.Sprintf("the write was refused (%d)", e.code) }

// refusal is the sentence of a version whose render was refused. It repeats the chart's own sentence when there is one and no other text of the API server's.
func refusal(g Gateway, e *renderRefused) string {
	if e.checked {
		s := "RenderRefused: the cluster refused the tool gateway of version " + g.Version + " when the controller checked it before it wrote (HTTP " + fmt.Sprint(e.code) + ")"
		if e.sentence != "" {
			s += ": " + e.sentence
		}
		return s + ". Nothing was written. It is checked again, at a longer wait each time, and at once when the version or its servers change (ADR 0033 Amendment 9)"
	}
	s := "RenderRefused: the cluster refused to write the tool gateway of version " + g.Version + " (HTTP " + fmt.Sprint(e.code) + ")"
	if e.sentence != "" {
		s += ": " + e.sentence
	}
	return s + ". It is tried again at a longer wait each time, and a gateway that was never complete is removed first (ADR 0033 Amendments 8 and 9)"
}

// write applies one manifest. A conflict (409), or the chart's own refusal to take an object, is errNameTaken. Another 403 or 422 is a renderRefused.
func (r *Reconciler) write(ctx context.Context, m kube.Manifest) (kube.Object, error) {
	o, err := r.cfg.Kube.Apply(ctx, m)
	if err != nil {
		return nil, classify(err, false)
	}
	if m.Resource == r.resources()[0] {
		r.noteWrite(kube.Meta(o).String("name"), kube.Meta(o).String("resourceVersion"))
	}
	return o, nil
}

// maxWrote bounds the resourceVersions kept for one gateway (a render writes it a handful of times).
const maxWrote = 32

// noteWrite records the resourceVersion that a write of a gateway returned. The API allows only "equal" to be asked of a resourceVersion, so the cache does not
// order them: it knows which versions are its own, older writes, and a watch event that carries one of those is a late copy of something that was replaced.
func (r *Reconciler) noteWrite(name, rv string) {
	if name == "" || rv == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	l := append(r.wrote[name], rv)
	if len(l) > maxWrote {
		l = l[len(l)-maxWrote:]
	}
	r.wrote[name] = l
}

// staleEvent says whether an event of a gateway carries a resourceVersion that an earlier write of the controller returned and that a later write replaced.
// Callers hold r.mu.
func (r *Reconciler) staleEvent(name string, o kube.Object) bool {
	l := r.wrote[name]
	rv := kube.Meta(o).String("resourceVersion")
	if len(l) < 2 || rv == "" || rv == l[len(l)-1] {
		return false
	}
	return slices.Contains(l[:len(l)-1], rv)
}

// classify turns the error of an apply or a dry run into errNameTaken, a renderRefused, or the error as it is.
func classify(err error, checked bool) error {
	var e *kube.Error
	if errors.As(err, &e) {
		switch {
		case e.Code == 409 || (e.Code == 403 || e.Code == 422) && e.Denial == denialTakesObject:
			return fmt.Errorf("%w (%d)", errNameTaken, e.Code)
		case e.Code == 403 || e.Code == 422:
			return &renderRefused{code: e.Code, sentence: e.Denial, checked: checked}
		}
	}
	return err
}

// dryRunOwner is the uid that the owner references of the children carry in a dry run of a gateway that does not exist yet. Nothing checks that an owner exists
// when an object is made (the cluster's garbage collection does, and a dry run stores nothing), and the chart's guard asks only that the uid is a string.
const dryRunOwner = "00000000-0000-4000-8000-000000000000"

// check sends each manifest as a dry-run apply, in the order given, and stops at the first one that is refused. It writes nothing. A refusal of the render
// (403, 422) is a renderRefused with checked set, a taken name is errNameTaken, and any other error (the API server is down, a webhook failed) is returned as
// it is: nothing was written, and the pass is tried again at its own, growing wait.
func (r *Reconciler) check(ctx context.Context, ms []kube.Manifest) error {
	for _, m := range ms {
		if err := r.cfg.Kube.DryRunApply(ctx, m); err != nil {
			return classify(err, true)
		}
	}
	return nil
}

// create makes a gateway that the controller does not have: all seven names are read first, then the gateway is applied (without its seal), the other six are
// applied with the gateway as their owner, and the seal is written last. A gateway without the seal is written again by the next pass. A write that the API
// server refuses leaves what was made: the next pass reads the names again, and a taken name removes all of it (clean), so nothing depends on this attempt.
func (r *Reconciler) create(ctx context.Context, g Gateway, out Rendered) error {
	need := append([]kube.Manifest{out.Draft}, out.Children...)
	if _, err := r.preflight(ctx, g, need); err != nil {
		return err
	}
	// the check: every object of the render, as the real writes will send it (the children name a placeholder owner: the gateway does not exist yet). It comes
	// after the read of the names, so that no request of any kind goes to an object that somebody else made
	owned, err := r.render(g, dryRunOwner)
	if err != nil {
		return err
	}
	if err := r.check(ctx, append(append([]kube.Manifest{out.Draft}, owned.Children...), out.Primary)); err != nil {
		return err
	}
	o, err := r.write(ctx, out.Draft)
	if err != nil {
		return err
	}
	uid := kube.Meta(o).String("uid")
	if uid == "" {
		if o, err = r.cfg.Kube.GetGateway(ctx, g.Name); err != nil {
			return err
		}
		uid = kube.Meta(o).String("uid")
	}
	// the cache learns of it at once, so that the count of a cap and a second pass see it before the watch does
	r.mu.Lock()
	r.set(&ownGW{name: g.Name, id: identityOf(g, Rendered{}), obj: out.Draft.Object, uid: uid})
	r.mu.Unlock()
	return r.finish(ctx, g, out, uid)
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
	if _, err := r.preflight(ctx, g, out.Children); err != nil {
		return err
	}
	owned, err := r.render(g, uid)
	if err != nil {
		return err
	}
	if err := r.check(ctx, append(append([]kube.Manifest{}, owned.Children...), out.Primary)); err != nil {
		return err
	}
	return r.finish(ctx, g, out, uid)
}

// writeMissing writes the children that the cache does not have, and leaves the gateway as it is. Each name is read before it is written again: the child was
// deleted, and what is there now may be somebody else's.
func (r *Reconciler) writeMissing(ctx context.Context, g Gateway, out Rendered, cur *ownGW, missing []kube.Manifest) error {
	if cur.uid == "" {
		return errors.New("the tool gateway has no uid yet")
	}
	owned, err := r.render(g, cur.uid)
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
	present, err := r.preflight(ctx, g, some)
	if err != nil {
		return err
	}
	// a child that the cache does not know yet and that the read found as this version's own is there: it is not missing, and nothing is written for it
	var absent []kube.Manifest
	for _, c := range some {
		if !present[kidKey(c)] {
			absent = append(absent, c)
		}
	}
	some = absent
	if len(some) == 0 {
		return nil
	}
	if err := r.check(ctx, some); err != nil {
		return err
	}
	return r.writeChildren(ctx, g, some, cur.uid)
}

// finish writes the children of a render (with the owner uid) and then the seal.
func (r *Reconciler) finish(ctx context.Context, g Gateway, out Rendered, uid string) error {
	if uid == "" {
		return errors.New("the tool gateway has no uid yet")
	}
	owned, err := r.render(g, uid)
	if err != nil {
		return err
	}
	if err := r.writeChildren(ctx, g, owned.Children, uid); err != nil {
		return err // no seal: the gateway is not complete, and the next pass writes it again
	}
	if _, err := r.write(ctx, out.Primary); err != nil {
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
// once: nothing more is written that could refer to the object at that name. It returns the first error. A child that was written is in the cache at once
// (with the uid the API server gave it), and is not written again by the pass that follows.
func (r *Reconciler) writeChildren(ctx context.Context, g Gateway, children []kube.Manifest, owner string) error {
	var first error
	for _, m := range children {
		o, err := r.write(ctx, m)
		if err != nil {
			var rr *renderRefused
			if errors.Is(err, errNameTaken) || errors.As(err, &rr) {
				return err
			}
			if first == nil {
				first = err
			}
			continue
		}
		own := owner
		if r.cfg.Link != nil && m.Resource.Plural == r.cfg.Link.LinkResource().Plural && m.Resource.Group == r.cfg.Link.LinkResource().Group {
			own = "" // the link has no owner reference: it is deleted by its uid
		}
		r.mu.Lock()
		r.kids[kidKey(m)] = &ownKid{gateway: g.Name, id: Identity{Namespace: g.Namespace, Profile: g.Profile, Version: g.Version}, uid: kube.Meta(o).String("uid"), owner: own}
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

// holdGate records one more failure of the render of a version and returns its gate. The state is kept for each gateway name and goes with its version
// (pruneGates), so it is bounded by the profile versions that exist, and it is never thrown away as a whole: a version that is waiting is never put back to
// the first wait.
func (r *Reconciler) holdGate(k registryctl.Key, ver, name, key, msg string, now time.Time) gate {
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, had := r.collided[name]
	g := nextGate(prev, had, key, msg, now, r.cfg.Backoff, r.cfg.MaxBackoff)
	g.prof, g.ver = k, ver
	r.collided[name] = g
	return g
}

// pruneGates removes the wait state of the versions of a profile that are not in keep (the versions the pass wants). A profile that is gone wants none.
func (r *Reconciler) pruneGates(k registryctl.Key, keep map[string]bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, g := range r.collided {
		if g.prof == k && !keep[g.ver] {
			delete(r.collided, name)
		}
	}
}

// startDelay is the time to put off the first check of a profile item in the window of the start (Config.StartSpread after Run began). The time is drawn once
// for each item and kept as a moment, so that a pass that an event starts earlier is put off again until that moment. It is zero outside the window, when the
// moment has passed, and when the spread is off.
func (r *Reconciler) startDelay(k registryctl.Key) time.Duration {
	if r.cfg.StartSpread <= 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	if r.runAt.IsZero() || now.Sub(r.runAt) >= r.cfg.StartSpread {
		r.spread = nil
		return 0
	}
	if r.spread == nil {
		r.spread = map[registryctl.Key]time.Time{}
	}
	at, ok := r.spread[k]
	if !ok {
		j := rand.Float64
		if r.cfg.Jitter != nil {
			j = r.cfg.Jitter
		}
		at = r.runAt.Add(time.Duration(j() * float64(r.cfg.StartSpread)))
		r.spread[k] = at
	}
	if d := at.Sub(now); d > 0 {
		return d
	}
	return 0
}
