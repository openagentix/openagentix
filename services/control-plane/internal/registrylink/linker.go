// Package registrylink decides what an AgentDefinition that names spec.toolProfileRef gets from the governed registry (ADR 0033 Amendment 10). It holds
// platform words only: the tool gateway and the link to it are described by what they do, and every upstream object is the adapters'.
//
// It is the one place that turns the decision logic (registry.Resolve) into what the core writes. It adds three things to Resolve and nothing else:
//   - where "what the agent runs" comes from: the gateway the rendered runtime object names, read from the gateway controller's cache of objects in the
//     tools namespace, where teams cannot write. Never a status field, never the applied spec;
//   - the memory of a stop: a change from a stop to a yes or a keep first asks whether the namespace is being deleted (Amendment 10, point 4);
//   - the index from a profile to the definitions that use it, so that one registry event touches only those (point 9).
package registrylink

import (
	"context"
	"encoding/json"
	"slices"
	"sync"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registryctl"
)

// Registry is what the linker reads from the status controller of the registry (registryctl.Controller).
type Registry interface {
	Ready() bool
	Served(ns string) bool
	// Profile is the evaluation of one profile item. Within one state of the caches the same item gives the same pointer.
	Profile(ns, name string) (*registry.ItemResult, registryctl.Presence)
	// Lookup tells an object that is gone from a loaded namespace from a namespace that is not loaded.
	Lookup(ns, kind, name string) registryctl.Presence
	// Terminating says whether a served namespace is being deleted. An error is unknown, never "no".
	Terminating(ctx context.Context, ns string) (bool, error)
	OnChange(func(registryctl.Key))
}

// GatewayFact is what the gateway controller knows of one tool gateway of its own: the identity it carries (from the tools namespace, which teams cannot
// write), whether it reports ready, and the tool names as an agent sees them.
type GatewayFact struct {
	Namespace, Profile, Version, Hash string
	Ready                             bool
	Tools                             []string
}

// Gateways is what the linker reads from, and tells, the gateway controller (registrygw.Reconciler).
type Gateways interface {
	// Ready says whether every cache of the gateway controller is in sync.
	Ready() bool
	// Name is the derived name of the gateway of a profile version.
	Name(ns, profile, version string) string
	// Gateway reads a gateway of the controller's own by name from its cache. ok is false when there is none.
	Gateway(name string) (GatewayFact, bool)
	// Need says which version of which profile a definition needs a gateway for (and replaces what it said before for that definition); Release withdraws it.
	Need(def, ns, profile, version string)
	Release(def string)
	// SetMayNeed says that a definition gave no answer (Unknown), so it may need a gateway of each profile in marks (at most two: the profile of its reference
	// and the one it runs): no gateway of those profiles is removed for "nobody needs it" until the definition has a definite answer (Need or Release clears
	// them). Unknown is never "no". The call replaces the marks the definition had, in one step: a profile that is in both sets is never without its mark in
	// between, and only a profile that lost its mark is looked at again (ADR 0033 Amendment 12, point 8).
	SetMayNeed(def string, marks []Mark)
	// NeedsKnown tells the gateway controller whether the needs it was given are complete: true after the core finished one full pass over every definition in
	// this process, false when it could not list them. Until it is true no gateway is removed for "nobody needs it" (a stop of the decision logic still removes).
	NeedsKnown(known bool)
}

// Mark is a profile item that a definition without an answer may need a gateway of.
type Mark struct{ Namespace, Profile string }

// Config of the linker.
type Config struct {
	Reg      Registry
	Gateways Gateways
	// Platform is the platform namespace; Served the namespaces the registry serves; Allow the policy allow-list (controlPlane.policy.allowedProfiles).
	Platform string
	Served   []string
	Allow    []string
}

// Kind is what the core does.
type Kind string

