// Package registryctl is the status controller of the governed registry (ADR 0033, slice 1, part 2a). It watches the five registry kinds in the
// served namespaces, calls the decision logic of package registry for each item that changed, and writes the status of the registry objects.
//
// It has no effect on agents: it does not resolve a toolProfileRef, renders no tool gateway object and reads no Secret. It never trusts a
// status value it finds on an object: every status it writes is recomputed from specs (ADR 0033 Amendment 2, point 12 and Amendment 3, D1).
//
// How work is found. A cache per namespace and kind is filled by a list and kept by a watch (the repository's own client, paged lists, a re-list
// on 410). No evaluation runs for a namespace before its five caches and the five caches of the platform namespace are in sync. A change then
// names the item it belongs to (a version names its item, an approval names the item of its subject, a change of a server version names the
// profiles whose versions pin it) and only that item is evaluated. The cost of one evaluation grows with the versions and approvals of that
// one item, not with the namespace.
package registryctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// Kube is the part of the REST client the controller uses. It lists, watches and patches a status: it never creates, updates or deletes an
// object and never touches a Secret.
type Kube interface {
	ListAll(ctx context.Context, r kube.Resource, ns, selector string, pageSize, maxItems int) ([]kube.Object, string, error)
	Watch(ctx context.Context, r kube.Resource, ns, rv string) (*kube.Stream, error)
	PatchMerge(ctx context.Context, r kube.Resource, ns, name, sub string, patch kube.Object) error
	// Get reads one object by name. The controller uses it for one thing only: the Namespace object of a served namespace (ADR 0033 Amendment 6, point 6).
	Get(ctx context.Context, r kube.Resource, ns, name string) (kube.Object, error)
}

// Config of the controller.
type Config struct {
	Kube   Kube
	Policy *catalog.PolicyRegistry
	Log    *slog.Logger
	Now    func() time.Time
	// Backoff is the wait after a failed list, a failed watch or a failed status write (10 seconds). After watches that fail in a row the wait before the
	// next list grows to twice and then three times this value.
	Backoff time.Duration
	// WatchMax is the longest time one watch stays open (five minutes, plus up to a fifth more so that the stores do not all open again at the same
	// moment). The controller then closes it and opens it again from the last resourceVersion, with no list. It bounds how long a stream that stays
	// open but delivers nothing can keep a cache stale.
	WatchMax time.Duration
	// StatusRate is the most status patches per second (the controller's main sets 50). It bounds the load on the API server after a restart or a large change. 0 means no limit.
	StatusRate float64
	// GatewayGate makes a profile version that is not the one served now wait until the tool gateway controller says its gateway is ready (ADR 0033
	// Amendment 7, point 4): the served version moves only after the new gateway works. Off, the version is served as soon as it counts.
	GatewayGate bool
	// Seeds is the list of the full hashes of the chart-seeded versions in force (the catalog's registry.seedHashes, ADR 0033 Amendment 11). A chart- version of
	// the platform namespace is served only when its hash is in the list; one whose hash is not is Retired, and so is every one when the list is there and empty. A nil list
	// means no list is known: nothing is served and nothing is retired (fails closed).
	Seeds []string
	// SeedOrigins are the origins of the chart's seeded endpoints (the catalog's registry.seedOrigins, Amendment 11, point 7). They admit a seeded version only.
	SeedOrigins []string
	// Trace, when set, is called with the key of every item evaluation, before it runs. It is for tests.
	Trace func(Key)
	// AfterFunc starts a timer (time.AfterFunc). A test replaces it. It returns a function that stops the timer.
	AfterFunc func(d time.Duration, f func()) (stop func())
}

var kinds = []string{api.ToolServerKind, api.ToolServerVersionKind, api.ToolProfileKind, api.ToolProfileVersionKind, api.RegistryApprovalKind}

