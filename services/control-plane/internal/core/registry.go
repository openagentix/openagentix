package core

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/plan"
	"github.com/openagentix/openagentix/services/control-plane/internal/policy"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrylink"
)

// RegistryLinker is what the core asks of the registry for a definition that names spec.toolProfileRef (ADR 0033 Amendment 10). It is registrylink.Linker. It reads
// caches only and never writes.
type RegistryLinker interface {
	Resolve(ctx context.Context, d *api.AgentDefinition, link registrylink.RunningLink) registrylink.Decision
	// ResolveString answers for a definition with the string spec.toolProfile of a profile that the chart seeded (ADR 0033 Amendment 12): a yes (no gateway, no tools:
	// the chart's own server stays the backend), a refusal, a wait or Unknown. It registers no need of a gateway. PeekString is the same answer about a spec that is
	// not the current one, and changes nothing the linker keeps for the definition.
	ResolveString(ctx context.Context, d *api.AgentDefinition) registrylink.Decision
	PeekString(ctx context.Context, d *api.AgentDefinition) registrylink.Decision
	Forget(def string)
	SetWake(func(defs []string))
	// NeedsKnown tells the linker (and through it the gateway controller) whether the core has given every definition that names a tool profile an answer in
	// this process: true after a full pass that did, false when the definitions cannot be listed. Until it is true nothing is removed for "nobody needs it".
	NeedsKnown(known bool)
}

// namesToolProfile says whether an agent runs with a registry tool profile: the spec that runs (the applied one) names it. A definition that never ran has no
// gateway that only it keeps, so it does not hold the needs back.
func namesToolProfile(d *api.AgentDefinition) bool {
	if d.Status.Controller.AppliedSpec == "" {
		return false
	}
	var s api.Spec
	return json.Unmarshal([]byte(d.Status.Controller.AppliedSpec), &s) == nil && s.ToolProfileRef != nil
}

// resolve asks the linker and records that the definition got an answer in this pass.
func (a *attempt) resolve(d *api.AgentDefinition, link registrylink.RunningLink) registrylink.Decision {
	dec := a.c.cfg.Registry.Resolve(a.ctx, d, link)
	if a.c.ps != nil {
		if a.c.ps.resolved == nil {
			a.c.ps.resolved = map[string]bool{}
		}
		a.c.ps.resolved[a.key] = true
	}
	return dec
}

// linkRuntime is optional on a Runtime: the runtime can say which rendered object holds the link of an agent's tools, and read the tool server it names from it.
// Without it a definition cannot name toolProfileRef.
type linkRuntime interface {
	ToolLinkObject(definition string) (kube.Resource, string)
	ToolLinkOf(o kube.Object) (string, bool)
}

// registryOn says whether definitions of the builtin runtime may name toolProfileRef: the registry is wired and the runtime can read its own link.
func (c *Controller) registryOn() bool {
	if c.cfg.Registry == nil {
		return false
	}
	_, ok := c.rt(api.RuntimeBuiltin).(linkRuntime)
	return ok
}

// stringMode says how a string spec.toolProfile is answered (ADR 0033 Amendment 12).
type stringMode int

const (
	// stringNot: the catalog answers, as it always did: the registry is off, the definition names no string profile, or the profile
	// is not one that the chart seeded (knowledge, notify, diagnostics, or a profile that lists a server no profile uses).
	stringNot stringMode = iota
	// stringViaRegistry: the chart seeded the profile, so the registry decides whether it may be used.
	stringViaRegistry
	// stringListUnknown: the registry is on and the catalog does not say which profiles the chart seeded (it has no registry section, or no list of profiles). Nothing is
	// answered from the catalog and nothing is stopped: a new agent waits, and one that runs keeps what it runs.
	stringListUnknown
)

