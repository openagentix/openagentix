package access

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
)

var (
	accessRes  = kube.Resource{Group: api.Group, Version: api.Version, Plural: api.AccessPlural, Kind: api.AccessKind, Namespaced: true}
	agentRes   = kube.Resource{Group: api.Group, Version: api.Version, Plural: api.Plural, Kind: "AgentDefinition", Namespaced: true}
	configMaps = kube.Resource{Version: "v1", Plural: "configmaps", Kind: "ConfigMap", Namespaced: true}
)

// ConfigMapName is the access list the gate mounts. The chart renders it once with no keys.
const ConfigMapName = "a2a-gate-access"

// Kube is the part of the REST client the controller uses. It never creates, replaces or deletes anything, and never touches a Secret.
type Kube interface {
	Get(ctx context.Context, r kube.Resource, ns, name string) (kube.Object, error)
	List(ctx context.Context, r kube.Resource, ns, selector string) ([]kube.Object, string, error)
	Watch(ctx context.Context, r kube.Resource, ns, rv string) (*kube.Stream, error)
	WatchNamed(ctx context.Context, r kube.Resource, ns, name, rv string) (*kube.Stream, error)
	PatchMerge(ctx context.Context, r kube.Resource, ns, name, sub string, patch kube.Object) error
}

// Config of the controller.
type Config struct {
	Kube            Kube
	Policy          *catalog.PolicyAccess
	AgentsNamespace string // the namespace listed and watched
	Log             *slog.Logger
	Now             func() time.Time
	Resync          time.Duration // a full pass at least this often (5 minutes)
	Backoff         time.Duration // after a failed list or a failed publish (10 seconds)
	MinInterval     time.Duration // the shortest time between two passes (1 second)
}

// Controller keeps the access list equal to what the accepted AgentAccess rules say, and reports on each rule.
type Controller struct {
	cfg   Config
	mu    sync.Mutex // one pass at a time
	ready atomic.Bool

	smu       sync.Mutex
	seen      map[string]int64 // generation of each rule at the last pass
	published string           // hash of the list this controller believes is in the ConfigMap; "" when unknown
	retry     bool             // the last pass could not publish: run again after the backoff
	named     map[string]bool  // names of the agents that accepted rules name: an event for any other agent needs no pass
	agentsRV  string           // resourceVersion of the agent list of the last pass, "" when it was not read
}

// New builds a controller.
func New(cfg Config) *Controller {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Resync <= 0 {
		cfg.Resync = 5 * time.Minute
	}
	if cfg.Backoff <= 0 {
		cfg.Backoff = 10 * time.Second
	}
	if cfg.MinInterval <= 0 {
		cfg.MinInterval = time.Second
	}
	if cfg.Log == nil {
		cfg.Log = slog.New(slog.DiscardHandler)
	}
	return &Controller{cfg: cfg, seen: map[string]int64{}}
}

// Ready reports whether the first full list of rules was read and handled.
func (c *Controller) Ready() bool { return c.ready.Load() }

