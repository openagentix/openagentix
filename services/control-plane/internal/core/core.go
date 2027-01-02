// Package core is the level-triggered reconcile loop. It validates a definition against the catalog and the policy, mints
// and registers the agent's gateway key, asks the Runtime adapter for the objects, writes them, prunes what is no longer
// wanted and reports conditions. It knows the adapters only through the small interfaces below and never imports an
// adapter package (a test enforces it).
package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/keys"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/plan"
	"github.com/openagentix/openagentix/services/control-plane/internal/policy"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// Runtime turns a plan into the objects of an agent runtime and reports on them.
type Runtime interface {
	Name() string
	// OwnedKinds lists the endpoints the core lists by label to prune what is no longer wanted.
	OwnedKinds() []kube.Resource
	// KeyDataKey is the data key under which the key Secret holds the key (the runtime reads it from there).
	KeyDataKey() string
	// Desired returns the objects of a plan. A suspended plan omits what makes the agent take work (it has no suspend
	// switch of its own to set, see the adapter).
	Desired(p plan.Plan) ([]kube.Manifest, error)
	Ref(p plan.Plan) api.ObjectRef
	// Endpoint says where the agent is callable; nil when the platform advertises no route.
	Endpoint(p plan.Plan) *api.Endpoint
	// Readiness reports on the running agent with one of the documented Ready reasons (api.ReasonsFor).
	Readiness(ctx context.Context, p plan.Plan) (plan.Readiness, error)
	// Capabilities is what the runtime can do; "unknown" where the adapter could not verify.
	Capabilities() api.Capabilities
}

// workloadRuntime is optional on a Runtime: a runtime that writes its objects to a namespace of its own (not the definition's)
// says which. Its objects cannot carry an owner reference to the definition, so the core finds and removes them by label.
type workloadRuntime interface {
	WorkloadNamespace() string
}

// toolsRuntime is optional on a Runtime: a runtime that can say whether the profile's tool server offers the declared tools. The
// core then reports the informational condition ToolsAvailable; a runtime without it has no such condition.
type toolsRuntime interface {
	ToolsAvailability(ctx context.Context, p plan.Plan) (plan.ToolState, error)
}

// toolServerReader is optional on the tools adapter (Config.Tools): it reads the profile's own tool server (backend is the opaque
// reference of the profile) and says whether it is ready. The bool is false when it has no source for that backend. The state is
// reported like the runtime's (plan.ToolState); the core decides which one wins.
type toolServerReader interface {
	ToolServerState(ctx context.Context, backend string) (plan.ToolState, bool, error)
}

// Routes is the list of agents the A2A gate sends to the container runtime. nil in Config means the feature is off.
type Routes interface {
	// Ensure lists the agent ("namespace/name"); Remove drops it; Sync makes the list exactly keep.
	Ensure(ctx context.Context, ref string) error
	Remove(ctx context.Context, ref string) error
	Sync(ctx context.Context, keep []string) error
}

// ModelGateway registers the hash of an agent's key under a gateway user.
type ModelGateway interface {
	Name() string
	keys.Registry
	// Entries returns what is registered for every user (an empty hash for an entry that is present but unusable).
	Entries(ctx context.Context) (map[string]keys.Entry, error)
	Unregister(ctx context.Context, user string) error
}

// Kube is the part of the REST client the core uses.
type Kube interface {
	Get(ctx context.Context, r kube.Resource, ns, name string) (kube.Object, error)
	List(ctx context.Context, r kube.Resource, ns, selector string) ([]kube.Object, string, error)
	Watch(ctx context.Context, r kube.Resource, ns, rv string) (*kube.Stream, error)
	Apply(ctx context.Context, r kube.Resource, ns, name string, obj kube.Object) error
	PatchMerge(ctx context.Context, r kube.Resource, ns, name, sub string, patch kube.Object) error
	Update(ctx context.Context, r kube.Resource, ns, name string, obj kube.Object) (kube.Object, error)
	Delete(ctx context.Context, r kube.Resource, ns, name string) error
}

var definitions = kube.Resource{Group: api.Group, Version: api.Version, Plural: api.Plural, Kind: api.Kind, Namespaced: true}

// Definitions is the endpoint of AgentDefinition, for callers that build a client.
func Definitions() kube.Resource { return definitions }

// The CRD's limits on status text (crd/agentdefinition.yaml).
const (
	maxReasonRunes  = 64
	maxMessageRunes = 1024
)

type Config struct {
	Namespace string // the namespace listed and watched; every rule and every object name is scoped to the definition's own
	Catalog   *catalog.Catalog
	Policy    *catalog.Policy
	Kube      Kube
	Secrets   keys.Secrets
	// Runtime is the runtime of type builtin. Runtimes holds one per runtime type (spec.runtime.type); nil means {builtin: Runtime}.
	Runtime  Runtime
	Runtimes map[string]Runtime
	// Routes is the gate's route list for container agents; nil when there is none.
	Routes  Routes
	Gateway ModelGateway
	Tools   catalog.ToolResolver
	Log     *slog.Logger
	Now     func() time.Time
	Mint    func() (string, error)
	Resync  time.Duration // full pass at least this often (60 s)
	Backoff time.Duration // first retry delay of a definition that failed or is not ready; doubles per failure up to 30 times this
	// MinInterval is the shortest time between the starts of two passes of Run (1 s), however many events arrive.
	MinInterval time.Duration
	// MinRecreateInterval is the shortest time between two creations of one definition's runtime agent (2 minutes): a suspend
	// and resume loop must not thrash the runtime's snapshots. A resume inside the interval waits (Ready=False, ResumeDelayed).
	MinRecreateInterval time.Duration
	// WatchOpenTimeout bounds opening the watch (30 s); the resync timer runs independently of it.
	WatchOpenTimeout time.Duration
	// Registry resolves spec.toolProfileRef (ADR 0033 Amendment 10). nil: the registry is off, and a definition that names toolProfileRef is refused as before.
	Registry RegistryLinker
	// StatusGap is the shortest time between two status patches of a pass that a registry event started (1/controlPlane.registry.agentStatusRate). 0 is no pacing.
	StatusGap time.Duration
}

type Controller struct {
	cfg  Config
	mu   sync.Mutex // one reconcile at a time; also guards ps
	ps   *passState
	smu  sync.Mutex // guards seen, seenLabels, last and fails
	seen map[string]int64
	// seenLabels is the team and project label of each definition at the last pass: a change of either starts a pass too
	// (they reach the gateway entry and the objects, but they do not change the generation)
	seenLabels map[string]string
	last       map[string]string
	fails      map[string]*failure
	ready      atomic.Bool
	// routeSet is the set of definitions (defKey) whose status says a container agent runs: what the gate's route list must hold.
	// It is seeded from the statuses at list time and updated as each definition is handled, under smu.
	routeSet map[string]bool
	// dirty is the set of definitions that a registry event woke (defKey), wakeCh tells Run, and linked is the set the linker knows (so that a deleted definition is
	// forgotten). targeted is true while a pass over the woken definitions runs; pmu guards lastPatch, the time of the last patch of such a pass.
	dirty     map[string]bool
	wakeCh    chan struct{}
	linked    map[string]bool
	targeted  bool
	pmu       sync.Mutex
	lastPatch time.Time
}

func (c *Controller) noteRoute(key string, want bool) {
	c.smu.Lock()
	defer c.smu.Unlock()
	if want {
		c.routeSet[key] = true
	} else {
		delete(c.routeSet, key)
	}
}

// failure is the retry state of one definition.
type failure struct {
	gen  int64
	n    int
	next time.Time
}

// passState is what one pass reads once: the gateway's key entries.
type passState struct {
	resolved map[string]bool // the definitions that the registry linker gave an answer in this pass (ADR 0033 Amendment 10, point 12)
	loaded   bool
	entries  map[string]keys.Entry
	err      error
}

// New builds a controller; zero Config fields get defaults.
func New(cfg Config) *Controller {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Mint == nil {
		cfg.Mint = keys.Mint
	}
	if cfg.Resync <= 0 {
		cfg.Resync = 60 * time.Second
	}
	if cfg.Backoff <= 0 {
		cfg.Backoff = 10 * time.Second
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = time.Second
	}
	if cfg.MinRecreateInterval <= 0 {
		cfg.MinRecreateInterval = 2 * time.Minute
	}
	if cfg.WatchOpenTimeout <= 0 {
		cfg.WatchOpenTimeout = 30 * time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.NewJSONHandler(discard{}, nil))
	}
	rts := map[string]Runtime{}
	for k, v := range cfg.Runtimes {
		rts[k] = v
	}
	if _, ok := rts[api.RuntimeBuiltin]; !ok && cfg.Runtime != nil {
		rts[api.RuntimeBuiltin] = cfg.Runtime
	}
	cfg.Runtimes = rts
	if cfg.Runtime == nil {
		cfg.Runtime = rts[api.RuntimeBuiltin]
	}
	return &Controller{cfg: cfg, seen: map[string]int64{}, seenLabels: map[string]string{}, last: map[string]string{}, fails: map[string]*failure{}, routeSet: map[string]bool{}, wakeCh: make(chan struct{}, 1), linked: map[string]bool{}}
}