const (
	// KindNone: the definition has no toolProfileRef. The linker does nothing.
	KindNone Kind = ""
	// KindUse: write the current spec with Gateway and Tools; the registry condition is Res.Current.
	KindUse Kind = "Use"
	// KindKeep: write the current spec with the running Gateway and Tools; the registry condition is Res.Current (false for a deprecated or lapsed version).
	KindKeep Kind = "Keep"
	// KindKeepPrevious: the changed reference is refused or waits, and nothing that runs must stop: the previous spec keeps running (the refused path).
	KindKeepPrevious Kind = "KeepPrevious"
	// KindAwait: a new agent waits for an approval. Nothing is written.
	KindAwait Kind = "Await"
	// KindGatewayWait: the version is approved and its gateway is not ready (or not there yet). A new agent waits; a running one keeps its link (Gateway).
	KindGatewayWait Kind = "GatewayWait"
	// KindStop: a running agent must stop its profile tools (retired, blocked, gone, or no longer admitted). It is written with no profile tools.
	KindStop Kind = "Stop"
	// KindRefuse: a new agent (or one with nothing provable running) is refused: a violation, and nothing is written.
	KindRefuse Kind = "Refuse"
	// KindUnknown: a fact is missing. Nothing changes.
	KindUnknown Kind = "Unknown"
)

// RunningLink is what the core read from the rendered runtime object of the definition: the name of the tool server it points at. Found is false when the
// object is missing, is not the definition's own, or names no tool server.
type RunningLink struct {
	Gateway string
	Found   bool
}

// Decision is what the linker returns.
type Decision struct {
	Kind Kind
	// Res is the answer of the decision logic (codes and sentences for the conditions).
	Res registry.Resolution
	// Gateway is the name of the tool gateway to link to, and Tools its tool names (agent side). Set for Use, Keep, KeepPrevious and, when the agent runs, GatewayWait.
	Gateway string
	Tools   []string
	// Running is true when the agent has a provable running link (so what it gets is a keep, never a creation).
	Running bool
	// Message is the sentence for a wait the logic does not make (gateway not ready, registry not ready).
	Message string
}

// Linker resolves references. It is safe for concurrent use.
type Linker struct {
	cfg Config

	mu   sync.Mutex
	last map[string]bool                         // definition -> its last outcome was a stop
	idx  map[registryctl.Key]map[string]struct{} // profile item -> the definitions that use it (the referenced item and the running one)
	defs map[string][]registryctl.Key            // definition -> the keys it is in
	refd map[string]bool                         // definition -> its last stateful answer was for toolProfileRef (so it may hold a need of a gateway); bounded by the definitions
	wake func(defs []string)
}

// New builds a linker and registers its change hook with the registry controller, so it must be called before that controller runs.
func New(cfg Config) *Linker {
	l := &Linker{cfg: cfg, last: map[string]bool{}, idx: map[registryctl.Key]map[string]struct{}{}, defs: map[string][]registryctl.Key{}, refd: map[string]bool{}}
	cfg.Reg.OnChange(l.changed)
	return l
}

// SetWake registers the function the linker calls with the definitions (as "namespace/name") that a registry event touched. The core sets it before it runs.
func (l *Linker) SetWake(f func(defs []string)) {
	l.mu.Lock()
	l.wake = f
	l.mu.Unlock()
}

// NeedsKnown is called by the core at the end of a full pass (true: it listed every definition and every one that names a tool profile got an answer) and when
// its list fails (false). It is passed on to the gateway controller.
func (l *Linker) NeedsKnown(known bool) { l.cfg.Gateways.NeedsKnown(known) }

// Touch is called by the gateway controller when what it says of a gateway of the profile item changed: the definitions that use the item are woken, as for an
// event of the registry.
func (l *Linker) Touch(k registryctl.Key) { l.changed(k) }

func (l *Linker) changed(k registryctl.Key) {
	l.mu.Lock()
	var defs []string
	for d := range l.idx[k] {
		defs = append(defs, d)
	}
	f := l.wake
	l.mu.Unlock()
	if f != nil && len(defs) > 0 {
		slices.Sort(defs)
		f(defs)
	}
}

// Forget drops everything the linker keeps for a definition that is gone.
func (l *Linker) Forget(def string) {
	l.mu.Lock()
	delete(l.last, def)
	delete(l.refd, def)
	l.unindex(def)
	l.mu.Unlock()
	l.cfg.Gateways.Release(def)
}

