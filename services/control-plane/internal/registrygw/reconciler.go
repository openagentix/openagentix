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

	mu      sync.Mutex
	gws     map[string]*ownGW                     // the controller's own gateways by name
	byProf  map[registryctl.Key]map[string]*ownGW // the same, by profile item, then by version string
	perNS   map[string]int
	waiting map[registryctl.Key]struct{} // profile items that wait for a free place under a cap
	synced  bool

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
		q: newQueue(), syncCh: make(chan struct{})}
	for _, o := range cfg.AllowedOrigins {
		if n, ok := registry.NormalOrigin(o); ok {
			r.allowed[n] = true
		}
	}
	cfg.Reg.OnChange(func(k registryctl.Key) { r.q.add(k) })
	return r
}

// Ready says whether the first list of the controller's own gateways has been read.
func (r *Reconciler) Ready() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.synced
}

// Run keeps the cache of the controller's own gateways and handles the queue until ctx is done.
func (r *Reconciler) Run(ctx context.Context) error {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); r.reflect(ctx) }()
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

func (r *Reconciler) reflect(ctx context.Context) {
	for ctx.Err() == nil {
		items, rv, err := r.cfg.Kube.ListGateways(ctx)
		if err != nil {
			if ctx.Err() == nil {
				r.cfg.Log.Warn("the list of the registry's tool gateways failed: nothing is rendered or removed until it works", "outcome", "list_failed", "err", err)
				r.setSynced(false)
				r.sleep(ctx, r.cfg.Backoff)
			}
			continue
		}
		r.replace(items)
		for ctx.Err() == nil {
			st, err := r.cfg.Kube.WatchGateways(ctx, rv)
			if err != nil {
				if ctx.Err() == nil {
					r.cfg.Log.Warn("the watch of the registry's tool gateways failed", "outcome", "watch_failed", "err", err)
					r.setSynced(false)
					r.sleep(ctx, r.cfg.Backoff)
				}
				break
			}
			end := r.follow(ctx, st, &rv)
			st.Close()
			if ctx.Err() != nil {
				return
			}
			if !errors.Is(end, io.EOF) {
				r.setSynced(false)
				r.sleep(ctx, r.cfg.Backoff)
				break
			}
			r.sleep(ctx, time.Second)
		}
	}
}

func (r *Reconciler) follow(ctx context.Context, st *kube.Stream, rv *string) error {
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
			r.upsert(e.Object)
		case "DELETED":
			r.drop(kube.Meta(e.Object).String("name"))
		}
	}
}

func (r *Reconciler) setSynced(v bool) {
	r.mu.Lock()
	r.synced = v
	r.mu.Unlock()
}

// replace sets the cache to a full list, and queues every profile item that a gateway of the list or of the old cache names: this is the sweep that removes
// what no longer has a reason (a namespace that is not served any more, a version that was retired while the controller was down).
func (r *Reconciler) replace(items []kube.Object) {
	seen := map[string]bool{}
	for _, o := range items {
		seen[kube.Meta(o).String("name")] = true
		r.upsert(o)
	}
	r.mu.Lock()
	var gone []string
	for n := range r.gws {
		if !seen[n] {
			gone = append(gone, n)
		}
	}
	r.mu.Unlock()
	for _, n := range gone {
		r.drop(n)
	}
	r.mu.Lock()
	r.synced = true
	r.mu.Unlock()
	r.once.Do(func() { close(r.syncCh) })
}

func (r *Reconciler) upsert(o kube.Object) {
	name := kube.Meta(o).String("name")
	id, ok := r.cfg.Tools.GatewayIdentity(o)
	if !ok {
		// it carries the controller's label and no readable identity: nothing asks for it, so it is removed
		r.q.add(registryctl.Key{Kind: kindGateway, Name: name})
		return
	}
	g := &ownGW{name: name, id: id, uid: kube.Meta(o).String("uid"), obj: o}
	r.mu.Lock()
	r.set(g)
	r.mu.Unlock()
	r.q.add(profKey(id))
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
	synced := r.synced
	r.mu.Unlock()
	if !synced {
		r.q.addAfter(k, r.cfg.Backoff) // the list of our own gateways is not in sync: what exists is not known, so nothing is created or removed
		return
	}
	if k.Kind == kindGateway {
		if err := r.deleteByName(ctx, k.Name); err != nil {
			r.q.addAfter(k, r.cfg.Backoff)
		}
		return
	}
	if err := r.reconcile(ctx, k); err != nil {
		if ctx.Err() == nil {
			r.cfg.Log.Warn("a pass over a tool profile failed: it is tried again", "outcome", "pass_failed", "namespace", k.NS, "profile", k.Name, "err", err)
			r.q.addAfter(k, r.cfg.Backoff)
		}
	}
}