// runtimeFor is the runtime of a type; unknown is an error (the plan cannot be rendered).
func (c *Controller) runtimeFor(t string) (Runtime, error) {
	if t == "" {
		t = api.RuntimeBuiltin
	}
	if r, ok := c.cfg.Runtimes[t]; ok && r != nil {
		return r, nil
	}
	return nil, fmt.Errorf("no runtime adapter is configured for runtime type %q", t)
}

// rt is runtimeFor for code that runs after the plan was rendered (so the type is known); it falls back to builtin.
func (c *Controller) rt(t string) Runtime {
	if r, err := c.runtimeFor(t); err == nil {
		return r
	}
	return c.cfg.Runtimes[api.RuntimeBuiltin]
}

// workloadNS is the namespace a runtime type writes to when it is not the definition's ("" otherwise).
func (c *Controller) workloadNS(t string) string {
	if w, ok := c.rt(t).(workloadRuntime); ok {
		return w.WorkloadNamespace()
	}
	return ""
}

// ns returns where a manifest goes.
func manifestNS(m kube.Manifest, def string) string {
	if m.Namespace != "" {
		return m.Namespace
	}
	return def
}

// specType is the runtime type of an applied spec (a JSON string from status.controller.appliedSpec); "" when there is none.
func specType(applied string) string {
	if applied == "" {
		return ""
	}
	var s api.Spec
	if json.Unmarshal([]byte(applied), &s) != nil {
		return ""
	}
	return s.RuntimeType()
}

// routeWanted says whether the status shows a container agent that runs, so the gate must route to it.
func routeWanted(st api.Status) bool {
	return st.AgentRef != nil && specType(st.Controller.AppliedSpec) == api.RuntimeContainer
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// Ready reports whether the first full pass succeeded.
func (c *Controller) Ready() bool { return c.ready.Load() }

// ---- loop ----

// Run lists, reconciles, then watches; any change to a definition's spec, a new or a deleted definition, a 410 Gone, an
// error or the resync timer starts the next pass. Passes start at least MinInterval apart. It returns when ctx is done.
func (c *Controller) Run(ctx context.Context) error {
	var lastStart, lastFull time.Time
	var only map[string]bool // the woken definitions when the last wait ended by a registry event; nil for a full pass
	if c.cfg.Registry != nil {
		c.cfg.Registry.SetWake(c.Wake)
	}
	for ctx.Err() == nil {
		if !lastStart.IsZero() {
			if wait := c.cfg.MinInterval - time.Since(lastStart); wait > 0 {
				sleep(ctx, wait)
				continue
			}
		}
		lastStart = time.Now()
		if only == nil {
			lastFull = lastStart
			c.takeDirty() // a full pass looks at everything
		} else {
			only = mergeDirty(only, c.takeDirty())
		}
		rv, err := c.reconcileSet(ctx, true, only)
		if rv == "" {
			c.cfg.Log.Error("list failed", "outcome", "list_failed", "err", err)
			sleep(ctx, c.cfg.Backoff)
			continue
		}
		if err != nil {
			c.cfg.Log.Error("pass finished with errors", "outcome", "retry", "err", err)
		}
		c.ready.Store(true)
		wait := max(c.cfg.Resync-time.Since(lastFull), 0) // the resync is measured from the last full pass: a run of registry events cannot postpone it
		if at, ok := c.nextRetry(); ok {
			wait = min(wait, max(time.Until(at), 0))
		}
		if c.watch(ctx, rv, wait) {
			if only = c.takeDirty(); len(only) == 0 {
				only = nil
			}
		} else {
			only = nil
		}
	}
	return ctx.Err()
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}

// watch waits for something worth a new pass. The resync timer and the open deadline both run while the watch is being
// opened, so a hung open ends in a new pass.
func (c *Controller) watch(ctx context.Context, rv string, wait time.Duration) (woken bool) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	started := time.Now()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	openTimer := time.NewTimer(c.cfg.WatchOpenTimeout)
	defer openTimer.Stop()

	type opened struct {
		st  *kube.Stream
		err error
	}
	oc := make(chan opened) // unbuffered: an open that finishes after we left closes its own stream
	go func() {
		st, err := c.cfg.Kube.Watch(wctx, definitions, c.cfg.Namespace, rv)
		select {
		case oc <- opened{st, err}:
		case <-wctx.Done():
			if st != nil {
				st.Close()
			}
		}
	}()
	var st *kube.Stream
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		return
	case <-openTimer.C:
		c.cfg.Log.Warn("watch open timed out", "outcome", "watch_failed")
		return
	case <-c.wakeCh:
		return true
	case o := <-oc:
		if o.err != nil {
			if !errors.Is(o.err, kube.ErrGone) {
				c.cfg.Log.Warn("watch failed", "outcome", "watch_failed", "err", o.err)
				sleep(ctx, c.cfg.Backoff)
			}
			return
		}
		st = o.st
	}
	defer st.Close()
	evs := make(chan kube.Event)
	errc := make(chan error, 1)
	go func() {
		for {
			e, err := st.Next()
			if err != nil {
				errc <- err
				return
			}
			select {
			case evs <- e:
			case <-wctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-c.wakeCh:
			return true
		case e := <-evs:
			if c.relevant(e) {
				return
			}
		case err := <-errc:
			if ctx.Err() == nil && !errors.Is(err, kube.ErrGone) {
				c.cfg.Log.Debug("watch ended", "err", err)
			}
			if time.Since(started) < c.cfg.Backoff {
				sleep(ctx, c.cfg.Backoff)
			}
			return
		}
	}
}

// relevant filters out the events of the controller's own writes (status, finalizer): only a new definition, a changed
// spec (generation), a changed team or project label or a requested deletion starts a pass.
func (c *Controller) relevant(e kube.Event) bool {
	if e.Type != "ADDED" && e.Type != "MODIFIED" {
		return false
	}
	m := kube.Meta(e.Object)
	if m.String("deletionTimestamp") != "" {
		return true
	}
	g, _ := m["generation"].(float64)
	c.smu.Lock()
	defer c.smu.Unlock()
	k := defKey(m.String("namespace"), m.String("name"))
	old, ok := c.seen[k]
	return !ok || old != int64(g) || c.seenLabels[k] != labelsKey(m)
}

// labelsKey is the team and project label of an object's metadata as one string, "" when it has neither.
func labelsKey(meta kube.Object) string {
	l, _ := meta["labels"].(map[string]any)
	team, _ := l[api.LabelTeam].(string)
	project, _ := l[api.LabelProject].(string)
	if team == "" && project == "" {
		return ""
	}
	return team + "\x00" + project
}

// defKey identifies a definition in the controller's own maps: names are only unique within a namespace.
func defKey(ns, name string) string { return ns + "/" + name }

// ---- per-definition retry ----

const maxBackoffFactor = 30

// noteFailure records a failed or unfinished definition. exponential: errors double the delay per failure up to
// maxBackoffFactor times the base; an unfinished rollout (not ready yet) retries at the base interval.
func (c *Controller) noteFailure(name string, gen int64, exponential bool) {
	c.smu.Lock()
	defer c.smu.Unlock()
	f := c.fails[name]
	if f == nil || f.gen != gen {
		f = &failure{gen: gen}
		c.fails[name] = f
	}
	f.n++
	d := c.cfg.Backoff
	if exponential {
		for i := 1; i < f.n && d < maxBackoffFactor*c.cfg.Backoff; i++ {
			d *= 2
		}
		d = min(d, maxBackoffFactor*c.cfg.Backoff)
	}
	f.next = time.Now().Add(d)
}

func (c *Controller) clearFailure(name string) {
	c.smu.Lock()
	delete(c.fails, name)
	c.smu.Unlock()
}

// backingOff reports whether the definition failed at this generation and its next attempt is not due.
func (c *Controller) backingOff(name string, gen int64) bool {
	c.smu.Lock()
	defer c.smu.Unlock()
	f := c.fails[name]
	return f != nil && f.gen == gen && time.Now().Before(f.next)
}

func (c *Controller) nextRetry() (time.Time, bool) {
	c.smu.Lock()
	defer c.smu.Unlock()
	var at time.Time
	for _, f := range c.fails {
		if at.IsZero() || f.next.Before(at) {
			at = f.next
		}
	}
	return at, !at.IsZero()
}

func (c *Controller) forget(name string) {
	c.smu.Lock()
	delete(c.last, name)
	delete(c.fails, name)
	delete(c.seen, name)
	delete(c.seenLabels, name)
	c.smu.Unlock()
}

// ---- one pass ----

// ReconcileAll lists the definitions and reconciles each, one at a time, without the per-definition backoff of Run. It
// returns an error only for failures that are not already reported in a definition's status (for example a finalizer
// that could not be removed).
func (c *Controller) ReconcileAll(ctx context.Context) error {
	_, err := c.reconcile(ctx, false)
	return err
}

type item struct {
	d           *api.AgentDefinition
	raw         kube.Object
	wasAccepted bool
	// running: objects of this definition exist (an applied spec is on record, or Applied is True). It holds a place under
	// maxAgents even when its latest edit is refused and only the previous generation runs.
	running bool
}

// runs reports whether the last status says objects of this definition run.
func runs(st api.Status) bool {
	return st.Controller.AppliedSpec != "" || st.Condition(api.CondApplied).Status == "True"
}

func (c *Controller) reconcile(ctx context.Context, honourBackoff bool) (string, error) {
	return c.reconcileSet(ctx, honourBackoff, nil)
}