func (l *Linker) unindex(def string) {
	for _, k := range l.defs[def] {
		delete(l.idx[k], def)
		if len(l.idx[k]) == 0 {
			delete(l.idx, k)
		}
	}
	delete(l.defs, def)
}

func (l *Linker) index(def string, keys ...registryctl.Key) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.unindex(def)
	for _, k := range keys {
		if l.idx[k] == nil {
			l.idx[k] = map[string]struct{}{}
		}
		l.idx[k][def] = struct{}{}
	}
	l.defs[def] = keys
}

func itemKey(ns, name string) registryctl.Key {
	return registryctl.Key{NS: ns, Kind: api.ToolProfileKind, Name: name}
}

// appliedRef is the reference of the applied spec (status.controller.appliedSpec). It is a claim that a tenant's status patch could change, so it only
// chooses between "changed" and "unchanged" (and only when the gateway agrees), and never says what runs.
func appliedRef(d *api.AgentDefinition) *api.ToolProfileRef {
	if d.Status.Controller.AppliedSpec == "" {
		return nil
	}
	var s api.Spec
	if json.Unmarshal([]byte(d.Status.Controller.AppliedSpec), &s) != nil {
		return nil
	}
	return s.ToolProfileRef
}

func unknown(msg string) Decision {
	return Decision{Kind: KindUnknown, Res: registry.Resolution{Outcome: registry.OutcomeUnknown, Code: registry.CodeUnknown, Message: msg}, Message: msg}
}

// Resolve decides what the definition gets. It reads caches only. It never writes.
func (l *Linker) Resolve(ctx context.Context, d *api.AgentDefinition, link RunningLink) Decision {
	ref := d.Spec.ToolProfileRef
	if ref == nil {
		return Decision{}
	}
	def := d.Metadata.Namespace + "/" + d.Metadata.Name
	cfg := l.cfg
	if !cfg.Reg.Ready() || !cfg.Gateways.Ready() {
		l.mayNeed(def, d)
		return unknown("the registry is not ready yet (its caches are not in sync): nothing is changed, try again")
	}
	in := registry.ResolveInput{
		Ref:               registry.Reference{Namespace: ref.Namespace, Name: ref.Name, Version: ref.Version},
		PlatformNamespace: cfg.Platform, ServedNamespaces: cfg.Served, Allow: cfg.Allow, New: true,
	}
	if p, pres := cfg.Reg.Profile(ref.Namespace, ref.Name); pres != registryctl.NotLoaded {
		in.Profile = p
	}
	// what runs: only a gateway that the gateway controller made, of the profile the applied reference names
	keys := []registryctl.Key{itemKey(ref.Namespace, ref.Name)}
	var runGW string
	if ar := appliedRef(d); ar != nil && link.Found {
		gf, ok := cfg.Gateways.Gateway(link.Gateway)
		if !ok {
			// The gateway of a version that stops is removed by the gateway controller at once, so the name in the link may be in no cache any more. The agent is
			// still the one that ran it when the name is the derived name of a version of the profile the applied reference names (a name that a hash of the
			// namespace, the profile and the version makes: nobody can write one that matches another version's). Otherwise it is new.
			gf, ok = l.identify(ar, link.Gateway)
		}
		if ok && gf.Namespace == ar.Namespace && gf.Profile == ar.Name && gf.Version != "" && gf.Hash != "" {
			arVersion := ar.Version
			if arVersion != "" && arVersion != gf.Version {
				// The applied reference pins a version that may keep running, and the running gateway is another version's: the gateway says what runs, and
				// the reference counts as changed, so it gets what a new agent with it gets (ADR 0033 Amendment 10, point 2). A pinned agent that was moved off a
				// version that had to stop is not this case: that version could not be the one that runs.
				arVersion = gf.Version
			}
			run := &registry.Running{Ref: registry.Reference{Namespace: ar.Namespace, Name: ar.Name, Version: arVersion}, Profile: gf.Profile, Version: gf.Version, Hash: gf.Hash}
			in.New, in.Running, runGW = false, run, link.Gateway
			if ar.Namespace == ref.Namespace && ar.Name == ref.Name {
				in.RunningProfile = in.Profile // one copy: the same pointer for both inputs (Amendment 10, point 2)
			} else {
				keys = append(keys, itemKey(ar.Namespace, ar.Name))
				if p, pres := cfg.Reg.Profile(ar.Namespace, ar.Name); pres != registryctl.NotLoaded {
					in.RunningProfile = p
				}
			}
			in.RunningGone = cfg.Reg.Lookup(ar.Namespace, api.ToolProfileVersionKind, api.VersionObjectName(gf.Profile, gf.Version)) == registryctl.Absent
		}
	}
	l.index(def, keys...)
	l.mu.Lock()
	l.refd[def] = true
	l.mu.Unlock()
	res := registry.Resolve(in)
	dec := l.decide(ctx, def, in, res, runGW)
	if dec.Kind == KindUnknown {
		l.mayNeed(def, d)
	}
	// Remember whether this was a stop, and tell the gateway controller what the definition needs: a version that keeps running or is used, and nothing else.
	l.mu.Lock()
	switch dec.Kind {
	case KindUnknown, KindGatewayWait:
		// nothing is learned from an answer that is not an answer
	default:
		l.last[def] = dec.Kind == KindStop || dec.Kind == KindRefuse
	}
	l.mu.Unlock()
	switch dec.Kind {
	case KindUse, KindKeep, KindKeepPrevious, KindGatewayWait:
		if dec.Res.Profile != "" && dec.Res.Version != "" {
			cfg.Gateways.Need(def, dec.Res.Namespace, dec.Res.Profile, dec.Res.Version)
		}
	case KindStop, KindRefuse, KindAwait:
		cfg.Gateways.Release(def)
	}
	return dec
}