func resourceFor(kind string) kube.Resource {
	plural := map[string]string{
		api.ToolServerKind: api.ToolServerPlural, api.ToolServerVersionKind: api.ToolServerVersionPlural,
		api.ToolProfileKind: api.ToolProfilePlural, api.ToolProfileVersionKind: api.ToolProfileVersionPlural,
		api.RegistryApprovalKind: api.RegistryApprovalPlural,
	}[kind]
	return kube.Resource{Group: api.Group, Version: api.Version, Plural: plural, Kind: kind, Namespaced: true}
}

// obj is what the cache keeps of an object: the metadata the logic reads and the spec and status as bytes (one copy, no decoded tree).
type obj struct {
	Name     string
	Gen      int64
	Created  time.Time
	Deleting bool
	Spec     json.RawMessage
	Status   json.RawMessage
}

func toObj(o kube.Object) *obj {
	m := kube.Meta(o)
	g, _ := m["generation"].(float64)
	x := &obj{Name: m.String("name"), Gen: int64(g), Deleting: m.String("deletionTimestamp") != ""}
	if t, err := time.Parse(time.RFC3339, m.String("creationTimestamp")); err == nil {
		x.Created = t
	}
	if v, ok := o["spec"]; ok && v != nil {
		x.Spec, _ = json.Marshal(v)
	}
	if v, ok := o["status"]; ok && v != nil {
		x.Status, _ = json.Marshal(v)
	}
	return x
}

type skey struct{ NS, Kind string }

type store struct {
	objs   map[string]*obj
	synced bool
	// failing: the last list of this kind in this namespace failed, so the cache is not in sync until one succeeds (the content is kept for the next
	// list to compare with, and is not used for any decision).
	failing bool
}

// RegistryPageSize is the page size of every registry list (ADR 0033 section 7: paged lists of 500).
const RegistryPageSize = 500

// listBound is the most objects of one kind that a list of one namespace may return: the quota of the kind (the chart's ResourceQuota keeps a namespace
// within it), a tenth more and 100, so that objects that arrive while the pages are read do not fail the list. Beyond it the list is an error and the
// cache is not in sync, which is said, and never a short list taken for a whole one.
func listBound(quota int) int { return quota + quota/10 + 100 }

// SyncState says that the caches of a namespace are not (all) in sync. Failing is true when a list failed, false while the first lists are still running.
type SyncState struct {
	Namespace string
	Kinds     []string
	Failing   bool
	// PhaseNotRead: the caches are in sync but the Namespace object has never been read with success in this process, so nothing is evaluated from the
	// namespace (ADR 0033 Amendment 6, point 6). A missing right on Namespace objects shows here, not as a cache problem.
	PhaseNotRead bool
}

// NotInSync lists the served namespaces whose caches are not all in sync, so that an operator can see it without reading logs.
func (c *Controller) NotInSync() []SyncState {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []SyncState
	for _, ns := range c.served {
		var s SyncState
		for _, k := range kinds {
			if st := c.stores[skey{ns, k}]; !st.synced {
				s.Kinds = append(s.Kinds, k)
				s.Failing = s.Failing || st.failing
			}
		}
		if len(s.Kinds) > 0 {
			s.Namespace = ns
			out = append(out, s)
		} else if !c.phaseRead[ns] {
			out = append(out, SyncState{Namespace: ns, PhaseNotRead: true})
		}
	}
	return out
}

// subj names a version object an approval is about, in the approval's namespace.
type subj struct{ NS, Kind, Name string }

// vkey names a version object.
type vkey struct{ NS, Name string }

type okey struct{ NS, Kind, Name string }