func mergeDirty(a, b map[string]bool) map[string]bool {
	for k := range b {
		a[k] = true
	}
	return a
}

// reconcileSet is reconcile over every definition, or, when only is not nil, over the definitions in it. A pass over some definitions still lists them all (one
// list: the places under maxAgents are counted from it), handles only those named, and does not sweep the gateway or the route list, which are duties of a full
// pass. Its status patches are paced (Config.StatusGap).
func (c *Controller) reconcileSet(ctx context.Context, honourBackoff bool, only map[string]bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.targeted = only != nil
	defer func() { c.targeted = false }()
	c.ps = &passState{}
	defer func() { c.ps = nil }()
	raws, rv, err := c.cfg.Kube.List(ctx, definitions, c.cfg.Namespace, "")
	if err != nil {
		if c.cfg.Registry != nil {
			c.cfg.Registry.NeedsKnown(false) // the definitions cannot be listed: what the agents need is not known
		}
		return "", err
	}
	complete := true           // every definition that names a tool profile (by its spec or its applied spec) is handled and gets an answer in this pass
	live := map[string]bool{}  // by defKey
	users := map[string]bool{} // gateway user ids of every listed definition
	seen := map[string]int64{}
	seenLabels := map[string]string{}
	routes := map[string]bool{} // by defKey: the status says a container agent runs
	var items []item
	for _, raw := range raws {
		name, ns := kube.Meta(raw).String("name"), kube.Meta(raw).String("namespace")
		live[defKey(ns, name)] = true
		users[plan.GatewayUser(ns, name)] = true
		g, _ := kube.Meta(raw)["generation"].(float64)
		seen[defKey(ns, name)] = int64(g)
		seenLabels[defKey(ns, name)] = labelsKey(kube.Meta(raw))
		d, err := api.FromObject(raw)
		if err != nil {
			c.cfg.Log.Warn("skipping an object that is not a valid AgentDefinition", "outcome", "undecodable", "agent", name, "err", err)
			complete = false // it may name a tool profile: what it needs is not known
			continue
		}
		items = append(items, item{d: d, raw: raw, wasAccepted: d.Status.Condition(api.CondAccepted).Status == "True", running: runs(d.Status)})
		routes[defKey(ns, name)] = !d.Deleting() && routeWanted(d.Status)
	}
	c.smu.Lock()
	c.routeSet = map[string]bool{}
	for k, v := range routes {
		if v {
			c.routeSet[k] = true
		}
	}
	c.smu.Unlock()
	// Order: definitions that run come first (a definition whose edit is refused but whose previous generation runs still holds
	// its place), then those that are accepted now, so a definition that is fixed later or created later never displaces one
	// that already holds a place under maxAgents; then oldest first, by name for equal times.
	slices.SortStableFunc(items, func(a, b item) int {
		if a.running != b.running {
			if a.running {
				return -1
			}
			return 1
		}
		if a.wasAccepted != b.wasAccepted {
			if a.wasAccepted {
				return -1
			}
			return 1
		}
		if x := strings.Compare(a.d.Metadata.CreationTimestamp, b.d.Metadata.CreationTimestamp); x != 0 {
			return x
		}
		if x := strings.Compare(a.d.Metadata.Namespace, b.d.Metadata.Namespace); x != 0 {
			return x
		}
		return strings.Compare(a.d.Metadata.Name, b.d.Metadata.Name)
	})
	c.smu.Lock()
	c.seen, c.seenLabels = seen, seenLabels
	for n := range c.last {
		if !live[n] {
			delete(c.last, n)
		}
	}
	for n := range c.fails {
		if !live[n] {
			delete(c.fails, n)
		}
	}
	c.smu.Unlock()

	var errs []error
	// the definitions that hold a place so far in this pass (accepted, or refused with the previous generation still running),
	// by namespace: they count against maxAgents, which is per namespace
	earlier := map[string][]string{}
	earlierC := map[string]int{} // how many of them run the container runtime (policy.runtimes.container.maxAgents)
	holdsPlace := func(it item) {
		ns := it.d.Metadata.Namespace
		earlier[ns] = append(earlier[ns], it.d.Metadata.Name)
		t := it.d.Spec.RuntimeType()
		if it.running && it.d.Status.Controller.AppliedSpec != "" {
			t = specType(it.d.Status.Controller.AppliedSpec)
		}
		if t == api.RuntimeContainer {
			earlierC[ns]++
		}
	}
	for _, it := range items {
		d := it.d
		ns, key := d.Metadata.Namespace, defKey(d.Metadata.Namespace, d.Metadata.Name)
		if (only != nil && !only[key]) || (honourBackoff && only == nil && c.backingOff(key, d.Metadata.Generation)) {
			// not handled in this pass (it was not woken, or it waits for its retry): it holds its place as it did
			if (it.wasAccepted || it.running) && !d.Deleting() {
				holdsPlace(it)
			}
			continue
		}
		holds, err := c.safeOne(ctx, it.raw, d, earlier[ns], earlierC[ns])
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
			c.noteFailure(key, d.Metadata.Generation, true)
		}
		if holds {
			holdsPlace(it)
		}
	}
	if only != nil {
		return rv, errors.Join(errs...)
	}
	c.forgetLinks(live)
	if c.cfg.Registry != nil && complete {
		for _, it := range items {
			if namesToolProfile(it.d) && !it.d.Deleting() && !c.ps.resolved[defKey(it.d.Metadata.Namespace, it.d.Metadata.Name)] {
				complete = false
				break
			}
		}
		if complete {
			c.cfg.Registry.NeedsKnown(true)
		}
	}
	if c.cfg.Routes != nil {
		c.smu.Lock()
		keep := make([]string, 0, len(c.routeSet))
		for k := range c.routeSet {
			keep = append(keep, k)
		}
		c.smu.Unlock()
		slices.Sort(keep)
		if err := c.cfg.Routes.Sync(ctx, keep); err != nil {
			c.cfg.Log.Warn("route list sync failed", "outcome", "routes_sync_failed", "err", err)
		}
	}
	if err := c.sweep(ctx, users); err != nil {
		c.cfg.Log.Warn("gateway sweep failed", "outcome", "sweep_failed", "err", err)
	}
	return rv, errors.Join(errs...)
}

// safeOne keeps a panic in one definition's reconcile from stopping the others.
func (c *Controller) safeOne(ctx context.Context, raw kube.Object, d *api.AgentDefinition, earlier []string, earlierC int) (holds bool, err error) {
	defer func() {
		if r := recover(); r != nil {
			holds, err = false, fmt.Errorf("internal error: %v", r)
			c.cfg.Log.Error("reconcile panicked", "agent", d.Metadata.Name, "outcome", "panic", "err", fmt.Sprint(r))
		}
	}()
	return c.one(ctx, raw, d, earlier, earlierC)
}

// gatewayEntries reads the gateway's key entries once per pass.
func (c *Controller) gatewayEntries(ctx context.Context) (map[string]keys.Entry, error) {
	if !c.ps.loaded {
		c.ps.entries, c.ps.err = c.cfg.Gateway.Entries(ctx)
		c.ps.loaded = true
	}
	return c.ps.entries, c.ps.err
}

// sweep removes the entries of the key ConfigMap that belong to no listed definition. live holds the gateway user id
// (<namespace>.<name>) of every definition the list returned (decodable or not, deleting or not), so a definition created
// in this pass is never swept; the list was complete, or reconcile would have returned before. An entry of the previous
// format (the plain name, no dot) is nobody's user and goes too. An entry with another namespace's prefix belongs to a
// controller of that namespace and is left alone: there is ONE controller per gateway key ConfigMap (README), and the sweep
// only ever removes what this controller could have written.
func (c *Controller) sweep(ctx context.Context, live map[string]bool) error {
	entries, err := c.gatewayEntries(ctx)
	if err != nil {
		return err
	}
	var errs []error
	own := c.cfg.Namespace + "."
	for user := range entries {
		if live[user] {
			continue
		}
		if strings.Contains(user, ".") && !strings.HasPrefix(user, own) {
			continue // another namespace's entry
		}
		if err := c.cfg.Gateway.Unregister(ctx, user); err != nil {
			errs = append(errs, err)
			continue
		}
		delete(entries, user)
		c.cfg.Log.Info("removed an orphaned key entry", "agent", user, "outcome", "swept")
	}
	return errors.Join(errs...)
}

func selector(name string) string {
	return api.LabelDefinition + "=" + name + "," + api.LabelManagedBy + "=" + api.ManagedByValue
}

func (c *Controller) logOutcome(ns, name, outcome string, kv ...any) {
	c.smu.Lock()
	changed := c.last[defKey(ns, name)] != outcome
	c.last[defKey(ns, name)] = outcome
	c.smu.Unlock()
	lvl := slog.LevelDebug
	if changed {
		lvl = slog.LevelInfo
	}
	c.cfg.Log.Log(context.Background(), lvl, "reconciled", append([]any{"agent", name, "namespace", ns, "outcome", outcome}, kv...)...)
}