// ResolveString decides what a definition with the string spec.toolProfile gets when the registry governs that profile (ADR 0033 Amendment 12). The core calls it only
// for a name that the catalog lists as seeded by the chart. The string can only ever mean the item of that name in the platform namespace with a chart- version: the
// decision logic is given FromString, and nothing of a team namespace is read. What it gets is a yes (KindUse) or a refusal (KindRefuse: the core stops the
// profile tools of an agent that runs, and refuses one that never ran), a wait for an approval (KindAwait) or Unknown. It names no gateway and no tools: the chart's
// own tool server serves a seeded profile, and the controller renders no gateway for it. So it never registers a need, and never marks one; the only call to the gateway
// controller is the withdrawal of what the definition needed as a toolProfileRef agent before, and the keeping of the mark of the reference it still runs when it has
// no answer. It reads caches only and never writes. It returns KindNone for a definition that is not a string (toolProfileRef wins).
func (l *Linker) ResolveString(ctx context.Context, d *api.AgentDefinition) Decision {
	if d.Spec.ToolProfileRef != nil || d.Spec.ToolProfile == "" {
		return Decision{}
	}
	def := d.Metadata.Namespace + "/" + d.Metadata.Name
	dec, key := l.stringAnswer(ctx, def, d.Spec.ToolProfile)
	l.index(def, key)
	l.mu.Lock()
	wasRef := l.refd[def]
	if dec.Kind != KindUnknown {
		if !(dec.Kind == KindRefuse && dec.Res.Code == registry.CodeDeprecated) {
			// a deprecated version is refused for new use and is not a stop: what the core keeps of it is the core's, so the memory of an earlier stop stays as it is
			l.last[def] = dec.Kind == KindRefuse
		}
		delete(l.refd, def)
	}
	l.mu.Unlock()
	switch {
	case dec.Kind != KindUnknown && wasRef:
		// the definition was a reference agent: what it needed of a gateway is withdrawn, and nothing else is ever registered for a string
		l.cfg.Gateways.Release(def)
	case dec.Kind == KindUnknown:
		// an agent that still runs a gateway of its applied reference may still need it: that mark, and no other
		if ar := appliedRef(d); ar != nil {
			l.cfg.Gateways.SetMayNeed(def, []Mark{{ar.Namespace, ar.Name}})
			// remember that this answer marked, so the next definite one takes the mark back (after a restart nothing else says the definition was a reference)
			l.mu.Lock()
			l.refd[def] = true
			l.mu.Unlock()
		}
	}
	return dec
}