// Controller writes the status of the registry objects.
type Controller struct {
	cfg      Config
	pol      registry.Policy
	platform string
	seeds    map[string]bool // the full hashes of the seed list; nil when the list is empty (nothing chart-seeded is served)
	served   []string

	mu     sync.Mutex
	stores map[skey]*store
	ready  map[string]bool // namespaces whose full first pass was queued

	versionsByItem map[Key]map[string]struct{}  // the version objects of an item
	appsBySubject  map[subj]map[string]struct{} // the approvals that name a version object
	subjectsByItem map[Key]map[subj]struct{}    // the subjects the approvals of an item name, whether the version exists or not
	pinsByVersion  map[vkey][]registry.ServerKey
	pinnedBy       map[registry.ServerKey]map[vkey]struct{}

	serverRes     map[registry.ServerKey]registry.VersionResult
	serverKeysOf  map[Key][]registry.ServerKey
	known         map[okey]map[string]bool // version objects whose content was counted as approved in this run: the content hashes. Read by Profile on other goroutines, so a snapshot copies the item's part
	lastState     map[okey]string
	desired       map[okey][32]byte
	retries       map[Key]func() // one pending retry per key (stop functions)
	refused       map[okey]bool  // objects whose full status the API server refused, until a full status is accepted
	lastPatchTime time.Time

	// The inputs for resolution (ADR 0033 Amendment 6). gen counts the changes of anything a Profile answer reads: the caches, their sync state, what
	// the controller remembers and the answers about a namespace's phase. A memoised Profile answer is valid for one value of it.
	gen          uint64
	memo         map[Key]memoEntry
	memoGen      uint64
	dels         map[string]uint64 // per served namespace: how many objects its caches lost (a deleted object, one dropped by a re-list, one that began to be deleted)
	phaseRead    map[string]bool   // the Namespace object was read with success at least once in this process
	phaseKick    map[string]chan struct{}
	retiredSeen  map[okey]map[string]string // version objects this run saw Retired or Deprecated, by namespace, kind and name: content hash to state (memory that only says no)
	phases       map[string]*phaseEntry
	phaseLock    map[string]*sync.Mutex // one reader of a namespace's phase at a time
	onChange     []func(Key)
	profHash     map[Key][32]byte
	held         map[Key]registry.Held // set by the gateway controller (gateway.go)
	lastServed   map[Key]string        // the version object each profile served when it was last evaluated
	storedServed map[Key]string        // the version object that a profile serves on the word of its stored status alone (see ProfileServed)
	facts        map[Key]*GatewayFacts

	q         *queue
	readyFlag atomic.Bool
}