// clip cuts s to n characters on a character boundary and drops invalid UTF-8.
func clip(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func specJSON(s api.Spec) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// retry says how a pass ends.
type retry int

const (
	retryNone retry = iota // done: nothing to retry (ready, refused, name conflict until the spec changes)
	retryFlat              // unfinished, not failed (the runtime is not ready yet): base interval
	retryExp               // failed: exponential
)

// attempt is the state of one definition's pass.
type attempt struct {
	c       *Controller
	ctx     context.Context
	d       *api.AgentDefinition
	name    string
	ns      string
	key     string // defKey(ns, name)
	user    string // the gateway user id, <namespace>.<name>
	gen     int64
	now     string
	st      api.Status
	running bool // the last status says objects of this definition run
	// keptPrevious: the definition is refused and its previous generation keeps running (it holds a place under maxAgents)
	keptPrevious bool
	// delayedUntil is set when a resume falls inside MinRecreateInterval: the plan is then treated as suspended
	delayedUntil time.Time
	// starting: this pass creates the runtime agent (it was absent), recorded in status.controller.agentStartedAt
	starting bool
	// earlierC: how many container agents hold a place ahead of this definition in its namespace
	earlierC int
	// earlier: the definitions of the namespace that hold a place ahead of this one
	earlier []string
	// toolStop is the registry's answer when it stopped the profile tools of a running agent
	toolStop *registry.Resolution
}

// recreateDelay says whether creating the runtime agent now would come too soon after its last creation: only when the agent is
// absent (a suspended or delayed definition), was created before (agentStartedAt) and the interval has not passed.
func (a *attempt) recreateDelay() (time.Time, bool) {
	started, err := time.Parse(time.RFC3339, a.st.Controller.AgentStartedAt)
	if err != nil || a.st.AgentRef != nil {
		return time.Time{}, false
	}
	until := started.Add(a.c.cfg.MinRecreateInterval)
	return until, a.c.cfg.Now().Before(until)
}

// setGen sets a condition. Every reason the code passes here is a literal of the documented table (api.reasons), checked by
// a test that reads this file; a reason that comes from outside goes through setReadyFromRuntime.
func (a *attempt) setGen(t, status, reason, msg string, g int64) {
	a.st.SetCondition(api.Condition{Type: t, Status: status, Reason: clip(reason, maxReasonRunes), Message: clip(msg, maxMessageRunes)}, a.now, g)
}

func (a *attempt) set(t, status, reason, msg string) { a.setGen(t, status, reason, msg, a.gen) }

// setReadyFromRuntime sets Ready=False from what the runtime adapter reported. The adapter is meant to use a documented
// reason; one that is not is mapped to RuntimeNotReady with its own word in the message, so the table stays closed.
func (a *attempt) setReadyFromRuntime(rd plan.Readiness, g int64) {
	reason, msg := rd.Reason, rd.Message
	if !api.ValidReason(api.CondReady, reason) || reason == "Ready" {
		msg = strings.TrimSuffix(reason+": "+msg, ": ")
		reason = "RuntimeNotReady"
	}
	a.setGen(api.CondReady, "False", reason, msg, g)
}

func (a *attempt) unknownIfAbsent(t, reason string) {
	if a.st.Condition(t).Type == "" {
		a.set(t, "Unknown", reason, "")
	}
}

func (a *attempt) finish(outcome string, r retry, kv ...any) error {
	a.c.logOutcome(a.ns, a.name, outcome, kv...)
	a.c.noteRoute(a.key, routeWanted(a.st))
	a.c.pace(a.ctx)
	if err := a.c.patchStatus(a.ctx, a.d, a.st); err != nil {
		a.c.noteFailure(a.key, a.gen, true)
		return err
	}
	switch r {
	case retryNone:
		a.c.clearFailure(a.key)
	case retryFlat:
		a.c.noteFailure(a.key, a.gen, false)
	default:
		a.c.noteFailure(a.key, a.gen, true)
	}
	return nil
}

// transient reports a failed read. When something runs, the conditions keep their last known state and Synced says the
// pass could not complete; when nothing runs yet it returns false and the caller reports the failure as a condition.
func (a *attempt) transient(what string, err error) bool {
	if !a.running {
		return false
	}
	a.set(api.CondSynced, "False", "TransientError", what+": "+err.Error())
	return true
}

func (a *attempt) synced() {
	if a.st.Condition(api.CondSynced).Type != "" {
		a.set(api.CondSynced, "True", "Synced", "")
	}
}

func (c *Controller) one(ctx context.Context, raw kube.Object, d *api.AgentDefinition, earlier []string, earlierC int) (bool, error) {
	name, ns := d.Metadata.Name, d.Metadata.Namespace
	if d.Deleting() {
		return false, c.finalize(ctx, d)
	}
	if !d.HasFinalizer(api.FinalizerGatewayKey) {
		updated, err := c.addFinalizer(ctx, raw, ns, name)
		if err != nil {
			return false, fmt.Errorf("add finalizer: %w", err)
		}
		if nd, err := api.FromObject(updated); err == nil {
			d = nd
		}
	}
	a := &attempt{c: c, ctx: ctx, d: d, name: name, ns: ns, key: defKey(ns, name), user: plan.GatewayUser(ns, name),
		gen: d.Metadata.Generation, now: c.cfg.Now().UTC().Format(time.RFC3339), st: cloneStatus(d.Status)}
	a.st.ObservedGeneration = a.gen
	a.earlierC = earlierC
	// the capabilities are those of the definition's runtime; a type with no adapter reports the builtin runtime's
	caps := c.rt(d.Spec.RuntimeType()).Capabilities()
	a.st.Capabilities = &caps
	a.running = runs(a.st)

	// 1. accept or refuse
	a.earlier = earlier
	violations := policy.Validate(policy.Input{Def: d, Catalog: c.cfg.Catalog, Policy: c.cfg.Policy, Tools: c.cfg.Tools, Earlier: earlier, EarlierContainers: earlierC, RegistryRefs: c.registryOn()})
	if len(violations) > 0 {
		err := a.refused(violations, earlier)
		return a.keptPrevious, err // the previous generation still runs: the definition keeps its place
	}
	a.st.Violations = nil
	a.set(api.CondAccepted, "True", "Accepted", "")
	if d.Spec.ToolProfileRef == nil {
		if mode := c.stringGoverned(d); mode != stringNot {
			// a string toolProfile of a profile that the chart seeded goes through the registry (ADR 0033 Amendment 12)
			opts, end := a.stringStep(mode)
			if end != nil {
				return end.holds || a.keptPrevious, end.err
			}
			return true, a.apply(opts...)
		}
		a.st.RemoveCondition(api.CondRegistryCurrent)
		c.unlink(a.key)
		return true, a.apply()
	}
	opts, end := a.registryStep()
	if end != nil {
		return end.holds || a.keptPrevious, end.err
	}
	return true, a.apply(opts...)
}

// objectError says which object a write failed on.
type objectError struct {
	step, kind, name string
	err              error
}

func (e *objectError) Error() string { return e.err.Error() }

// writeObjects renders the plan, writes every object with server-side apply and prunes what the definition owns and no
// longer wants. The plan carries the key fingerprint the objects must show.
func (c *Controller) writeObjects(ctx context.Context, d *api.AgentDefinition, p plan.Plan, labels map[string]string, owner keys.OwnerRef) ([]string, *objectError) {
	rt, err := c.runtimeFor(p.RuntimeType)
	if err != nil {
		return nil, &objectError{step: "render", err: err}
	}
	ms, err := rt.Desired(p)
	if err != nil {
		return nil, &objectError{step: "render", err: err}
	}
	for _, m := range ms {
		if m.Namespace != "" && m.Namespace != p.Namespace {
			stampCross(m.Object, labels, d)
		} else {
			stamp(m.Object, labels, owner)
		}
	}
	keep := map[string]bool{}
	var names []string
	for _, m := range ms {
		n := kube.Meta(m.Object).String("name")
		ns := manifestNS(m, p.Namespace)
		if err := c.cfg.Kube.Apply(ctx, m.Resource, ns, n, m.Object); err != nil {
			return names, &objectError{step: "apply", kind: m.Resource.Kind, name: n, err: err}
		}
		keep[ns+"/"+m.Resource.Plural+"/"+n] = true
		names = append(names, m.Resource.Kind+"/"+n)
	}
	if _, err := c.prune(ctx, d, keep); err != nil {
		return names, &objectError{step: "prune", err: err}
	}
	return names, nil
}

func definitionLabels(name string, p plan.Plan) map[string]string {
	l := map[string]string{api.LabelManagedBy: api.ManagedByValue, api.LabelDefinition: name}
	if p.RuntimeType == api.RuntimeContainer {
		l[api.LabelDefinitionNamespace] = p.Namespace
	}
	for k, v := range p.Labels {
		l[k] = v
	}
	return l
}

// apply is the accepted path: render, check names, key, apply, prune, report.
func (a *attempt) apply(opts ...plan.Option) error {
	c, ctx, d, name := a.c, a.ctx, a.d, a.name
	p, err := plan.Build(d, c.cfg.Catalog, c.cfg.Tools, c.cfg.Policy, opts...)
	if err != nil {
		a.set(api.CondApplied, "False", "RenderFailed", err.Error())
		a.set(api.CondReady, "False", "NotApplied", "")
		return a.finish("render_failed", retryExp, "err", err)
	}
	owner := keys.OwnerRef{APIVersion: api.APIVersion, Kind: api.Kind, Name: name, UID: d.Metadata.UID}
	labels := definitionLabels(name, p)
	rt, err := c.runtimeFor(p.RuntimeType)
	if err != nil {
		a.set(api.CondApplied, "False", "RenderFailed", err.Error())
		a.set(api.CondReady, "False", "NotApplied", "")
		return a.finish("render_failed", retryExp, "err", err)
	}
	// where the key Secret goes: the definition's namespace (owned by it), or the runtime's workload namespace (no owner reference
	// can cross namespaces; the controller deletes it by name)
	keyNS, keyOwner, keyLabels := p.Namespace, owner, map[string]string{api.LabelManagedBy: api.ManagedByValue, api.LabelDefinition: name}
	if w := c.workloadNS(p.RuntimeType); w != "" {
		keyNS, keyOwner = w, keys.OwnerRef{}
		keyLabels[api.LabelDefinitionNamespace] = p.Namespace
	}
	// A change of runtime type moves the key Secret: the new one is made in the new namespace (nothing is "known" there), and the old
	// one is deleted by name once the new objects are applied.
	prevType := specType(a.st.Controller.AppliedSpec)
	switched := a.running && prevType != "" && prevType != p.RuntimeType
	// the objects are rendered once without the key fingerprint, to see their names for the name check
	manifests, err := rt.Desired(p)
	if err != nil {
		a.set(api.CondApplied, "False", "RenderFailed", err.Error())
		a.set(api.CondReady, "False", "NotApplied", "")
		return a.finish("render_failed", retryExp, "err", err)
	}

	// 2. name conflicts: an object with a target name that this definition does not own stops everything, before any write
	if conflict, err := c.conflicts(ctx, d, manifests); err != nil {
		if a.transient("check names", err) {
			return a.finish("transient", retryExp, "err", err)
		}
		a.set(api.CondApplied, "False", "CheckFailed", err.Error())
		a.set(api.CondReady, "False", "NotApplied", "")
		return a.finish("check_failed", retryExp, "err", err)
	} else if conflict != "" {
		a.unknownIfAbsent(api.CondKeyReady, "NotApplied")
		a.set(api.CondApplied, "False", "NameConflict", conflict+" already exists and is not owned by this definition; nothing was written")
		a.set(api.CondReady, "False", "NotApplied", "")
		return a.finish("name_conflict", retryNone, "object", conflict)
	}

	// 3. the key
	entries, err := c.gatewayEntries(ctx)
	if err != nil {
		if a.transient("read key registrations", err) {
			return a.finish("transient", retryExp, "err", err)
		}
		a.set(api.CondKeyReady, "False", "KeyFailed", err.Error())
		a.set(api.CondApplied, "False", "NotApplied", "waiting for the gateway key")
		a.set(api.CondReady, "False", "NotApplied", "")
		return a.finish("key_failed", retryExp, "secret", p.KeySecret, "err", err)
	}
	// A resume inside the minimum time between two creations of the runtime agent waits: the plan is treated as suspended
	// (agent absent, key cut) until the interval has passed.
	if !p.Suspended {
		if until, delayed := a.recreateDelay(); delayed {
			a.delayedUntil, p.Suspended = until, true
		}
	}
	known := ""
	if a.st.Controller.KeySecret == p.KeySecret && !switched {
		known = a.st.Controller.KeyFingerprint
	}
	reg := entries[p.GatewayUserID]
	// The previous controller registered the key under the plain name. With no entry under the new user id, such an entry is this
	// definition's key from before the upgrade (the key Secret has the same name): keys.Ensure moves its hash to the new user when
	// the Secret exists, instead of replacing a key that is in order. The old entry is swept at the end of the pass.
	adopted := false
	if old := entries[p.Name]; reg.Hash == "" && old.Hash != "" {
		reg, adopted = old, true
	}
	held := a.st.Controller.HeldKeyHash
	if !p.Suspended && held != "" && reg.Hash == "" {
		// resume: the hash that was held is registered again, so the same key works and no key is made
		if err := c.cfg.Gateway.Register(ctx, p.GatewayUserID, held, p.Labels, p.BudgetClass); err != nil {
			a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown}
			a.set(api.CondKeyReady, "False", "KeyFailed", err.Error())
			a.set(api.CondApplied, "False", "NotApplied", "waiting for the gateway key")
			a.set(api.CondReady, "False", "NotApplied", "")
			return a.finish("key_failed", retryExp, "secret", p.KeySecret, "err", err)
		}
		reg, adopted = keys.Entry{Hash: held, Labels: p.Labels, Class: p.BudgetClass}, false
		entries[p.GatewayUserID] = reg
		known = keys.Fingerprint(held)
	}
	var res keys.Result
	if p.Suspended && held != "" && reg.Hash == "" {
		// suspended and nothing registered: the key is the held one, nothing to make (a new key would replace a good one)
		res = keys.Result{Outcome: keys.Unchanged, Fingerprint: keys.Fingerprint(held), Hash: held}
	} else {
		res, err = keys.Ensure(ctx, keys.Params{
			Namespace: keyNS, SecretName: p.KeySecret, DataKey: rt.KeyDataKey(), User: p.GatewayUserID,
			Labels: keyLabels, Owner: keyOwner, Registered: reg.Hash, Known: known,
			EntryLabels: p.Labels, RegisteredLabels: reg.Labels, EntryClass: p.BudgetClass, RegisteredClass: reg.Class, Adopted: adopted, Hold: p.Suspended,
		}, c.cfg.Secrets, c.cfg.Gateway, c.cfg.Mint)
	}
	if err != nil {
		a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown}
		a.set(api.CondKeyReady, "False", "KeyFailed", err.Error())
		a.set(api.CondApplied, "False", "NotApplied", "waiting for the gateway key")
		a.set(api.CondReady, "False", "NotApplied", "")
		return a.finish("key_failed", retryExp, "secret", p.KeySecret, "err", err)
	}
	a.st.Controller.KeySecret, a.st.Controller.KeyFingerprint = p.KeySecret, res.Fingerprint
	if p.Suspended {
		a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown} // the entry is cut: the gateway holds no class for this agent
		// the hash is remembered first, the entry cut second: an interruption in between loses nothing
		if err := a.holdKey(p.GatewayUserID, res.Hash, entries); err != nil {
			a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown}
			a.set(api.CondKeyReady, "False", "KeyFailed", err.Error())
			a.set(api.CondApplied, "False", "NotApplied", "waiting for the gateway key")
			a.set(api.CondReady, "False", "NotApplied", "")
			return a.finish("key_failed", retryExp, "secret", p.KeySecret, "err", err)
		}
		a.set(api.CondKeyReady, "False", "KeySuspended", "Secret "+p.KeySecret+" exists; the gateway does not know its hash while the definition is suspended")
	} else {
		a.st.Controller.HeldKeyHash = ""
		a.st.Budget = &api.BudgetStatus{Class: cmp.Or(p.BudgetClass, api.BudgetDefault)}
		entries[p.GatewayUserID] = keys.Entry{Hash: res.Hash, Labels: p.Labels, Class: p.BudgetClass}
		a.set(api.CondKeyReady, "True", "KeyReady", "Secret "+p.KeySecret)
	}
	// the objects carry the fingerprint (they must roll when the key is replaced), so they are rendered again with it
	a.starting = !p.Suspended && a.st.AgentRef == nil

	// 4. apply, then prune
	p.KeyFingerprint = res.Fingerprint
	names, oe := c.writeObjects(ctx, d, p, labels, owner)
	if oe != nil {
		switch oe.step {
		case "render":
			a.set(api.CondApplied, "False", "RenderFailed", oe.Error())
			a.set(api.CondReady, "False", "NotApplied", "")
			return a.finish("render_failed", retryExp, "err", oe.err)
		case "apply":
			a.set(api.CondApplied, "False", "ApplyFailed", fmt.Sprintf("%s %s: %v", oe.kind, oe.name, oe.err))
			a.set(api.CondReady, "False", "NotApplied", "")
			return a.finish("apply_failed", retryExp, "kind", oe.kind, "object", oe.name, "err", oe.err)
		default:
			a.set(api.CondApplied, "False", "PruneFailed", oe.Error())
			a.set(api.CondReady, "False", "NotApplied", "")
			return a.finish("prune_failed", retryExp, "err", oe.err)
		}
	}
	if switched {
		// the key Secret of the old runtime type is in the old namespace: delete it by name (an owner reference does it only in the
		// definition's own namespace, and then only when the object goes)
		oldNS := p.Namespace
		if w := c.workloadNS(prevType); w != "" {
			oldNS = w
		}
		if oldNS != keyNS {
			if err := c.cfg.Secrets.Delete(ctx, oldNS, p.KeySecret); err != nil && !kube.IsNotFound(err) {
				a.set(api.CondApplied, "False", "PruneFailed", "delete the key Secret of the previous runtime: "+err.Error())
				a.set(api.CondReady, "False", "NotApplied", "")
				return a.finish("prune_failed", retryExp, "err", err)
			}
		}
		if prevType == api.RuntimeContainer && c.cfg.Routes != nil {
			if err := c.cfg.Routes.Remove(ctx, a.key); err != nil {
				a.set(api.CondApplied, "False", "PruneFailed", "route list: "+err.Error())
				a.set(api.CondReady, "False", "NotApplied", "")
				return a.finish("prune_failed", retryExp, "err", err)
			}
		}
	}
	a.set(api.CondApplied, "True", "Applied", "")
	a.setFacts(p)

	// 5. suspended: the objects stay, the agent takes no work
	if p.Suspended {
		a.st.Endpoint, a.st.AgentRef = nil, nil
		if !a.delayedUntil.IsZero() {
			a.set(api.CondReady, "False", "ResumeDelayed", fmt.Sprintf("resume is delayed until %s: the runtime agent is created at most once per %s; the key stays cut until then",
				a.delayedUntil.UTC().Format(time.RFC3339), c.cfg.MinRecreateInterval))
			a.synced()
			return a.finish("resume_delayed", retryFlat, "until", a.delayedUntil.UTC().Format(time.RFC3339), "objects", names)
		}
		a.set(api.CondReady, "False", "Suspended", a.suspendedBy(p))
		a.synced()
		return a.finish("suspended", retryNone, "objects", names)
	}

	// 5b. the gate's route list names a container agent BEFORE it can be Ready: Ready promises "callable at status.endpoint"
	if p.RuntimeType == api.RuntimeContainer && c.cfg.Routes != nil {
		if err := c.cfg.Routes.Ensure(ctx, a.key); err != nil {
			a.set(api.CondApplied, "False", "ApplyFailed", "route list: "+err.Error())
			a.set(api.CondReady, "False", "NotApplied", "")
			a.st.Controller.AppliedSpec = "" // not applied as far as the gate is concerned: no route is kept for it
			return a.finish("apply_failed", retryExp, "err", err)
		}
	}

	// 6. readiness. ToolsAvailable is informational: it never changes Ready (ADR 0007, Amendment 4).
	a.toolsCondition(rt, p)
	a.applyToolStop()
	rd, err := rt.Readiness(ctx, p)
	switch {
	case err != nil:
		if prev := a.st.Condition(api.CondReady); prev.Type != "" && a.running && prev.Reason != "NotApplied" && prev.Reason != "NotAccepted" && prev.Reason != "ReadinessUnknown" && prev.Reason != "Suspended" {
			a.transient("read readiness", err) // the last known Ready stays
			return a.finish("transient", retryExp, "objects", names, "err", err)
		}
		a.set(api.CondReady, "False", "ReadinessUnknown", err.Error())
		return a.finish("readiness_unknown", retryFlat, "objects", names, "err", err)
	case rd.Ready && a.st.Endpoint == nil:
		// Ready=True promises "callable at status.endpoint": with no endpoint the promise cannot be made
		a.set(api.CondReady, "False", "NoEndpoint", "the runtime reports the agent ready, but the platform advertises no endpoint (the A2A gate is off)")
		a.synced()
		return a.finish("no_endpoint", retryNone, "objects", names)
	case rd.Ready:
		a.set(api.CondReady, "True", "Ready", "")
		a.synced()
		return a.finish("ready", retryNone, "objects", names, "key", string(res.Outcome))
	default:
		a.setReadyFromRuntime(rd, a.gen)
		a.synced()
		return a.finish("not_ready", retryFlat, "reason", rd.Reason, "objects", names)
	}
}