// PeekString is the same answer as ResolveString for the string of the definition's spec, for a caller that asks about a spec that is not the current one (the
// previous generation that keeps running while the edit is refused). It changes nothing the linker keeps for the definition, except that an event of the profile item
// wakes the definition too.
func (l *Linker) PeekString(ctx context.Context, d *api.AgentDefinition) Decision {
	if d.Spec.ToolProfileRef != nil || d.Spec.ToolProfile == "" {
		return Decision{}
	}
	def := d.Metadata.Namespace + "/" + d.Metadata.Name
	dec, key := l.stringAnswer(ctx, def, d.Spec.ToolProfile)
	l.mu.Lock()
	if !slices.Contains(l.defs[def], key) {
		if l.idx[key] == nil {
			l.idx[key] = map[string]struct{}{}
		}
		l.idx[key][def] = struct{}{}
		l.defs[def] = append(l.defs[def], key)
	}
	l.mu.Unlock()
	return dec
}

// stringAnswer is the decision for the string toolProfile name. It reads the memory of a stop and changes nothing.
func (l *Linker) stringAnswer(ctx context.Context, def, name string) (Decision, registryctl.Key) {
	cfg := l.cfg
	key := itemKey(cfg.Platform, name)
	if !cfg.Reg.Ready() {
		return unknown("the registry is not ready yet (its caches are not in sync): nothing is changed, try again"), key
	}
	in := registry.ResolveInput{
		Ref:               registry.Reference{Name: name, FromString: true},
		PlatformNamespace: cfg.Platform, ServedNamespaces: cfg.Served, Allow: cfg.Allow, New: true,
	}
	if p, pres := cfg.Reg.Profile(cfg.Platform, name); pres != registryctl.NotLoaded {
		in.Profile = p
	}
	res := registry.Resolve(in)
	d := Decision{Res: res}
	switch res.Outcome {
	case registry.OutcomeUse:
	case registry.OutcomeAwaiting:
		d.Kind = KindAwait
		return d, key
	case registry.OutcomeRefused:
		d.Kind = KindRefuse
		return d, key
	default: // Unknown, and a Keep that a definition with nothing applied cannot get
		d.Kind, d.Message = KindUnknown, res.Message
		if res.Message == "" {
			d.Message = "the registry gave no answer: nothing is changed, try again"
		}
		return d, key
	}
	// a change from a stop to a yes first reads the phase of the namespace the answer names (Amendment 10, point 4)
	l.mu.Lock()
	wasStop := l.last[def]
	l.mu.Unlock()
	if wasStop {
		if term, err := cfg.Reg.Terminating(ctx, res.Namespace); term || err != nil {
			return unknown("the answer changed from a stop to a yes, and the namespace " + res.Namespace + " is being deleted or its phase cannot be read: the stop stays"), key
		}
	}
	d.Kind = KindUse
	return d, key
}

// identify finds the version of the profile that the applied reference names whose gateway has this name. Only the registry's own evaluation of the profile is
// read (the version objects of the served namespaces), and the derived name is the gateway controller's.
func (l *Linker) identify(ar *api.ToolProfileRef, gateway string) (GatewayFact, bool) {
	p, pres := l.cfg.Reg.Profile(ar.Namespace, ar.Name)
	if pres == registryctl.NotLoaded || p == nil {
		return GatewayFact{}, false
	}
	for _, v := range p.Versions {
		if v.Hash != "" && v.Version != "" && l.cfg.Gateways.Name(ar.Namespace, ar.Name, v.Version) == gateway {
			return GatewayFact{Namespace: ar.Namespace, Profile: ar.Name, Version: v.Version, Hash: v.Hash}, true
		}
	}
	return GatewayFact{}, false
}