// New builds a controller. It refuses a policy it cannot use (the same checks as the policy loader, so a controller built by hand is held to them too).
func New(cfg Config) (*Controller, error) {
	if cfg.Policy == nil {
		return nil, errors.New("registry controller: no registry policy")
	}
	if err := cfg.Policy.Check(); err != nil {
		return nil, fmt.Errorf("registry controller: %w", err)
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Backoff <= 0 {
		cfg.Backoff = 10 * time.Second
	}
	if cfg.WatchMax <= 0 {
		cfg.WatchMax = 5 * time.Minute
	}
	if cfg.StatusRate < 0 {
		cfg.StatusRate = 0
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	if cfg.AfterFunc == nil {
		cfg.AfterFunc = func(d time.Duration, f func()) func() {
			t := time.AfterFunc(d, f)
			return func() { t.Stop() }
		}
	}
	c := &Controller{
		cfg: cfg, pol: cfg.Policy.RegistryPolicy(), platform: cfg.Policy.PlatformNamespace, served: cfg.Policy.Namespaces,
		stores: map[skey]*store{}, ready: map[string]bool{},
		versionsByItem: map[Key]map[string]struct{}{}, appsBySubject: map[subj]map[string]struct{}{}, subjectsByItem: map[Key]map[subj]struct{}{},
		pinsByVersion: map[vkey][]registry.ServerKey{}, pinnedBy: map[registry.ServerKey]map[vkey]struct{}{},
		serverRes: map[registry.ServerKey]registry.VersionResult{}, serverKeysOf: map[Key][]registry.ServerKey{},
		known: map[okey]map[string]bool{}, lastState: map[okey]string{}, desired: map[okey][32]byte{},
		q: newQueue(), retries: map[Key]func(){}, refused: map[okey]bool{},
		memo: map[Key]memoEntry{}, retiredSeen: map[okey]map[string]string{}, dels: map[string]uint64{}, phaseRead: map[string]bool{}, phaseKick: map[string]chan struct{}{},
		phases: map[string]*phaseEntry{}, phaseLock: map[string]*sync.Mutex{}, profHash: map[Key][32]byte{},
		lastServed: map[Key]string{}, storedServed: map[Key]string{}, held: map[Key]registry.Held{}, facts: map[Key]*GatewayFacts{},
	}
	c.pol.SeedOrigins = slices.Clone(cfg.SeedOrigins) // a list of their own, never a part of the operator's allow-list (Amendment 11, point 7)
	if cfg.Seeds != nil {                             // a list that is there and empty means nothing is seeded now; only a missing (nil) list means none is known (Amendment 11, point 9)
		c.seeds = make(map[string]bool, len(cfg.Seeds))
		for _, h := range cfg.Seeds {
			c.seeds[h] = true
		}
	}
	for _, ns := range c.served {
		c.phaseLock[ns] = &sync.Mutex{}
		c.phaseKick[ns] = make(chan struct{}, 1)
		for _, k := range kinds {
			c.stores[skey{ns, k}] = &store{objs: map[string]*obj{}}
		}
	}
	return c, nil
}

// Ready reports whether the platform namespace is in sync and everything queued by its first pass is evaluated.
func (c *Controller) Ready() bool { return c.readyFlag.Load() }

// Presence is the answer of Lookup.
type Presence int

const (
	// NotLoaded: the namespace is not served, or its caches are not in sync yet. Nothing is known: it is not a refusal.
	NotLoaded Presence = iota
	// Present: the object is in the cache.
	Present
	// Absent: the caches of the namespace are in sync and the object is not in them: it is gone (or never was).
	Absent
)

func (p Presence) String() string { return [...]string{"NotLoaded", "Present", "Absent"}[p] }

// Lookup tells an object that is gone from a namespace that is not loaded. A decision about a reference must not treat the second as the first.
func (c *Controller) Lookup(ns, kind, name string) Presence {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stores[skey{ns, kind}]
	if st == nil || !c.nsLoaded(ns) {
		return NotLoaded
	}
	if _, ok := st.objs[name]; ok {
		return Present
	}
	return Absent
}

// Served reports whether ns is a namespace this controller serves (the platform namespace included).
func (c *Controller) Served(ns string) bool {
	for _, s := range c.served {
		if s == ns {
			return true
		}
	}
	return false
}

// nsLoaded: the caches of a namespace are in sync and its phase was read with success once. Callers hold c.mu.
func (c *Controller) nsLoaded(ns string) bool { return c.phaseRead[ns] && c.nsSynced(ns) }

// nsSynced: all five caches of a namespace are in sync. Callers hold c.mu.
func (c *Controller) nsSynced(ns string) bool {
	for _, k := range kinds {
		if st := c.stores[skey{ns, k}]; st == nil || !st.synced {
			return false
		}
	}
	return true
}

func itemKindOf(versionKind string) string {
	switch versionKind {
	case api.ToolServerVersionKind:
		return api.ToolServerKind
	case api.ToolProfileVersionKind:
		return api.ToolProfileKind
	}
	return ""
}

func versionKindOf(itemKind string) string {
	if itemKind == api.ToolServerKind {
		return api.ToolServerVersionKind
	}
	return api.ToolProfileVersionKind
}

// itemOf is the part of a version object name before the first dot, as the decision logic groups them.
func itemOf(name string) string {
	if i := strings.Index(name, "."); i >= 0 {
		return name[:i]
	}
	return name
}

// Run starts the watches and evaluates until ctx is done.
func (c *Controller) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	for _, ns := range c.served {
		wg.Add(1)
		go func(ns string) {
			defer wg.Done()
			c.readFirstPhase(ctx, ns)
		}(ns)
		for _, k := range kinds {
			wg.Add(1)
			go func(ns, kind string) {
				defer wg.Done()
				c.reflect(ctx, ns, kind)
			}(ns, k)
		}
	}
	defer func() {
		c.mu.Lock()
		for _, stop := range c.retries {
			stop()
		}
		c.mu.Unlock()
	}()
	for {
		k, ok := c.q.pop(ctx, c.idle)
		if !ok {
			wg.Wait()
			return ctx.Err()
		}
		c.evaluate(ctx, k)
	}
}

// idle runs when the queue is empty: if the platform namespace is loaded, the first pass is done.
func (c *Controller) idle() {
	c.mu.Lock()
	r := c.ready[c.platform]
	c.mu.Unlock()
	if r {
		c.readyFlag.Store(true)
	}
}

// reflect keeps the cache of one kind in one namespace: a list, then a watch from the list's version; a gone version means a new list.
func (c *Controller) reflect(ctx context.Context, ns, kind string) {
	r := resourceFor(kind)
	sleep := func(d time.Duration) {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-ctx.Done():
		case <-t.C:
		}
	}
	// again waits before the next list after a failed watch. A watch that fails soon after a list (less than one backoff) is a failure in a row: the
	// wait grows (watchBackoff), so a server that refuses every watch gets a list at most every backoff, the log one pair of lines for each list, and
	// the namespace is queued as often and no more. A 410 on a watch that worked for longer needs only a new list, so there is no wait then.
	var listed time.Time
	fails := 0
	again := func(err error) {
		if time.Since(listed) >= c.cfg.Backoff {
			fails = 0
			if errors.Is(err, kube.ErrGone) {
				return
			}
		}
		sleep(watchBackoff(c.cfg.Backoff, fails))
		fails++
	}
	for ctx.Err() == nil {
		items, rv, err := c.cfg.Kube.ListAll(ctx, r, ns, "", RegistryPageSize, listBound(c.cfg.Policy.Quota.MaxObjects(kind)))
		if err != nil {
			if ctx.Err() == nil {
				c.listFailed(skey{ns, kind}, err)
				sleep(c.cfg.Backoff)
			}
			continue
		}
		c.replace(skey{ns, kind}, items)
		listed = time.Now()
		// One state machine for each store: list (in sync), then watch from the last resourceVersion. How a watch ends tells what to do:
		//   - io.EOF is a clean end (the server's timeout, a normal close). The store stays in sync and the watch starts again from the last
		//     resourceVersion. If that start fails, it is a failure like any other, so a server that cannot be reached is seen at the next start.
		//   - A watch that has been open for WatchMax is closed by the controller and opened again in the same way, so a stream that stays open but
		//     delivers nothing cannot keep the cache stale for longer than that.
		//   - A failed start, an error event, a 410 or a broken stream (anything else) is a failure: the store is marked not in sync at once, nothing is
		//     evaluated from its namespace, and the loop goes back to a list after the wait that "again" decides.
		for ctx.Err() == nil {
			st, err := c.cfg.Kube.Watch(ctx, r, ns, rv)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				c.notInSync(skey{ns, kind}, "watch_failed", "the watch failed", err)
				again(err)
				break
			}
			c.inSync(skey{ns, kind})
			var end error
			var planned atomic.Bool
			done := make(chan struct{})
			go func() {
				t := time.NewTimer(c.cfg.WatchMax + rand.N(c.cfg.WatchMax/5+1))
				defer t.Stop()
				select {
				case <-ctx.Done():
					st.Close()
				case <-t.C:
					planned.Store(true)
					st.Close()
				case <-done:
				}
			}()
			for {
				e, err := st.Next()
				if err != nil {
					end = err
					break
				}
				if v := e.ResourceVersion(); v != "" {
					rv = v
				}
				switch e.Type {
				case "ADDED", "MODIFIED", "DELETED":
					c.apply(skey{ns, kind}, e.Type, e.Object)
				}
			}
			close(done)
			st.Close()
			if ctx.Err() != nil {
				return
			}
			if planned.Load() {
				continue
			}
			if !errors.Is(end, io.EOF) {
				c.notInSync(skey{ns, kind}, "watch_failed", "the watch failed", end)
				again(end)
				break
			}
			sleep(time.Second)
		}
	}
}