// toolsCondition sets ToolsAvailable. Two sources, in this order (ADR 0007, Amendment 5): the tools adapter's own report on the
// profile's tool server (toolServerReader), and the runtime's report on the server object it keeps (toolsRuntime). A True or False
// from the first is the verdict. Unknown, no source and a failed read there fall through to the runtime, so the runtime's report is
// never lost. It schedules no retry: the resync is the cadence, and a missing tool is not a failure of the pass.
// No tools, or no source at all: no condition. A failed read, a state that is not True, False or Unknown and a reason outside the
// table are all Unknown (ToolsUnknown); the status is never a guess.
func (a *attempt) toolsCondition(rt Runtime, p plan.Plan) {
	tr, hasRuntime := rt.(toolsRuntime)
	sr, hasAdapter := a.c.cfg.Tools.(toolServerReader)
	if (!hasRuntime && !hasAdapter) || len(p.Tools) == 0 || p.ToolBackend == "" {
		a.st.RemoveCondition(api.CondToolsAvailable)
		return
	}
	var first plan.ToolState // the tools adapter's Unknown, kept in case the runtime has no report
	var haveFirst bool
	if hasAdapter {
		ts, ok, err := sr.ToolServerState(a.ctx, p.ToolBackend)
		switch {
		case err != nil:
			a.c.cfg.Log.Warn("could not read the tool server of the profile", "agent", a.name, "outcome", "tools_unknown", "err", err)
			first, haveFirst = plan.ToolState{Status: "Unknown", Reason: "ToolsUnknown", Message: "the report on the tool server could not be read"}, true
		case ok:
			if !validToolState(ts) {
				a.c.cfg.Log.Warn("the tool server report was not understood", "agent", a.name, "outcome", "tools_unknown", "reason", ts.Reason, "status", ts.Status)
				a.set(api.CondToolsAvailable, "Unknown", "ToolsUnknown", "the report on the tool server was not understood")
				return
			}
			if ts.Status != "Unknown" {
				a.setGen(api.CondToolsAvailable, ts.Status, ts.Reason, ts.Message, a.gen)
				return
			}
			first, haveFirst = ts, true
		}
	}
	if !hasRuntime {
		if haveFirst {
			a.setGen(api.CondToolsAvailable, first.Status, first.Reason, first.Message, a.gen)
		} else {
			a.st.RemoveCondition(api.CondToolsAvailable)
		}
		return
	}
	ts, err := tr.ToolsAvailability(a.ctx, p)
	if err != nil {
		// a fixed message: the error text goes to the log only, so the status is not rewritten when the text changes
		c := a.c
		c.cfg.Log.Warn("could not read the tool server report", "agent", a.name, "outcome", "tools_unknown", "err", err)
		a.set(api.CondToolsAvailable, "Unknown", "ToolsUnknown", "the runtime's report on the tool server could not be read")
		return
	}
	if !validToolState(ts) {
		a.c.cfg.Log.Warn("the tool server report was not understood", "agent", a.name, "outcome", "tools_unknown", "reason", ts.Reason, "status", ts.Status)
		a.set(api.CondToolsAvailable, "Unknown", "ToolsUnknown", "the runtime's report on the tool server was not understood")
		return
	}
	if ts.Status == "Unknown" && haveFirst && first.Status == "Unknown" {
		ts = first // both are Unknown: the tools adapter's reason is the more specific one (for example a status that is not current)
	}
	a.setGen(api.CondToolsAvailable, ts.Status, ts.Reason, ts.Message, a.gen)
}