// Run passes, then waits for a change of a rule, a change of the list by anyone else, or the resync timer. It returns when ctx is done.
func (c *Controller) Run(ctx context.Context) error {
	var last time.Time
	for ctx.Err() == nil {
		if !last.IsZero() {
			if wait := c.cfg.MinInterval - time.Since(last); wait > 0 {
				sleep(ctx, wait)
				continue
			}
		}
		last = time.Now()
		rv, cmRV, err := c.pass(ctx)
		if err != nil {
			c.cfg.Log.Error("access pass failed", "outcome", "pass_failed", "err", err)
			sleep(ctx, c.cfg.Backoff)
			continue
		}
		c.ready.Store(true)
		wait := c.cfg.Resync
		c.smu.Lock()
		if c.retry {
			wait = c.cfg.Backoff
		}
		c.smu.Unlock()
		c.wait(ctx, rv, cmRV, wait)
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

// wait returns on the first change that needs a pass. Both watches end with it; a watch that fails is a reason to pass again.
func (c *Controller) wait(ctx context.Context, rv, cmRV string, d time.Duration) {
	wctx, cancel := context.WithCancel(ctx)
	defer cancel()
	trigger := make(chan struct{}, 3)
	fire := func() {
		select {
		case trigger <- struct{}{}:
		default:
		}
	}
	go func() { // the rules
		st, err := c.cfg.Kube.Watch(wctx, accessRes, c.cfg.AgentsNamespace, rv)
		if err != nil {
			if !errors.Is(err, kube.ErrGone) {
				c.cfg.Log.Warn("access watch failed", "outcome", "watch_failed", "err", err)
				sleep(wctx, c.cfg.Backoff)
			}
			fire()
			return
		}
		defer st.Close()
		go func() { <-wctx.Done(); st.Close() }()
		for {
			e, err := st.Next()
			if err != nil {
				if wctx.Err() == nil {
					fire()
				}
				return
			}
			if c.ruleEvent(e) {
				fire()
				return
			}
		}
	}()
	go func() { // the list itself: a change by anyone else is drift
		st, err := c.cfg.Kube.WatchNamed(wctx, configMaps, c.cfg.Policy.GateNamespace, ConfigMapName, cmRV)
		if err != nil {
			if !errors.Is(err, kube.ErrGone) {
				c.cfg.Log.Warn("access list watch failed", "outcome", "watch_failed", "err", err)
				sleep(wctx, c.cfg.Backoff)
			}
			fire()
			return
		}
		defer st.Close()
		go func() { <-wctx.Done(); st.Close() }()
		for {
			e, err := st.Next()
			if err != nil {
				if wctx.Err() == nil {
					fire()
				}
				return
			}
			if c.listEvent(e) {
				fire()
				return
			}
		}
	}()
	c.smu.Lock()
	agentsRV := c.agentsRV
	c.smu.Unlock()
	if agentsRV != "" {
		go func() { // the agents that rules name: a deleted or new object behind a name needs a pass, not the resync
			st, err := c.cfg.Kube.Watch(wctx, agentRes, c.cfg.AgentsNamespace, agentsRV)
			if err != nil {
				if !errors.Is(err, kube.ErrGone) {
					c.cfg.Log.Warn("agent watch failed", "outcome", "watch_failed", "err", err)
					sleep(wctx, c.cfg.Backoff)
				}
				fire()
				return
			}
			defer st.Close()
			go func() { <-wctx.Done(); st.Close() }()
			for {
				e, err := st.Next()
				if err != nil {
					if wctx.Err() == nil {
						fire()
					}
					return
				}
				if c.agentEvent(e) {
					fire()
					return
				}
			}
		}()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	case <-trigger:
	}
}

// ruleEvent filters out the events of the controller's own status writes: only a new rule, a changed spec or a deletion needs a pass.
func (c *Controller) ruleEvent(e kube.Event) bool {
	switch e.Type {
	case "DELETED":
		return true
	case "ADDED", "MODIFIED":
		m := kube.Meta(e.Object)
		g, _ := m["generation"].(float64)
		c.smu.Lock()
		defer c.smu.Unlock()
		old, ok := c.seen[m.String("name")]
		return !ok || old != int64(g) || m.String("deletionTimestamp") != ""
	}
	return false
}

// agentEvent says whether an agent was created or deleted that an accepted rule names. One lookup in a set per event: the cost does
// not grow with the number of agents or rules. A changed object (MODIFIED) keeps its uid, so it needs no pass.
func (c *Controller) agentEvent(e kube.Event) bool {
	if e.Type != "ADDED" && e.Type != "DELETED" {
		return false
	}
	c.smu.Lock()
	defer c.smu.Unlock()
	return c.named[kube.Meta(e.Object).String("name")]
}

// listEvent says whether the list was changed to something other than what this controller wrote.
func (c *Controller) listEvent(e kube.Event) bool {
	if e.Type == "DELETED" {
		return true
	}
	if e.Type != "ADDED" && e.Type != "MODIFIED" {
		return false
	}
	c.smu.Lock()
	defer c.smu.Unlock()
	return c.published == "" || Hash(dataOf(e.Object)) != c.published
}

func dataOf(o kube.Object) map[string]string {
	out := map[string]string{}
	d, _ := o["data"].(map[string]any)
	for k, v := range d {
		s, _ := v.(string)
		out[k] = s
	}
	return out
}

// pass lists every rule, evaluates them, writes the list and then the status of each rule. A list that cannot be read in full
// stops it before anything is written: publishing from half a cache could drop grants that still exist, or keep a conflict hidden.
func (c *Controller) pass(ctx context.Context) (rv, cmRV string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	raws, rv, err := c.cfg.Kube.List(ctx, accessRes, c.cfg.AgentsNamespace, "")
	if err != nil {
		return "", "", fmt.Errorf("list AgentAccess: %w", err)
	}
	seen := map[string]int64{}
	var rules []Rule
	objs := map[string]*api.AgentAccess{}
	for _, raw := range raws {
		a, err := api.AccessFromObject(raw)
		if err != nil {
			c.cfg.Log.Warn("skipping an object that is not a valid AgentAccess", "outcome", "undecodable")
			continue
		}
		seen[a.Metadata.Name] = a.Metadata.Generation
		objs[a.Metadata.Name] = a
		rules = append(rules, Rule{Name: a.Metadata.Name, Namespace: a.Metadata.Namespace, Generation: a.Metadata.Generation,
			Created: a.Metadata.CreationTimestamp, Spec: a.Spec, Deleting: a.Deleting()})
	}
	res := Evaluate(rules, c.cfg.Policy, c.cfg.AgentsNamespace)

	// A grant names an agent; it must not follow the name to another object. One read of the agents per pass (names and uids only are used).
	// When the agents cannot be read, nothing can be confirmed: the pass still writes every removal (a revoke never waits on this
	// read), adds nothing, keeps the remembered uids, and says so in the status.
	held, recs := map[string][]string{}, map[string][]api.AgentUID{}
	agentsErr := false
	agentsRV := ""
	named := map[string]bool{}
	for _, v := range res.Verdicts {
		if v.Accepted {
			for _, full := range v.Agents {
				named[strings.TrimPrefix(full, c.cfg.AgentsNamespace+"/")] = true
			}
		}
	}
	if len(res.Entries) > 0 {
		defs, arv, err := c.cfg.Kube.List(ctx, agentRes, c.cfg.AgentsNamespace, "")
		agentsRV = arv
		if err != nil {
			agentsRV = ""
			c.cfg.Log.Warn("cannot list the agents; only removals are written", "outcome", "agents_unreadable", "err", err)
			agentsErr = true
			for name, v := range res.Verdicts {
				if v.Accepted && objs[name].Status.ObservedGeneration == objs[name].Metadata.Generation {
					recs[name] = objs[name].Status.Controller.AgentUIDs
				}
			}
			defs = nil
		}
		uids := map[string]string{}
		for _, d := range defs {
			m := kube.Meta(d)
			uids[m.String("name")] = m.String("uid")
		}
		for name, v := range res.Verdicts {
			if !v.Accepted || agentsErr {
				continue
			}
			recs[name], held[name] = c.confirmAgents(objs[name], v, uids)
			for _, a := range held[name] {
				delete(res.Entries, name+"."+a)
			}
		}
	}

	pub := c.publish(ctx, res.Entries, agentsErr)
	pub.agentsErr = agentsErr
	c.smu.Lock()
	c.seen = seen
	c.named, c.agentsRV = named, agentsRV
	c.published = pub.hash
	c.retry = pub.err != "" || agentsErr
	c.smu.Unlock()

	now := c.cfg.Now().UTC().Format(time.RFC3339)
	var errs []error
	for name, a := range objs {
		v := res.Verdicts[name]
		if v == nil {
			continue // being deleted
		}
		st := c.statusFor(a, v, pub, now, recs[name], held[name])
		if reflect.DeepEqual(st, a.Status) {
			continue
		}
		if err := c.cfg.Kube.PatchMerge(ctx, accessRes, a.Metadata.Namespace, name, "status", st.Patch()); err != nil && !kube.IsNotFound(err) {
			errs = append(errs, fmt.Errorf("status of %s: %w", name, err))
		}
	}
	return rv, pub.rv, errors.Join(errs...)
}

// published is the outcome of writing the list.
type published struct {
	hash string // of the list that is in the ConfigMap now, "" when unknown
	err  string // "" when the list is as wanted; else the sentence for Ready
	read bool   // the ConfigMap could be read
	// agentsErr: the agents could not be listed, so only removals were written
	agentsErr bool
	rv        string
}

// publish makes the ConfigMap hold exactly want. Only the keys that differ are patched (a merge patch, null removes a key). When
// the write is refused it writes the empty list, because an old list could keep a revoked grant alive; when nothing can be written the
// old list stays and the status says so. No API error text is ever copied into a status.
//
// With keepOnly set (the agents could not be read) an entry is written only when the list already holds it unchanged: removals are
// applied, nothing is added or changed.
func (c *Controller) publish(ctx context.Context, want map[string]string, keepOnly bool) published {
	ns := c.cfg.Policy.GateNamespace
	cm, err := c.cfg.Kube.Get(ctx, configMaps, ns, ConfigMapName)
	if err != nil {
		c.cfg.Log.Warn("cannot read the access list", "outcome", "list_unreadable", "err", err)
		return published{err: "the access list could not be read, so nothing was written; the gate keeps the list it has"}
	}
	cur := dataOf(cm)
	rv := kube.Meta(cm).String("resourceVersion")
	if keepOnly {
		kept := map[string]string{}
		for k, v := range want {
			if cur[k] == v {
				kept[k] = v
			}
		}
		want = kept
	}
	patch := kube.Object{}
	for k, v := range want {
		if cur[k] != v {
			patch[k] = v
		}
	}
	for k := range cur {
		if _, ok := want[k]; !ok {
			patch[k] = nil
		}
	}
	if len(patch) == 0 {
		return published{hash: Hash(want), read: true, rv: rv}
	}
	err = c.cfg.Kube.PatchMerge(ctx, configMaps, ns, ConfigMapName, "", kube.Object{"data": patch})
	if err == nil {
		c.cfg.Log.Info("access list written", "outcome", "published", "entries", len(want), "changed", len(patch))
		return published{hash: Hash(want), read: true, rv: rv}
	}
	c.cfg.Log.Warn("writing the access list failed", "outcome", "publish_failed", "err", err)
	if !refused(err) {
		return published{read: true, rv: rv, err: "the access list could not be written (the cluster API did not answer); the previous list stays in force until it can be"}
	}
	// refused by the admission policy or the API server: fail closed with the empty list
	empty := kube.Object{}
	for k := range cur {
		empty[k] = nil
	}
	if len(empty) == 0 {
		return published{hash: Hash(nil), read: true, rv: rv, err: "the access list was refused when written; it is empty, so no rule is in force"}
	}
	if err := c.cfg.Kube.PatchMerge(ctx, configMaps, ns, ConfigMapName, "", kube.Object{"data": empty}); err != nil {
		c.cfg.Log.Error("writing the empty access list failed", "outcome", "empty_failed", "err", err)
		return published{read: true, rv: rv, err: "the access list was refused when written, and the empty list could not be written either; the previous list may still be in force"}
	}
	return published{hash: Hash(nil), read: true, rv: rv, err: "the access list was refused when written; the controller wrote the empty list, so no rule is in force"}
}

// refused says whether the API server or an admission policy refused the write itself, as opposed to not answering.
func refused(err error) bool {
	var e *kube.Error
	if !errors.As(err, &e) {
		return false
	}
	return slices.Contains([]int{400, 403, 413, 422}, e.Code)
}

// statusFor is the status of one rule after this pass. LastTransitionTime moves only when a condition's status changes.
func (c *Controller) statusFor(a *api.AgentAccess, v *Verdict, pub published, now string, recs []api.AgentUID, held []string) api.AccessStatus {
	st := a.Status
	st.Conditions = slices.Clone(st.Conditions)
	gen := a.Metadata.Generation
	st.ObservedGeneration = gen
	accStatus := "False"
	if v.Accepted {
		accStatus = "True"
	}
	st.SetCondition(api.Condition{Type: api.CondAccepted, Status: accStatus, Reason: v.Reason, Message: v.Message}, now, gen)
	switch {
	case !v.Accepted:
		st.SetCondition(api.Condition{Type: api.CondReady, Status: "False", Reason: "NotAccepted", Message: "the rule is refused, so it is not in the access list"}, now, gen)
	case pub.err != "":
		st.SetCondition(api.Condition{Type: api.CondReady, Status: "False", Reason: "PublishFailed", Message: pub.err}, now, gen)
	case pub.agentsErr:
		st.SetCondition(api.Condition{Type: api.CondReady, Status: "False", Reason: "PublishFailed",
			Message: "the agents could not be read, so the list was only trimmed; a new or changed entry waits until they can be read"}, now, gen)
	case len(held) > 0:
		st.SetCondition(api.Condition{Type: api.CondReady, Status: "False", Reason: "AgentChanged",
			Message: fmt.Sprintf("the agent %s is not the object this rule was taken up for (it was deleted, or deleted and created again); its grant is not in the list. Edit the rule to confirm the agent that stands there now", strings.Join(held, ", "))}, now, gen)
	default:
		st.SetCondition(api.Condition{Type: api.CondReady, Status: "True", Reason: "Ready",
			Message: "the rule is in the published access list; the gate loads it within about a minute"}, now, gen)
	}
	if pub.read && !pub.agentsErr {
		st.SetCondition(api.Condition{Type: api.CondSynced, Status: "True", Reason: "Synced", Message: "the last pass could read everything it needed"}, now, gen)
	} else {
		st.SetCondition(api.Condition{Type: api.CondSynced, Status: "False", Reason: "TransientError", Message: "a read failed; the other conditions are the last known state"}, now, gen)
	}
	st.Caller = v.Caller
	st.Agents = nonNil(v.Agents)
	st.Methods = nonNil(v.Methods)
	st.Violations = nonNil(v.Violations)
	if pub.hash != "" && pub.err == "" {
		st.Controller.ListHash = pub.hash
	}
	st.Controller.AgentUIDs = recs
	if st.Controller.AgentUIDs == nil {
		st.Controller.AgentUIDs = []api.AgentUID{}
	}
	return st
}

// confirmAgents compares the agents a rule names with the remembered objects. It returns the objects to remember and the names whose
// object changed (their entries are held back). The memory belongs to one generation of the rule: an edit of the rule is the access
// admin's decision to keep the grants for the agents that stand there now. An agent that did not exist yet is remembered when it appears.
// An agent that is gone keeps its memory, so a new object under that name is held back too.
func (c *Controller) confirmAgents(a *api.AgentAccess, v *Verdict, uids map[string]string) (recs []api.AgentUID, held []string) {
	old := map[string]string{}
	if a.Status.ObservedGeneration == a.Metadata.Generation {
		for _, r := range a.Status.Controller.AgentUIDs {
			old[r.Name] = r.UID
		}
	}
	for _, full := range v.Agents {
		name := strings.TrimPrefix(full, c.cfg.AgentsNamespace+"/")
		cur := uids[name]
		prev, had := old[name]
		switch {
		case had && cur != prev: // another object stands there, or none does any more
			held = append(held, name)
			recs = append(recs, api.AgentUID{Name: name, UID: prev})
		case had:
			recs = append(recs, api.AgentUID{Name: name, UID: prev})
		case cur != "":
			recs = append(recs, api.AgentUID{Name: name, UID: cur})
		}
	}
	slices.SortFunc(recs, func(x, y api.AgentUID) int { return strings.Compare(x.Name, y.Name) })
	slices.Sort(held)
	return recs, held
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