// watchBackoff is the wait before the next list after a failed watch: the backoff, twice and then three times the backoff for failures in a row.
func watchBackoff(base time.Duration, fails int) time.Duration {
	switch {
	case fails <= 0:
		return base
	case fails == 1:
		return 2 * base
	}
	return 3 * base
}

// listFailed marks the cache of one kind in one namespace not in sync after a failed list.
func (c *Controller) listFailed(sk skey, err error) {
	c.notInSync(sk, "list_failed", "the list failed", err)
}

// notInSync marks the cache of one kind in one namespace not in sync (a list or a watch failed), and nothing is evaluated from the namespace until a list
// succeeds (the platform namespace is read by every other namespace's decisions, so its failure stops them all). It is logged when the state changes, not on
// every retry.
func (c *Controller) notInSync(sk skey, outcome, what string, err error) {
	c.mu.Lock()
	c.gen++
	st := c.stores[sk]
	was := st.failing
	st.failing, st.synced = true, false
	if sk.NS == c.platform {
		for ns := range c.ready {
			c.ready[ns] = false
		}
	} else {
		c.ready[sk.NS] = false
	}
	c.mu.Unlock()
	if !was {
		c.cfg.Log.Warn("registry cache not in sync: "+what+", nothing is evaluated from this namespace until a list succeeds", "outcome", outcome, "kind", sk.Kind, "namespace", sk.NS, "err", err)
	} else {
		c.cfg.Log.Debug("registry cache still not in sync", "outcome", outcome, "kind", sk.Kind, "namespace", sk.NS, "err", err)
	}
}