// validToolState is true for a state that is True, False or Unknown with a reason of the ToolsAvailable table.
func validToolState(ts plan.ToolState) bool {
	return (ts.Status == "True" || ts.Status == "False" || ts.Status == "Unknown") && api.ValidReason(api.CondToolsAvailable, ts.Reason)
}

// setFacts records what this plan applied: the public facts and the controller's own bookkeeping.
func (a *attempt) setFacts(p plan.Plan) {
	c := a.c
	ref := c.rt(p.RuntimeType).Ref(p)
	a.st.AgentRef = &ref
	a.st.Endpoint = c.rt(p.RuntimeType).Endpoint(p)
	a.st.Revision = p.Revision
	a.st.EffectiveTools = slices.Clone(p.Tools)
	a.st.EffectiveEgress = slices.Clone(p.Egress)
	a.st.Controller.GatewayUserID = p.GatewayUserID
	a.st.Controller.ToolServer = p.ToolBackend
	a.st.Controller.AppliedGeneration = a.gen
	a.st.Controller.AppliedSpec = specJSON(a.d.Spec)
	if a.starting {
		a.st.Controller.AgentStartedAt = a.now
	}
}

// holdKey remembers hash in status.controller.heldKeyHash (a minimal merge patch, before anything is cut) and removes the gateway
// entry of user when there is one, so that the key opens nothing while the definition is suspended.
func (a *attempt) holdKey(user, hash string, entries map[string]keys.Entry) error {
	c := a.c
	if hash != "" && a.st.Controller.HeldKeyHash != hash {
		patch := kube.Object{"status": kube.Object{"controller": kube.Object{"heldKeyHash": hash}}}
		if err := c.cfg.Kube.PatchMerge(a.ctx, definitions, a.ns, a.name, "status", patch); err != nil {
			return fmt.Errorf("remember the key hash: %w", err)
		}
		a.st.Controller.HeldKeyHash = hash
	}
	if _, ok := entries[user]; ok {
		if err := c.cfg.Gateway.Unregister(a.ctx, user); err != nil {
			return fmt.Errorf("remove the key entry: %w", err)
		}
		delete(entries, user)
	}
	return nil
}

func (a *attempt) suspendedBy(p plan.Plan) string {
	const what = "the runtime agent is removed (running conversations end) and the key is cut; resume starts fresh with the same definition and key"
	switch {
	case a.c.cfg.Policy.SuspendAll && a.d.Spec.Suspend:
		return "suspended: spec.suspend is true and the operator's stop switch (policy suspendAll) is on; " + what
	case a.c.cfg.Policy.SuspendAll:
		return "suspended by the operator's stop switch (policy suspendAll); " + what
	default:
		return "suspended: spec.suspend is true; " + what
	}
}