func (r *Reconciler) deleteByName(ctx context.Context, name string) error {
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
func (r *Reconciler) wantedVersions(ns string, res *registry.ItemResult) (want []*registry.VersionResult, skipped map[string]unrenderable, err error) {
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
		if v := res.Version(res.ServedObject); v != nil && !strings.HasPrefix(v.Version, "chart-") {
			want = append(want, v)
		}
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
		var pres registryctl.Presence
		res, pres = r.cfg.Reg.Profile(k.NS, k.Name)
		if pres == registryctl.NotLoaded {
			// nothing is known yet: nothing is created and nothing is removed. The caches load, and the status controller calls again when the result changes,
			// which it may not do if it is the same, so this asks once more itself
			r.q.addAfter(k, r.cfg.Backoff)
			return nil
		}
		var err error
		if want, skipped, err = r.wantedVersions(k.NS, res); err != nil {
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
		cur := have[v.Version]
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
				return err
			}
			r.cfg.Log.Info("a tool gateway was rendered", "outcome", "gateway_rendered", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
		case cur.id.Fingerprint != out.Fingerprint || cur.id.Hash != gw.Hash:
			if err := r.update(ctx, gw, out, cur); err != nil {
				return err
			}
			r.cfg.Log.Info("a tool gateway was written again: its render changed", "outcome", "gateway_updated", "namespace", k.NS, "profile", k.Name, "version", v.Version, "gateway", gw.Name)
		}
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

// create writes the gateway, reads the uid the API server gave it, and writes the other six objects with the gateway as their owner.
func (r *Reconciler) create(ctx context.Context, g Gateway, out Rendered) error {
	if err := r.cfg.Kube.Apply(ctx, out.Primary); err != nil {
		return err
	}
	// the cache learns of it at once, so that the count of a cap and a second pass see it before the watch does
	r.mu.Lock()
	r.set(&ownGW{name: g.Name, id: identityOf(g, out), obj: out.Primary.Object})
	r.mu.Unlock()
	o, err := r.cfg.Kube.GetGateway(ctx, g.Name)
	if err != nil {
		return err
	}
	return r.writeChildren(ctx, g, kube.Meta(o).String("uid"))
}

func (r *Reconciler) update(ctx context.Context, g Gateway, out Rendered, cur *ownGW) error {
	if err := r.cfg.Kube.Apply(ctx, out.Primary); err != nil {
		return err
	}
	uid := cur.uid
	if uid == "" {
		o, err := r.cfg.Kube.GetGateway(ctx, g.Name)
		if err != nil {
			return err
		}
		uid = kube.Meta(o).String("uid")
	}
	return r.writeChildren(ctx, g, uid)
}

func (r *Reconciler) writeChildren(ctx context.Context, g Gateway, uid string) error {
	if uid == "" {
		return errors.New("the tool gateway has no uid yet")
	}
	owned, err := r.cfg.Tools.GatewayObjects(g, uid)
	if err != nil {
		return err
	}
	for _, m := range owned.Children {
		if err := r.cfg.Kube.Apply(ctx, m); err != nil {
			return err
		}
	}
	return nil
}

func identityOf(g Gateway, out Rendered) Identity {
	return Identity{Namespace: g.Namespace, Profile: g.Profile, Version: g.Version, Hash: g.Hash, Fingerprint: out.Fingerprint}
}

// Enqueue asks for one pass over a profile item. The events ask for passes by themselves; this is for a caller that has a reason of its own (and for tests).
func (r *Reconciler) Enqueue(namespace, profile string) {
	r.q.add(registryctl.Key{NS: namespace, Kind: api.ToolProfileKind, Name: profile})
}