// stringGoverned says how the string toolProfile of a definition is answered, for every runtime: it is the one place that decides, and plan.Build gets the answer as
// WithProfileStopped, so a runtime cannot read the profile from the catalog without passing it. It reads the catalog, which is the chart's fact about what it seeded, and nothing else.
func (c *Controller) stringGoverned(d *api.AgentDefinition) stringMode {
	if d.Spec.ToolProfile == "" || d.Spec.ToolProfileRef != nil || !c.registryOn() {
		return stringNot
	}
	r := c.cfg.Catalog.Registry
	switch {
	case r == nil || r.SeedProfiles == nil:
		return stringListUnknown
	case slices.Contains(r.SeedProfiles, d.Spec.ToolProfile):
		return stringViaRegistry
	}
	return stringNot
}

// accessRuntime is optional on a Runtime that gives tool access some other way than the link of a builtin agent: it says which stored object tells whether the agent
// runs with the access of a tool profile (the resource, its namespace and its name), and reads it.
type accessRuntime interface {
	ToolAccessObject(definition string) (kube.Resource, string, string)
	ToolAccessOf(o kube.Object) (plan.ToolAccess, bool)
}

// runsWithProfileTools says whether the object that is stored for the agent carries exactly the tools of the profile that d's string names: for the builtin runtime
// the stored link is the backend that the tools adapter gives that profile (the function plan.Build uses for a yes), for the container runtime the stored profile label,
// tool server URL and token audience are those that the plan renders for it. Another profile's tools are not this profile's. It reads that one object, and only when
// the registry says that a seeded version is deprecated (never on a normal pass), because a status field can be older than the object. An object that is not there
// or is not the definition's own says no; a runtime that cannot say, and a failed read, are errors, and the caller changes nothing.
func (a *attempt) runsWithProfileTools(d *api.AgentDefinition) (bool, error) {
	runtimeType := d.Spec.RuntimeType()
	prof, known := a.c.cfg.Tools.Profile(d.Spec.ToolProfile)
	var res kube.Resource
	var ns, name string
	var matches func(kube.Object) bool
	switch r := a.c.rt(runtimeType).(type) {
	case accessRuntime:
		res, ns, name = r.ToolAccessObject(a.name)
		matches = func(o kube.Object) bool {
			ta, ok := r.ToolAccessOf(o)
			return ok && known && prof.Workload != nil && ta.Profile == d.Spec.ToolProfile && ta.URL == prof.Workload.URL && ta.Audience == prof.Workload.Audience
		}
	case linkRuntime:
		res, name = r.ToolLinkObject(a.name)
		ns = a.ns
		matches = func(o kube.Object) bool {
			link, ok := r.ToolLinkOf(o)
			return ok && known && prof.Backend != "" && link == prof.Backend
		}
	default:
		return false, fmt.Errorf("the %s runtime cannot say what an agent runs with", runtimeType)
	}
	o, err := a.c.cfg.Kube.Get(a.ctx, res, ns, name)
	if err != nil {
		if kube.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	if !owned(o, a.d) {
		return false, nil
	}
	return matches(o), nil
}

// keepsDeprecated says whether a refusal is only that the seeded version is deprecated and the agent runs with the tools of that very profile: then they stay (a
// deprecated version keeps working for what runs and is refused for new use). A new agent, an agent without those tools in its stored object (it was stopped, or runs
// another profile), and every other refusal say no. known is false when the stored object could not be read: nothing is changed then.
func (a *attempt) keepsDeprecated(dec registrylink.Decision, d *api.AgentDefinition) (keep, known bool) {
	if dec.Kind != registrylink.KindRefuse || dec.Res.Code != registry.CodeDeprecated || !a.running {
		return false, true
	}
	has, err := a.runsWithProfileTools(d)
	if err != nil {
		a.c.cfg.Log.Warn("could not read what the agent runs with", "agent", a.name, "outcome", "registry_unknown", "err", err)
		return false, false
	}
	return has, true
}

// deprecatedCurrent is the answer of a kept deprecated version: in use, and not current.
func deprecatedCurrent(res registry.Resolution) registry.Resolution {
	res.Outcome, res.Current, res.CurrentCode, res.CurrentMessage = registry.OutcomeUse, false, registry.CodeDeprecated, res.Message
	return res
}

// resolveString asks the linker about the string of a definition and records that the definition got an answer in this pass.
func (a *attempt) resolveString(d *api.AgentDefinition) registrylink.Decision {
	dec := a.c.cfg.Registry.ResolveString(a.ctx, d)
	if a.c.ps != nil {
		if a.c.ps.resolved == nil {
			a.c.ps.resolved = map[string]bool{}
		}
		a.c.ps.resolved[a.key] = true
	}
	return dec
}

// stringStep decides what a definition with the string toolProfile of a seeded profile gets, before anything is written. A yes builds the plan exactly as the catalog
// path always did (the backend is the chart's own tool server); a stop of a running agent writes the same agent without the profile tools; a new agent that is refused
// is a violation; a wait and Unknown write nothing. Nothing here removes an agent's objects or key. The restart gate is not touched: no gateway is involved.
func (a *attempt) stringStep(mode stringMode) ([]plan.Option, *stepEnd) {
	c := a.c
	c.mark(a.key)
	if mode == stringListUnknown {
		return nil, a.hold("RegistryUnknown", "the catalog does not say which tool profiles the chart seeded, so the registry cannot answer for toolProfile "+a.d.Spec.ToolProfile+": nothing is changed, it is tried again", true)
	}
	dec := a.resolveString(a.d)
	msg := dec.Res.Message
	if dec.Message != "" {
		msg = dec.Message
	}
	switch dec.Kind {
	case registrylink.KindUse:
		a.setCurrent(dec.Res)
		return nil, nil
	case registrylink.KindRefuse:
		if !a.running {
			return nil, &stepEnd{holds: false, err: a.refusedRef([]string{"toolProfile: " + msg})}
		}
		keep, known := a.keepsDeprecated(dec, a.d)
		if !known {
			return nil, a.hold("RegistryUnknown", "what the agent runs with could not be read, so a deprecated version is not judged: nothing is changed, it is tried again", true)
		}
		if keep {
			a.setCurrent(deprecatedCurrent(dec.Res))
			return nil, nil
		}
		a.setCurrent(dec.Res)
		a.toolStop = &dec.Res
		return []plan.Option{plan.WithProfileStopped(true)}, nil
	case registrylink.KindAwait:
		return nil, a.hold("AwaitingApproval", msg, false)
	}
	return nil, a.hold("RegistryUnknown", msg, true)
}

// previousStringOptions is the answer of the registry for the string toolProfile of the previous generation, which keeps running while an edit is refused. ok is false
// when there is no answer that can be used: nothing is written and nothing is removed. stateful is true when the refused edit is not itself a reference (then the linker's
// record of the definition is the string's); false asks without changing it.
func (a *attempt) previousStringOptions(pd *api.AgentDefinition, stateful bool) ([]plan.Option, bool) {
	switch a.c.stringGoverned(pd) {
	case stringNot:
		return nil, true
	case stringListUnknown:
		return nil, false
	}
	var dec registrylink.Decision
	if stateful {
		dec = a.resolveString(pd)
	} else {
		dec = a.c.cfg.Registry.PeekString(a.ctx, pd)
	}
	switch dec.Kind {
	case registrylink.KindUse:
		return nil, true
	case registrylink.KindRefuse:
		keep, known := a.keepsDeprecated(dec, pd)
		if !known {
			return nil, false
		}
		if keep {
			return nil, true
		}
		a.toolStop = &dec.Res
		return []plan.Option{plan.WithProfileStopped(true)}, true
	}
	return nil, false
}

// ---- the targeted pass ----

// Wake asks for a pass over the named definitions ("namespace/name") and over nothing else, which is what one registry event costs: one list and the
// definitions that use the profile. It never blocks.
func (c *Controller) Wake(defs []string) {
	c.smu.Lock()
	if c.dirty == nil {
		c.dirty = map[string]bool{}
	}
	for _, d := range defs {
		c.dirty[d] = true
	}
	c.smu.Unlock()
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
}

// takeDirty returns the definitions that were woken since the last call, and clears the set.
func (c *Controller) takeDirty() map[string]bool {
	c.smu.Lock()
	defer c.smu.Unlock()
	d := c.dirty
	c.dirty = nil
	return d
}

// pace waits until a status patch of a targeted pass may go: the patches are at most agentStatusRate a second (controlPlane.registry.agentStatusRate).
func (c *Controller) pace(ctx context.Context) {
	if c.cfg.StatusGap <= 0 || !c.targeted {
		return
	}
	c.pmu.Lock()
	at := c.lastPatch.Add(c.cfg.StatusGap)
	if now := time.Now(); at.Before(now) {
		at = now
	}
	c.lastPatch = at
	c.pmu.Unlock()
	sleep(ctx, time.Until(at))
}

// ---- one definition ----

// stepEnd says that the pass over a definition is finished without a write of its objects.
type stepEnd struct {
	holds bool
	err   error
}

// runningLink reads, from the rendered AgentTemplate in the definition's namespace (an object the controller made and owns, and that teams cannot write), the
// name of the tool server the agent runs with. Found is false when there is none, or it is not the definition's own.
func (a *attempt) runningLink() (registrylink.RunningLink, error) {
	lr, ok := a.c.rt(api.RuntimeBuiltin).(linkRuntime)
	if !ok || !a.running {
		return registrylink.RunningLink{}, nil
	}
	res, name := lr.ToolLinkObject(a.name)
	o, err := a.c.cfg.Kube.Get(a.ctx, res, a.ns, name)
	if err != nil {
		if kube.IsNotFound(err) {
			return registrylink.RunningLink{}, nil
		}
		return registrylink.RunningLink{}, err
	}
	if !owned(o, a.d) {
		return registrylink.RunningLink{}, nil
	}
	gw, ok := lr.ToolLinkOf(o)
	return registrylink.RunningLink{Gateway: gw, Found: ok}, nil
}

// appliedSpec is the spec of the applied generation, from status.controller. It says only what the controller wrote there; it never says what runs.
func (a *attempt) appliedSpec() (api.Spec, bool) {
	var s api.Spec
	if a.st.Controller.AppliedSpec == "" || json.Unmarshal([]byte(a.st.Controller.AppliedSpec), &s) != nil {
		return s, false
	}
	return s, true
}

// toolReason is the ToolsAvailable reason of a stop.
func toolReason(code string) string {
	switch code {
	case registry.CodeToolRetired:
		return "ToolRetired"
	case registry.CodeToolBlocked:
		return "ToolBlocked"
	}
	return "ToolStopped"
}

// applyToolStop says, when the registry stopped the profile tools of a running agent, that the tools are not available and why: the agent and its key stay
// (ADR 0033 Amendment 10, point 3).
func (a *attempt) applyToolStop() {
	if s := a.toolStop; s != nil {
		a.set(api.CondToolsAvailable, "False", toolReason(s.Code), s.Message)
	}
}

// setCurrent sets the RegistryCurrent condition from the answer of the decision logic.
func (a *attempt) setCurrent(res registry.Resolution) {
	switch {
	case res.Outcome == registry.OutcomeRefused:
		reason := res.Code
		if !api.ValidReason(api.CondRegistryCurrent, reason) {
			reason = toolReason(res.Code)
		}
		a.set(api.CondRegistryCurrent, "False", reason, res.Message)
	case res.Current:
		a.set(api.CondRegistryCurrent, "True", "Current", res.Message)
	default:
		reason := res.CurrentCode
		if !api.ValidReason(api.CondRegistryCurrent, reason) || reason == "Current" {
			reason = "Lapsed"
		}
		a.set(api.CondRegistryCurrent, "False", reason, res.CurrentMessage)
	}
}

// registryStep decides what a definition that names toolProfileRef gets, before anything is written. It returns the options of the plan when the pass goes on
// to apply, or stepEnd when it is over. Nothing here removes an agent's objects or key: a reason of the registry is never a reason to remove an agent
// (the stop of profile tools is a write of the same agent without them).
func (a *attempt) registryStep() ([]plan.Option, *stepEnd) {
	c := a.c
	c.mark(a.key)
	link, lerr := a.runningLink()
	var dec registrylink.Decision
	if lerr != nil {
		c.cfg.Log.Warn("could not read the rendered tool link", "agent", a.name, "outcome", "registry_unknown", "err", lerr)
		dec = registrylink.Decision{Kind: registrylink.KindUnknown, Message: "the tool link that the agent runs with could not be read: nothing is changed, it is tried again"}
	} else {
		dec = a.resolve(a.d, link)
	}
	prev, hasPrev := a.appliedSpec()
	legacy := a.running && hasPrev && prev.ToolProfileRef == nil // what runs came from toolProfile: the registry has no say over it
	msg := dec.Res.Message
	if dec.Message != "" {
		msg = dec.Message
	}
	if usesGateway(dec) && len(dec.Tools) == 0 {
		// second line of defence: the linker does not produce this, and a link with a gateway name and no tools would make the agent look new on the next pass
		return nil, a.hold("RegistryUnknown", "the registry named a tool gateway with no tools: nothing is changed, it is tried again", true)
	}
	switch dec.Kind {
	case registrylink.KindUse, registrylink.KindKeep:
		a.setCurrent(dec.Res)
		return []plan.Option{plan.WithRegistryTools(dec.Gateway, dec.Tools)}, nil
	case registrylink.KindKeepPrevious:
		a.setCurrent(dec.Res)
		if legacy || !hasPrev {
			return nil, a.hold("RegistryUnknown", "what the agent runs could not be shown: nothing is changed", true)
		}
		return nil, a.keepPreviousRef(prev, []string{"toolProfileRef: " + msg}, plan.WithRegistryTools(dec.Gateway, dec.Tools))
	case registrylink.KindStop:
		return a.stopTools(dec)
	case registrylink.KindRefuse:
		switch {
		case !a.running:
			return nil, &stepEnd{holds: false, err: a.refusedRef([]string{"toolProfileRef: " + msg})}
		case legacy:
			return nil, a.keepPreviousRef(prev, []string{"toolProfileRef: " + msg})
		}
		return a.stopTools(dec)
	case registrylink.KindAwait, registrylink.KindGatewayWait:
		reason := "AwaitingApproval"
		if dec.Kind == registrylink.KindGatewayWait {
			reason = "ToolGatewayNotReady"
		}
		if legacy {
			return nil, a.keepPreviousRef(prev, []string{"toolProfileRef: " + msg})
		}
		return nil, a.hold(reason, msg, false)
	}
	return nil, a.hold("RegistryUnknown", msg, true)
}

// usesGateway says whether a decision keeps or uses a tool gateway (it names one).
func usesGateway(dec registrylink.Decision) bool {
	switch dec.Kind {
	case registrylink.KindUse, registrylink.KindKeep, registrylink.KindKeepPrevious:
		return dec.Gateway != ""
	}
	return false
}

// stopTools writes the same agent with no profile tools: its objects and its key stay (Amendment 10, point 3).
func (a *attempt) stopTools(dec registrylink.Decision) ([]plan.Option, *stepEnd) {
	a.setCurrent(dec.Res)
	a.toolStop = &dec.Res
	return []plan.Option{plan.WithRegistryTools("", nil)}, nil
}

// hold ends a pass with no write of objects. A new agent says why it waits (Ready=False); one that runs keeps its last state and says so in RegistryCurrent.
func (a *attempt) hold(reason, msg string, unknown bool) *stepEnd {
	if a.running {
		a.set(api.CondRegistryCurrent, "Unknown", "RegistryUnknown", clip(msg, maxMessageRunes))
		return &stepEnd{holds: true, err: a.finish("registry_hold", retryFlat, "reason", reason)}
	}
	a.unknownIfAbsent(api.CondKeyReady, "NotApplied")
	a.set(api.CondApplied, "False", "NotApplied", "waiting for the registry: "+msg)
	a.set(api.CondReady, "False", reason, msg)
	if unknown {
		a.set(api.CondRegistryCurrent, "Unknown", "RegistryUnknown", clip(msg, maxMessageRunes))
	}
	return &stepEnd{holds: true, err: a.finish("registry_wait", retryFlat, "reason", reason)}
}

// refusedRef is the refusal of a new agent: a violation, and only a status (nothing runs, nothing is written).
func (a *attempt) refusedRef(violations []string) error {
	return a.refused(violations, a.earlier)
}

// keepPreviousRef keeps the previous generation running when a change of the reference is refused or waits. The previous spec is built again with the same
// rules as before (and with the link it runs, when it names one); if it cannot be built or no longer passes the policy, nothing is written and the status says
// so: a reason of the registry is never a reason to remove an agent.
func (a *attempt) keepPreviousRef(prev api.Spec, violations []string, opts ...plan.Option) *stepEnd {
	c := a.c
	pd := *a.d
	pd.Spec = prev
	if len(policy.Validate(policy.Input{Def: &pd, Catalog: c.cfg.Catalog, Policy: c.cfg.Policy, Tools: c.cfg.Tools, Earlier: a.earlier, EarlierContainers: a.earlierC, RegistryRefs: c.registryOn()})) > 0 {
		return a.hold("RegistryUnknown", "the previous generation no longer passes the policy: nothing is changed", true)
	}
	if prev.ToolProfileRef == nil && len(opts) == 0 {
		// the previous generation names a string profile: the registry has its say over it when the chart seeded the profile (Amendment 12). The reference that is
		// being refused is the linker's record of the definition, so this only asks.
		so, ok := a.previousStringOptions(&pd, false)
		if !ok {
			return a.hold("RegistryUnknown", "the registry gave no answer for the previous generation: nothing is changed", true)
		}
		opts = so
	}
	pp, err := plan.Build(&pd, c.cfg.Catalog, c.cfg.Tools, c.cfg.Policy, opts...)
	if err != nil {
		return a.hold("RegistryUnknown", "the previous generation cannot be built again: nothing is changed", true)
	}
	a.st.Violations = violations
	a.set(api.CondAccepted, "False", "PolicyViolation", fmt.Sprintf("%d rule(s) refused; see status.violations", len(violations)))
	return &stepEnd{holds: true, err: a.keepPrevious(pp, violations)}
}

// previousOptions is the link of the previous generation when a refusal of the definition's edit (not of the registry) keeps it running: the previous spec may
// name toolProfileRef, and then its plan needs the answer of the registry. What it gets is decided like any other pass. An answer that is not a yes keeps
// what runs as it is and writes nothing; a stop writes the agent without its profile tools.
func (a *attempt) previousOptions(pd *api.AgentDefinition) ([]plan.Option, bool) {
	if pd.Spec.ToolProfileRef == nil && a.c.registryOn() {
		return a.previousStringOptions(pd, true)
	}
	if pd.Spec.ToolProfileRef == nil || !a.c.registryOn() {
		return nil, true
	}
	link, err := a.runningLink()
	if err != nil {
		return nil, false
	}
	dec := a.resolve(pd, link)
	if usesGateway(dec) && len(dec.Tools) == 0 {
		return nil, false
	}
	switch dec.Kind {
	case registrylink.KindUse, registrylink.KindKeep, registrylink.KindKeepPrevious:
		return []plan.Option{plan.WithRegistryTools(dec.Gateway, dec.Tools)}, true
	case registrylink.KindStop, registrylink.KindRefuse:
		a.toolStop = &dec.Res
		return []plan.Option{plan.WithRegistryTools("", nil)}, true
	}
	return nil, false
}

// mark records that the linker knows a definition; unlink and forgetLinks tell it to drop one, so that what it keeps is bounded by the definitions that exist.
func (c *Controller) mark(key string) {
	c.smu.Lock()
	c.linked[key] = true
	c.smu.Unlock()
}

func (c *Controller) unlink(key string) {
	if c.cfg.Registry == nil {
		return
	}
	c.smu.Lock()
	was := c.linked[key]
	delete(c.linked, key)
	c.smu.Unlock()
	if was {
		c.cfg.Registry.Forget(key)
	}
}

func (c *Controller) forgetLinks(live map[string]bool) {
	if c.cfg.Registry == nil {
		return
	}
	c.smu.Lock()
	var gone []string
	for k := range c.linked {
		if !live[k] {
			gone = append(gone, k)
		}
	}
	c.smu.Unlock()
	for _, k := range gone {
		c.unlink(k)
	}
}