// replace sets the cache to a full list: what changed against the old content is handled like an event. The store is not in sync before its watch is open.
func (c *Controller) replace(sk skey, items []kube.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stores[sk]
	seen := map[string]bool{}
	for _, o := range items {
		seen[kube.Meta(o).String("name")] = true
		c.applyLocked(sk, "MODIFIED", o)
	}
	for name := range st.objs {
		if !seen[name] {
			c.applyLocked(sk, "DELETED", kube.Object{"metadata": map[string]any{"name": name}})
		}
	}
}

// inSync marks a store in sync once its watch is open on the list that was just read: a list alone is not enough, because a watch that cannot start
// leaves the cache without events. It is the one place that returns a store to in sync, and then the objects of the namespace are queued.
func (c *Controller) inSync(sk skey) {
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stores[sk]
	c.gen++
	st.synced = true
	if c.nsSynced(sk.NS) && !c.phaseRead[sk.NS] {
		select {
		case c.phaseKick[sk.NS] <- struct{}{}: // the first read of the phase starts only after the lists
		default:
		}
	}
	if st.failing {
		st.failing = false
		c.cfg.Log.Info("registry cache in sync again", "outcome", "list_recovered", "kind", sk.Kind, "namespace", sk.NS)
	}
	c.checkReady()
}

func (c *Controller) apply(sk skey, typ string, o kube.Object) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.applyLocked(sk, typ, o)
}

// checkReady queues the first full pass of every namespace whose caches are in sync, once the platform namespace's caches are in sync too: a
// missing Retired approval in the platform namespace could not be seen by the logic before. Callers hold c.mu.
func (c *Controller) checkReady() {
	if !c.nsLoaded(c.platform) {
		return
	}
	for _, ns := range c.served {
		if !c.ready[ns] && c.nsLoaded(ns) {
			c.ready[ns] = true
			c.enqueueAll(ns)
			c.q.poke() // a namespace with nothing in it queues nothing: the worker still has to see that the first pass is done
		}
	}
}