// refused handles a definition that fails validation. What runs depends on why:
//   - nothing ran: only the status changes;
//   - the author edited a previously accepted definition into something refused, and the previously applied spec still
//     passes the current catalog and policy: that version keeps running and status says so;
//   - the catalog or the policy changed (the spec is the one applied), or the previously applied spec no longer passes,
//     or what was applied is unknown: the agent's objects and key hash are removed, and status says so.
func (a *attempt) refused(violations []string, earlier []string) error {
	c := a.c
	a.st.Violations = violations
	a.set(api.CondAccepted, "False", "PolicyViolation", fmt.Sprintf("%d rule(s) refused; see status.violations", len(violations)))
	if !a.running {
		a.st.Budget = nil // nothing ran, so there is no entry to report
		a.unknownIfAbsent(api.CondKeyReady, "NotAccepted")
		a.set(api.CondApplied, "False", "NotAccepted", "the definition is refused; nothing is running")
		a.set(api.CondReady, "False", "NotAccepted", "")
		return a.finish("refused", retryNone, "violations", len(violations))
	}

	var prev api.Spec
	havePrev := a.st.Controller.AppliedSpec != "" && json.Unmarshal([]byte(a.st.Controller.AppliedSpec), &prev) == nil
	if havePrev && a.st.Controller.AppliedSpec != specJSON(a.d.Spec) { // the refusal comes from the author's edit
		pd := *a.d
		pd.Spec = prev
		if len(policy.Validate(policy.Input{Def: &pd, Catalog: c.cfg.Catalog, Policy: c.cfg.Policy, Tools: c.cfg.Tools, Earlier: earlier, EarlierContainers: a.earlierC, RegistryRefs: c.registryOn()})) == 0 {
			if opts, ok := a.previousOptions(&pd); !ok {
				// the previous spec names a registry tool profile and the registry gave no answer that can be used: nothing is written and nothing is removed
				a.keptPrevious = true
				a.set(api.CondRegistryCurrent, "Unknown", "RegistryUnknown", "the registry gave no answer for the previous generation: nothing is changed, it is tried again")
				return a.finish("registry_hold", retryFlat, "violations", len(violations))
			} else if pp, err := plan.Build(&pd, c.cfg.Catalog, c.cfg.Tools, c.cfg.Policy, opts...); err == nil {
				return a.keepPrevious(pp, violations)
			}
		}
	}
	return a.removeRunning(violations)
}

func (a *attempt) keepPrevious(pp plan.Plan, violations []string) error {
	c := a.c
	a.keptPrevious = true
	pg := a.st.Controller.AppliedGeneration
	a.setGen(api.CondApplied, "True", "PreviousGenerationRunning",
		fmt.Sprintf("generation %d keeps running; generation %d is refused (see status.violations)", pg, a.gen), pg)
	// The previous spec is rendered again against the current catalog and written, so what runs does not go stale (a new image,
	// a new skill digest, a moved gateway) while the author's edit stands refused. The key is the one that runs: its fingerprint
	// is the recorded one, so nothing rolls for nothing.
	pp.KeyFingerprint = a.st.Controller.KeyFingerprint
	if !pp.Suspended {
		if until, delayed := a.recreateDelay(); delayed {
			a.delayedUntil, pp.Suspended = until, true
		}
	}
	if err := a.keyForPrevious(pp); err != nil {
		a.transient("update the key registration of the previous generation", err)
		return a.finish("transient", retryExp, "err", err)
	}
	a.starting = !pp.Suspended && a.st.AgentRef == nil
	owner := keys.OwnerRef{APIVersion: api.APIVersion, Kind: api.Kind, Name: a.name, UID: a.d.Metadata.UID}
	if _, oe := c.writeObjects(a.ctx, a.d, pp, definitionLabels(a.name, pp), owner); oe != nil {
		a.transient("render the previous generation again", oe.err)
		return a.finish("transient", retryExp, "err", oe.err)
	}
	if pp.Suspended {
		// the operator's stop switch is on (or the previous spec was suspended): the previous generation is suspended too
		a.st.Endpoint, a.st.AgentRef = nil, nil
		if !a.delayedUntil.IsZero() {
			a.setGen(api.CondReady, "False", "ResumeDelayed", fmt.Sprintf("resume is delayed until %s: the runtime agent is created at most once per %s",
				a.delayedUntil.UTC().Format(time.RFC3339), c.cfg.MinRecreateInterval), pg)
			a.synced()
			return a.finish("refused_previous_resume_delayed", retryFlat, "violations", len(violations))
		}
		a.setGen(api.CondReady, "False", "Suspended", a.suspendedBy(pp), pg)
		a.synced()
		return a.finish("refused_previous_suspended", retryNone, "violations", len(violations))
	}
	ref := c.rt(pp.RuntimeType).Ref(pp)
	a.st.AgentRef, a.st.Endpoint = &ref, c.rt(pp.RuntimeType).Endpoint(pp)
	if a.starting {
		a.st.Controller.AgentStartedAt = a.now
	}
	rd, err := c.rt(pp.RuntimeType).Readiness(a.ctx, pp)
	if err != nil {
		a.transient("read readiness", err)
		return a.finish("transient", retryExp, "err", err)
	}
	if rd.Ready {
		a.setGen(api.CondReady, "True", "Ready", "", pg)
		a.synced()
		return a.finish("refused_previous_running", retryNone, "violations", len(violations))
	}
	a.setReadyFromRuntime(rd, pg)
	a.synced()
	return a.finish("refused_previous_not_ready", retryFlat, "reason", rd.Reason)
}

// keyForPrevious is the key's half of suspend and resume for a refused definition whose previous generation keeps running: a suspended
// generation has its gateway entry cut (the hash held), a generation that runs again has the held hash registered.
func (a *attempt) keyForPrevious(pp plan.Plan) error {
	entries, err := a.c.gatewayEntries(a.ctx)
	if err != nil {
		return err
	}
	if pp.Suspended {
		if err := a.holdKey(pp.GatewayUserID, entries[pp.GatewayUserID].Hash, entries); err != nil {
			a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown}
			return err
		}
		a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown} // the entry is cut: the gateway holds no class for this agent
		return nil
	}
	if held := a.st.Controller.HeldKeyHash; held != "" {
		if entries[pp.GatewayUserID].Hash == "" {
			if err := a.c.cfg.Gateway.Register(a.ctx, pp.GatewayUserID, held, pp.Labels, pp.BudgetClass); err != nil {
				a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown}
				return err
			}
			entries[pp.GatewayUserID] = keys.Entry{Hash: held, Labels: pp.Labels, Class: pp.BudgetClass}
		}
		a.st.Controller.HeldKeyHash = ""
	}
	// The entry follows the operator's class while the previous generation keeps running: a different class is written again with the same hash.
	if cur, ok := entries[pp.GatewayUserID]; ok && cur.Hash != "" && cur.Class != pp.BudgetClass {
		if err := a.c.cfg.Gateway.Register(a.ctx, pp.GatewayUserID, cur.Hash, pp.Labels, pp.BudgetClass); err != nil {
			a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown}
			return err
		}
		entries[pp.GatewayUserID] = keys.Entry{Hash: cur.Hash, Labels: pp.Labels, Class: pp.BudgetClass}
		cur = entries[pp.GatewayUserID]
	}
	if cur, ok := entries[pp.GatewayUserID]; ok && cur.Hash != "" {
		a.st.Budget = &api.BudgetStatus{Class: cmp.Or(cur.Class, api.BudgetDefault)}
	} else {
		a.st.Budget = &api.BudgetStatus{Class: api.BudgetUnknown}
	}
	return nil
}

func (a *attempt) removeRunning(violations []string) error {
	c := a.c
	if _, err := c.prune(a.ctx, a.d, nil); err != nil {
		a.set(api.CondApplied, "False", "RemoveFailed", err.Error())
		a.set(api.CondReady, "False", "NotAccepted", "")
		return a.finish("remove_failed", retryExp, "err", err)
	}
	if err := c.cfg.Gateway.Unregister(a.ctx, a.user); err != nil {
		a.set(api.CondApplied, "False", "RemoveFailed", "unregister key: "+err.Error())
		a.set(api.CondReady, "False", "NotAccepted", "")
		return a.finish("remove_failed", retryExp, "err", err)
	}
	if c.ps != nil && c.ps.entries != nil {
		delete(c.ps.entries, a.user)
	}
	a.st.AgentRef, a.st.Endpoint, a.st.Revision, a.st.Budget = nil, nil, "", nil
	a.st.EffectiveTools, a.st.EffectiveEgress = nil, nil
	a.st.Controller = api.ControllerState{}
	a.set(api.CondKeyReady, "Unknown", "NotAccepted", "")
	a.set(api.CondApplied, "False", "PolicyRemoved", "the definition is refused under the current catalog and policy; the agent's objects and key were removed")
	a.set(api.CondReady, "False", "NotAccepted", "")
	a.synced()
	return a.finish("removed", retryNone, "violations", len(violations))
}

func cloneStatus(s api.Status) api.Status {
	s.Conditions = slices.Clone(s.Conditions)
	s.EffectiveTools = slices.Clone(s.EffectiveTools)
	s.EffectiveEgress = slices.Clone(s.EffectiveEgress)
	s.Violations = slices.Clone(s.Violations)
	if s.AgentRef != nil {
		r := *s.AgentRef
		s.AgentRef = &r
	}
	if s.Endpoint != nil {
		e := *s.Endpoint
		s.Endpoint = &e
	}
	if s.Capabilities != nil {
		cp := *s.Capabilities
		s.Capabilities = &cp
	}
	if s.Budget != nil {
		b := *s.Budget
		s.Budget = &b
	}
	return s
}