// mayNeed tells the gateway controller that a definition without an answer may need gateways of the profiles it names (its reference and its applied one).
// The set replaces the earlier one, so it never has more than two marks, whatever the number of edits (ADR 0033 Amendment 12, point 8).
func (l *Linker) mayNeed(def string, d *api.AgentDefinition) {
	var marks []Mark
	if ref := d.Spec.ToolProfileRef; ref != nil {
		marks = append(marks, Mark{ref.Namespace, ref.Name})
	}
	if ar := appliedRef(d); ar != nil && (d.Spec.ToolProfileRef == nil || ar.Namespace != d.Spec.ToolProfileRef.Namespace || ar.Name != d.Spec.ToolProfileRef.Name) {
		marks = append(marks, Mark{ar.Namespace, ar.Name})
	}
	l.cfg.Gateways.SetMayNeed(def, marks)
}

func (l *Linker) decide(ctx context.Context, def string, in registry.ResolveInput, res registry.Resolution, runGW string) Decision {
	running := in.Running != nil
	d := Decision{Res: res, Running: running}
	switch res.Outcome {
	case registry.OutcomeUnknown:
		d.Kind, d.Message = KindUnknown, res.Message
		return d
	case registry.OutcomeAwaiting:
		d.Kind = KindAwait
		return d
	case registry.OutcomeRefused:
		if running {
			d.Kind = KindStop
		} else {
			d.Kind = KindRefuse
		}
		return d
	}
	// Use or Keep. A change from a stop to a yes first reads the phase of the namespace the answer names: a Retired approval that was deleted with its
	// namespace must never bring a version back (Amendment 10, point 4).
	l.mu.Lock()
	wasStop := l.last[def]
	l.mu.Unlock()
	if wasStop {
		if term, err := l.cfg.Reg.Terminating(ctx, res.Namespace); term || err != nil {
			return unknown("the answer changed from a stop to a yes, and the namespace " + res.Namespace + " is being deleted or its phase cannot be read: the stop stays")
		}
	}
	name := l.cfg.Gateways.Name(res.Namespace, res.Profile, res.Version)
	gf, ok := l.cfg.Gateways.Gateway(name)
	ready := ok && gf.Ready && gf.Namespace == res.Namespace && gf.Profile == res.Profile && gf.Version == res.Version && len(gf.Tools) > 0
	if res.Outcome == registry.OutcomeKeep && res.Code == registry.CodePreviousGenerationRunning {
		// the previous generation keeps running, with the link it has
		g, ok := l.cfg.Gateways.Gateway(runGW)
		if !ok || !g.Ready || len(g.Tools) == 0 {
			// the running gateway is not in the cache (after a restart, or removed by hand) or cannot be read as ready: nothing is written, because a template
			// with the name of a gateway and no tools would make the agent look new on the next pass. The need is registered, so the gateway is made again.
			d.Kind, d.Gateway = KindGatewayWait, runGW
			d.Message = "the tool gateway that the agent runs with is being restored: the tools stay as they are and nothing is changed"
			return d
		}
		d.Kind, d.Gateway, d.Tools = KindKeepPrevious, runGW, slices.Clone(g.Tools)
		return d
	}
	if !ready {
		if running && runGW != "" {
			// the new version has no working gateway yet: what runs keeps its link, and the need is registered so that the gateway is made
			d.Kind, d.Gateway = KindGatewayWait, runGW
			if g, ok := l.cfg.Gateways.Gateway(runGW); ok {
				d.Tools = slices.Clone(g.Tools)
			}
		} else {
			d.Kind = KindGatewayWait
		}
		d.Message = "the tool gateway of version " + res.Version + " of the tool profile " + res.Profile + " is not ready yet (the approval is not the wait): the tools are linked when it is"
		return d
	}
	d.Gateway, d.Tools = name, slices.Clone(gf.Tools)
	slices.Sort(d.Tools)
	if res.Outcome == registry.OutcomeKeep {
		d.Kind = KindKeep
	} else {
		d.Kind = KindUse
	}
	return d
}