// enqueueAll queues every item of a namespace. It runs once per namespace at start (and again when a date of the policy passes). Callers hold c.mu.
func (c *Controller) enqueueAll(ns string) {
	for _, k := range []string{api.ToolServerKind, api.ToolProfileKind} {
		for name := range c.stores[skey{ns, k}].objs {
			c.q.add(Key{ns, k, name})
		}
	}
	for _, vk := range []string{api.ToolServerVersionKind, api.ToolProfileVersionKind} {
		for name := range c.stores[skey{ns, vk}].objs {
			c.q.add(Key{ns, itemKindOf(vk), itemOf(name)})
		}
	}
	for name, o := range c.stores[skey{ns, api.RegistryApprovalKind}].objs {
		c.q.add(approvalKey(ns, name, specOfApproval(o)))
	}
}

func specOfApproval(o *obj) api.RegistryApprovalSpec {
	var s api.RegistryApprovalSpec
	if o != nil && len(o.Spec) > 0 {
		_ = json.Unmarshal(o.Spec, &s)
	}
	return s
}

// approvalKey is the item an approval is evaluated with: the item of the version it names, or the approval itself when it names no version kind.
func approvalKey(ns, name string, s api.RegistryApprovalSpec) Key {
	if ik := itemKindOf(s.Subject.Kind); ik != "" {
		return Key{ns, ik, itemOf(s.Subject.Name)}
	}
	return Key{ns, api.RegistryApprovalKind, name}
}

// applyLocked updates the cache and the indexes for one object and queues what the change touches.
func (c *Controller) applyLocked(sk skey, typ string, o kube.Object) {
	c.gen++
	st := c.stores[sk]
	name := kube.Meta(o).String("name")
	old := st.objs[name]
	var cur *obj
	if typ == "DELETED" {
		delete(st.objs, name)
	} else {
		cur = toObj(o)
		st.objs[name] = cur
	}
	// A deletion counter for the namespace (see phase.go): the caches lost an object, or an object began to be deleted.
	if (old != nil && cur == nil) || (cur != nil && cur.Deleting && (old == nil || !old.Deleting)) {
		c.dels[sk.NS]++
	}
	changed := old == nil || cur == nil || !bytes.Equal(old.Spec, cur.Spec) || old.Deleting != cur.Deleting
	if !changed {
		// only the status (or the metadata) differs. Our own write comes back as an event with the status we wrote: nothing to do. Anything else
		// (somebody else edited a status) is recomputed, never trusted.
		if h, ok := c.desired[okey{sk.NS, sk.Kind, name}]; ok && cur != nil && sha256.Sum256(statusBytes(cur)) != h {
			c.touch(sk, name, cur)
		}
		return
	}
	switch sk.Kind {
	case api.ToolServerKind, api.ToolProfileKind:
		c.enqueue(Key{sk.NS, sk.Kind, name})
	case api.ToolServerVersionKind, api.ToolProfileVersionKind:
		ik := itemKindOf(sk.Kind)
		k := Key{sk.NS, ik, itemOf(name)}
		set := c.versionsByItem[k]
		switch {
		case cur == nil:
			delete(set, name)
			if len(set) == 0 {
				delete(c.versionsByItem, k)
			}
			delete(c.desired, okey{sk.NS, sk.Kind, name})
			delete(c.lastState, okey{sk.NS, sk.Kind, name})
			delete(c.retiredSeen, okey{sk.NS, sk.Kind, name})
		default:
			if set == nil {
				set = map[string]struct{}{}
				c.versionsByItem[k] = set
			}
			set[name] = struct{}{}
		}
		c.enqueue(k)
		if sk.Kind == api.ToolProfileVersionKind {
			c.updatePins(vkey{sk.NS, name}, cur)
		}
	case api.RegistryApprovalKind:
		if old != nil {
			c.unindexApproval(sk.NS, name, specOfApproval(old))
		}
		if cur != nil {
			s := specOfApproval(cur)
			c.indexApproval(sk.NS, name, s)
			c.enqueue(approvalKey(sk.NS, name, s))
		}
		if old != nil {
			c.enqueue(approvalKey(sk.NS, name, specOfApproval(old)))
		}
		if cur == nil {
			delete(c.desired, okey{sk.NS, sk.Kind, name})
		}
	}
}