// patchStatus writes the status when it differs from what is stored. A 422 is logged and dropped: the same patch would be
// refused again, so retrying it only adds load.
func (c *Controller) patchStatus(ctx context.Context, d *api.AgentDefinition, st api.Status) error {
	if reflect.DeepEqual(jsonMap(d.Status.Patch()), jsonMap(st.Patch())) {
		return nil
	}
	if err := c.cfg.Kube.PatchMerge(ctx, definitions, d.Metadata.Namespace, d.Metadata.Name, "status", st.Patch()); err != nil {
		if kube.IsInvalid(err) {
			c.cfg.Log.Error("the API server refused the status as invalid; not retrying it", "agent", d.Metadata.Name, "outcome", "status_invalid", "err", err)
			return nil
		}
		return fmt.Errorf("patch status: %w", err)
	}
	return nil
}

func jsonMap(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

func stamp(o kube.Object, labels map[string]string, owner keys.OwnerRef) {
	m := kube.Meta(o)
	l, _ := m["labels"].(map[string]any)
	if l == nil {
		l = map[string]any{}
	}
	for k, v := range labels {
		l[k] = v
	}
	m["labels"] = l
	m["ownerReferences"] = []any{map[string]any{"apiVersion": owner.APIVersion, "kind": owner.Kind, "name": owner.Name, "uid": owner.UID, "controller": true}}
}

// stampCross is stamp for an object in another namespace than the definition's: an owner reference cannot cross namespaces, so
// there is none, and the object says whose it is by two labels and the definition's UID.
func stampCross(o kube.Object, labels map[string]string, d *api.AgentDefinition) {
	m := kube.Meta(o)
	l, _ := m["labels"].(map[string]any)
	if l == nil {
		l = map[string]any{}
	}
	for k, v := range labels {
		l[k] = v
	}
	l[api.LabelDefinitionNamespace] = d.Metadata.Namespace
	m["labels"] = l
	an, _ := m["annotations"].(map[string]any)
	if an == nil {
		an = map[string]any{}
	}
	an[api.AnnotationDefinitionUID] = d.Metadata.UID
	m["annotations"] = an
	delete(m, "ownerReferences")
}

// owned reports whether obj belongs to d: both of our labels AND an owner reference to this very definition (kind, UID,
// controller). Labels are guessable and copyable; the UID is not. An object in another namespace than the definition's has no
// owner reference: it belongs to d when it carries both labels, the definition's namespace as a label and d's UID as an annotation.
func owned(obj kube.Object, d *api.AgentDefinition) bool {
	m := kube.Meta(obj)
	l, _ := m["labels"].(map[string]any)
	if l[api.LabelManagedBy] != api.ManagedByValue || l[api.LabelDefinition] != d.Metadata.Name || d.Metadata.UID == "" {
		return false
	}
	if ns := m.String("namespace"); ns != "" && ns != d.Metadata.Namespace {
		an, _ := m["annotations"].(map[string]any)
		return l[api.LabelDefinitionNamespace] == d.Metadata.Namespace && an[api.AnnotationDefinitionUID] == d.Metadata.UID
	}
	refs, _ := m["ownerReferences"].([]any)
	for _, r := range refs {
		ref, _ := r.(map[string]any)
		if ref["kind"] == api.Kind && ref["uid"] == d.Metadata.UID && ref["controller"] == true {
			return true
		}
	}
	return false
}

func (c *Controller) conflicts(ctx context.Context, d *api.AgentDefinition, ms []kube.Manifest) (string, error) {
	for _, m := range ms {
		n := kube.Meta(m.Object).String("name")
		cur, err := c.cfg.Kube.Get(ctx, m.Resource, manifestNS(m, d.Metadata.Namespace), n)
		if kube.IsNotFound(err) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("check %s %s: %w", m.Resource.Kind, n, err)
		}
		if !owned(cur, d) {
			return m.Resource.Kind + " " + n, nil
		}
	}
	return "", nil
}

// prune deletes the objects this definition owns that are not in keep ("namespace/plural/name"). It walks the union of every
// runtime's owned kinds, each in that runtime's namespace (the definition's, or the runtime's workload namespace), so what a
// definition of another runtime type left behind goes too. A kind the cluster does not know (404 on the list: the CRD is not
// installed) has nothing to prune.
func (c *Controller) prune(ctx context.Context, d *api.AgentDefinition, keep map[string]bool) ([]string, error) {
	var deleted []string
	type target struct {
		kind kube.Resource
		ns   string
	}
	var targets []target
	seen := map[string]bool{}
	types := make([]string, 0, len(c.cfg.Runtimes))
	for t := range c.cfg.Runtimes {
		types = append(types, t)
	}
	slices.Sort(types)
	for _, t := range types {
		ns := d.Metadata.Namespace
		if w := c.workloadNS(t); w != "" {
			ns = w
		}
		for _, kind := range c.cfg.Runtimes[t].OwnedKinds() {
			if k := ns + "/" + kind.Group + "/" + kind.Version + "/" + kind.Plural; !seen[k] {
				seen[k] = true
				targets = append(targets, target{kind, ns})
			}
		}
	}
	for _, tg := range targets {
		kind, ns := tg.kind, tg.ns
		items, _, err := c.cfg.Kube.List(ctx, kind, ns, selector(d.Metadata.Name))
		if kube.IsNotFound(err) {
			continue
		}
		if err != nil {
			return deleted, fmt.Errorf("list %s: %w", kind.Plural, err)
		}
		for _, it := range items {
			n := kube.Meta(it).String("name")
			if keep[ns+"/"+kind.Plural+"/"+n] || !owned(it, d) {
				continue
			}
			if err := c.cfg.Kube.Delete(ctx, kind, ns, n); err != nil && !kube.IsNotFound(err) {
				return deleted, fmt.Errorf("delete %s %s: %w", kind.Kind, n, err)
			}
			deleted = append(deleted, kind.Kind+"/"+n)
			c.cfg.Log.Info("pruned", "agent", d.Metadata.Name, "namespace", ns, "kind", kind.Kind, "object", n, "outcome", "pruned")
		}
	}
	return deleted, nil
}

func (c *Controller) addFinalizer(ctx context.Context, raw kube.Object, ns, name string) (kube.Object, error) {
	m := kube.Meta(raw)
	fin, _ := m["finalizers"].([]any)
	m["finalizers"] = append(fin, api.FinalizerGatewayKey)
	return c.cfg.Kube.Update(ctx, definitions, ns, name, raw)
}

// finalize runs when deletion was requested: owned objects and the key hash go, then the finalizer. The key Secret is
// removed by the owner reference.
func (c *Controller) finalize(ctx context.Context, d *api.AgentDefinition) error {
	name, ns := d.Metadata.Name, d.Metadata.Namespace
	key, user := defKey(ns, name), plan.GatewayUser(ns, name)
	c.unlink(key)
	if !d.HasFinalizer(api.FinalizerGatewayKey) {
		c.forget(key)
		return nil
	}
	if _, err := c.prune(ctx, d, nil); err != nil {
		return fmt.Errorf("remove objects: %w", err)
	}
	// a key Secret in a workload namespace has no owner reference: delete it by name
	if secName, err := plan.KeySecretName(name, d.Metadata.UID); err == nil {
		for _, t := range []string{api.RuntimeContainer} {
			if w := c.workloadNS(t); w != "" && c.cfg.Runtimes[t] != nil {
				if err := c.cfg.Secrets.Delete(ctx, w, secName); err != nil && !kube.IsNotFound(err) {
					return fmt.Errorf("remove key secret: %w", err)
				}
			}
		}
	}
	if c.cfg.Routes != nil {
		if err := c.cfg.Routes.Remove(ctx, key); err != nil {
			return fmt.Errorf("route list: %w", err)
		}
	}
	c.noteRoute(key, false)
	if err := c.cfg.Gateway.Unregister(ctx, user); err != nil {
		return fmt.Errorf("unregister key: %w", err)
	}
	if c.ps != nil && c.ps.entries != nil {
		delete(c.ps.entries, user)
	}
	cur, err := c.cfg.Kube.Get(ctx, definitions, ns, name)
	if kube.IsNotFound(err) {
		c.forget(key)
		return nil
	}
	if err != nil {
		return fmt.Errorf("read before removing finalizer: %w", err)
	}
	m := kube.Meta(cur)
	fins, _ := m["finalizers"].([]any)
	var rest []any
	for _, f := range fins {
		if f != api.FinalizerGatewayKey {
			rest = append(rest, f)
		}
	}
	if len(rest) == len(fins) && len(fins) == 0 {
		// no finalizers at all on the fresh object: nothing of ours holds it any more
		c.forget(key)
		return nil
	}
	if rest == nil {
		delete(m, "finalizers")
	} else {
		m["finalizers"] = rest
	}
	if _, err := c.cfg.Kube.Update(ctx, definitions, ns, name, cur); err != nil && !kube.IsNotFound(err) {
		return fmt.Errorf("remove finalizer: %w", err)
	}
	c.logOutcome(ns, name, "deleted")
	c.forget(key)
	return nil
}