// touch queues the evaluation that rewrites the status of an object whose status somebody else changed.
func (c *Controller) touch(sk skey, name string, cur *obj) {
	switch sk.Kind {
	case api.ToolServerKind, api.ToolProfileKind:
		c.enqueue(Key{sk.NS, sk.Kind, name})
	case api.ToolServerVersionKind, api.ToolProfileVersionKind:
		c.enqueue(Key{sk.NS, itemKindOf(sk.Kind), itemOf(name)})
	case api.RegistryApprovalKind:
		c.enqueue(approvalKey(sk.NS, name, specOfApproval(cur)))
	}
}

// enqueue queues a key once its namespace is ready (the first full pass queues everything before that). Callers hold c.mu.
func (c *Controller) enqueue(k Key) {
	if c.ready[k.NS] {
		c.q.add(k)
	}
}

func (c *Controller) indexApproval(ns, name string, s api.RegistryApprovalSpec) {
	sj := subj{ns, s.Subject.Kind, s.Subject.Name}
	if c.appsBySubject[sj] == nil {
		c.appsBySubject[sj] = map[string]struct{}{}
	}
	c.appsBySubject[sj][name] = struct{}{}
	if ik := itemKindOf(sj.Kind); ik != "" {
		k := Key{ns, ik, itemOf(sj.Name)}
		if c.subjectsByItem[k] == nil {
			c.subjectsByItem[k] = map[subj]struct{}{}
		}
		c.subjectsByItem[k][sj] = struct{}{}
	}
}

func (c *Controller) unindexApproval(ns, name string, s api.RegistryApprovalSpec) {
	sj := subj{ns, s.Subject.Kind, s.Subject.Name}
	delete(c.appsBySubject[sj], name)
	if len(c.appsBySubject[sj]) == 0 {
		delete(c.appsBySubject, sj)
		if ik := itemKindOf(sj.Kind); ik != "" {
			k := Key{ns, ik, itemOf(sj.Name)}
			delete(c.subjectsByItem[k], sj)
			if len(c.subjectsByItem[k]) == 0 {
				delete(c.subjectsByItem, k)
			}
		}
	}
}

// updatePins keeps the index from a server version to the profile versions that pin it, and queues the server items whose usedBy count changed.
func (c *Controller) updatePins(v vkey, cur *obj) {
	var next []registry.ServerKey
	if cur != nil {
		var s api.ToolProfileVersionSpec
		if json.Unmarshal(cur.Spec, &s) == nil {
			seen := map[registry.ServerKey]bool{}
			for _, p := range s.Servers {
				sk := registry.ServerKey{Namespace: p.ToolServerVersion.Namespace, Name: p.ToolServerVersion.Name}
				if !seen[sk] {
					seen[sk] = true
					next = append(next, sk)
				}
			}
		}
	}
	prev := c.pinsByVersion[v]
	for _, sk := range prev {
		delete(c.pinnedBy[sk], v)
		if len(c.pinnedBy[sk]) == 0 {
			delete(c.pinnedBy, sk)
		}
	}
	if len(next) == 0 {
		delete(c.pinsByVersion, v)
	} else {
		c.pinsByVersion[v] = next
	}
	for _, sk := range next {
		if c.pinnedBy[sk] == nil {
			c.pinnedBy[sk] = map[vkey]struct{}{}
		}
		c.pinnedBy[sk][v] = struct{}{}
	}
	for _, sk := range append(append([]registry.ServerKey(nil), prev...), next...) {
		c.enqueue(Key{sk.Namespace, api.ToolServerKind, itemOf(sk.Name)}) // its usedBy.profiles changes
	}
}

func statusBytes(o *obj) []byte {
	if len(o.Status) == 0 {
		return []byte("null")
	}
	return o.Status
}
