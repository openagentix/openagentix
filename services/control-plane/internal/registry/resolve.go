package registry

import (
	"strings"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// Reference is what a definition names: spec.toolProfileRef, or the string spec.toolProfile.
type Reference struct {
	Namespace string
	Name      string
	Version   string // "" means the version the profile serves
	// FromString is true for the string spec.toolProfile. It names only a chart-managed profile of that name in the platform
	// namespace (a version string that starts with chart-), never a team item of the same name. Namespace is then ignored.
	FromString bool
}

// Running is what an applied definition runs today. It must come from objects the controller itself rendered, never from a status field.
type Running struct {
	// Ref is the reference the applied definition had.
	Ref Reference
	// Profile and Version are what it resolved to (the profile item name and its version string), and Hash is the hash of that
	// version's content when it was rendered. An agent keeps a version only when name and hash both match.
	Profile string
	Version string
	Hash    string
}

// ResolveInput is the input of Resolve.
type ResolveInput struct {
	Ref               Reference
	PlatformNamespace string
	ServedNamespaces  []string
	// Allow is the policy allow-list: "namespace/name", "namespace/*", "*", or a bare name (the platform namespace).
	Allow []string
	// Profile is the evaluation of the profile item the reference names, with its versions and their pins (so also of every
	// server version they pin). nil means the item is not in the cache: the answer is Unknown. An item whose object does not exist
	// is a result with Exists false.
	Profile *ItemResult
	// RunningProfile is the evaluation of the item the applied definition resolved from. Needed only when Running is set and
	// the reference changed; it may be the same as Profile. nil then gives Unknown.
	RunningProfile *ItemResult
	Running        *Running
	// New is true for an agent that has no applied generation. Running is then ignored.
	New bool
}

// Outcome is what the controller does with the reference.
type Outcome string

const (
	// OutcomeUse: use the version named in the result.
	OutcomeUse Outcome = "Use"
	// OutcomeKeep: keep the version that runs (named in the result), with the reason in Code. Nothing that runs is stopped
	// by a missing or late approval. Keep never creates a gateway from nothing: it only refrains from removing one.
	OutcomeKeep Outcome = "Keep"
	// OutcomeAwaiting: a new agent that has only a draft is not Ready (reason AwaitingApproval) and the message names the way forward.
	OutcomeAwaiting Outcome = "AwaitingApproval"
	// OutcomeRefused: nothing is used; Code and Message say why (retired, blocked, not found, not allowed).
	OutcomeRefused Outcome = "Refused"
	// OutcomeUnknown: a fact is missing (an object is not in the cache). Do nothing and try again. It is not a refusal.
	OutcomeUnknown Outcome = "Unknown"
)

// ServerPin is one server version a resolved profile version pins.
type ServerPin struct {
	Namespace string
	Name      string
	Hash      string
}

// Resolution is the answer for one agent.
type Resolution struct {
	Outcome Outcome
	// The version to use or keep.
	Namespace string
	Profile   string
	Version   string
	Hash      string
	Servers   []ServerPin
	// Code and Message are the reason of the outcome. For OutcomeUse the code is Accepted.
	Code    string
	Message string
	// Current is the RegistryCurrent condition for the agent: false when it uses a deprecated or lapsed version.
	Current        bool
	CurrentCode    string
	CurrentMessage string
}

func allowed(allow []string, platformNS, ns, name string) bool {
	for _, a := range allow {
		switch {
		case a == "*":
			return true
		case a == ns+"/"+name || a == ns+"/*":
			return true
		case !strings.Contains(a, "/") && ns == platformNS && a == name:
			return true
		}
	}
	return false
}

func sameRef(a, b Reference) bool {
	if a.FromString || b.FromString {
		return a.FromString == b.FromString && a.Name == b.Name && a.Version == b.Version

	}
	return a == b
}

func (r Reference) normalized(platformNS string) Reference {
	if r.FromString {
		r.Namespace = platformNS
	}
	return r
}

// Resolve decides what one agent gets for its tool profile reference.
func Resolve(in ResolveInput) Resolution {
	ref := in.Ref.normalized(in.PlatformNamespace)
	var run *Running
	if !in.New && in.Running != nil {
		r := *in.Running
		r.Ref = r.Ref.normalized(in.PlatformNamespace)
		run = &r
	}
	unchanged := run != nil && sameRef(run.Ref, ref)
	changed := run != nil && !unchanged

	if in.Profile == nil {
		return unknown("the tool profile " + ref.Namespace + "/" + ref.Name + " is not in the cache: nothing is changed, try again")
	}
	// refuse: the reference cannot be used. A changed definition keeps the previous generation; a new one is refused.
	refuse := func(code, msg string) Resolution {
		if changed {
			return keepPrevious(in, run, code, msg)
		}
		if code == CodeAwaitingApproval {
			return Resolution{Outcome: OutcomeAwaiting, Code: code, Message: msg}
		}
		return Resolution{Outcome: OutcomeRefused, Code: code, Message: msg}
	}
	// the steps in the order of ADR 0033 section 5: the target exists; its namespace is served; the allow-list admits it
	if !in.Profile.Exists {
		msg := "the tool profile " + ref.Namespace + "/" + ref.Name + " does not exist"
		if unchanged {
			return narrow(in, run, CodeReferenceNotFound, msg)
		}
		return refuse(CodeReferenceNotFound, msg)
	}
	served := false
	for _, ns := range in.ServedNamespaces {
		if ns == ref.Namespace {
			served = true
		}
	}
	if !served || !allowed(in.Allow, in.PlatformNamespace, ref.Namespace, ref.Name) {
		msg := "the namespace " + ref.Namespace + " is not a served registry namespace"
		if served {
			msg = "the policy allow-list does not admit " + ref.Namespace + "/" + ref.Name
		}
		if unchanged {
			return narrow(in, run, CodeLapsed, msg)
		}
		return refuse(CodePolicyViolation, msg)
	}

	item := in.Profile
	chartOnly := ref.FromString
	if unchanged {
		return followRunning(in, ref, run, item, chartOnly)
	}

	// new use: a new agent, or a changed reference
	var target *VersionResult
	if ref.Version != "" {
		target = item.Version(api.VersionObjectName(ref.Name, ref.Version))
		if target == nil || (chartOnly && !strings.HasPrefix(target.Version, seedPrefix)) {
			return refuse(CodeReferenceNotFound, "the version "+ref.Version+" of the tool profile "+ref.Name+" does not exist")
		}
	} else {
		var blind *VersionResult
		target, blind = servedVersion(item, chartOnly)
		if blind != nil {
			return unknown("the version " + blind.Version + " of the tool profile " + item.Name + " cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again")
		}
		if target == nil {
			return refuse(noServed(item, chartOnly))
		}
	}
	return newUse(in, ref, target, changed, run)
}

func unknown(msg string) Resolution {
	return Resolution{Outcome: OutcomeUnknown, Code: CodeUnknown, Message: msg}
}

// noServed says why a profile serves nothing: the code and the sentence.
func noServed(item *ItemResult, chartOnly bool) (string, string) {
	var pending *VersionResult
	n, stopped := 0, 0
	stopCodes := map[string]bool{}
	firstStop := [2]string{}
	for i := range item.Versions {
		v := &item.Versions[i]
		if chartOnly && !strings.HasPrefix(v.Version, seedPrefix) {
			continue
		}
		n++
		if !v.KeepRunning.Allowed {
			stopped++
			c, m := stateStop(v)
			stopCodes[c] = true
			if firstStop[0] == "" {
				firstStop = [2]string{c, m}
			}
			continue
		}
		if pending == nil {
			pending = v
		}
	}
	switch {
	case n == 0 && chartOnly:
		return CodeReferenceNotFound, "there is no chart-managed tool profile " + item.Name + " in the platform namespace; a team item of that name is not reached by the string toolProfile, use toolProfileRef"
	case n == 0:
		return CodeAwaitingApproval, "the tool profile " + item.Name + " has no version yet. Publish one, then have it approved. " + item.Message
	case stopped == n && len(stopCodes) == 1:
		return firstStop[0], firstStop[1]
	case stopped == n:
		return CodeToolRetired, "no version of the tool profile " + item.Name + " can be used: every one is retired, blocked or refused"
	}
	switch pending.State {
	case api.StateDraft, api.StateLapsed:
		return CodeAwaitingApproval, "the version " + pending.Version + " of the tool profile " + item.Name + " waits: " + pending.StateMessage
	}
	if pending.NewUse.Code == CodeLapsed { // a pin without a counting approval: the profile waits
		return CodeAwaitingApproval, "the version " + pending.Version + " of the tool profile " + item.Name + " waits: " + pending.NewUse.Message
	}
	if pending.NewUse.Message != "" {
		return pending.NewUse.Code, pending.NewUse.Message
	}
	return item.Code, item.Message
}

// servedVersion is the newest version the profile serves; with chartOnly, the newest that is chart-managed. blind is the newest
// version that has a counting approval and cannot be judged because a namespace it pins is not loaded and that is newer than the
// served one (or than every version when nothing is served): the answer is then not known, and an older version is not a guess.
func servedVersion(item *ItemResult, chartOnly bool) (served, blind *VersionResult) {
	for i := range item.Versions {
		v := &item.Versions[i]
		if chartOnly && !strings.HasPrefix(v.Version, seedPrefix) {
			continue
		}
		if servable(v) {
			return v, blind
		}
		if blind == nil && counts(v) && v.Accepted && v.KeepRunning.Allowed && !v.Blocked && hasUnknownPin(v) {
			blind = v
		}
	}
	return nil, blind
}

func pinsOf(v *VersionResult) []ServerPin {
	out := make([]ServerPin, 0, len(v.Pins))
	for _, p := range v.Pins {
		out = append(out, ServerPin{p.Namespace, p.Name, p.Hash})
	}
	return out
}

func use(ns string, v *VersionResult, item string) Resolution {
	return Resolution{Outcome: OutcomeUse, Namespace: ns, Profile: item, Version: v.Version, Hash: v.Hash, Servers: pinsOf(v),
		Code: CodeAccepted, Message: "the version " + v.Version + " is approved", Current: true, CurrentCode: CodeAccepted}
}

func stateStop(v *VersionResult) (string, string) {
	switch {
	case v.Blocked:
		return CodeToolBlocked, "the version " + v.Version + " of the tool profile or a server version it pins is blocked (the deny list or a spec that cannot be read): its tools stop"
	case v.State == api.StateRetired:
		return CodeToolRetired, "the version " + v.Version + " is retired: its tools stop"
	}
	for _, p := range v.Pins {
		if p.Stop {
			switch p.Code {
			case CodeServerRetired:
				return CodeToolRetired, p.Message + ": the tools of the profile stop"
			case CodeBlocked:
				return CodeToolBlocked, p.Message + ": the tools of the profile stop"
			}
			return p.Code, p.Message
		}
	}
	return v.KeepRunning.Code, v.KeepRunning.Message
}

// newUse applies the rule for a new agent or a changed reference to the version the reference picked.
func newUse(in ResolveInput, ref Reference, target *VersionResult, changed bool, run *Running) Resolution {
	if target.Accepted && target.KeepRunning.Allowed && hasUnknownPin(target) {
		return unknown("the version " + target.Version + " of the tool profile " + ref.Name + " cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again")
	}
	if target.NewUse.Allowed {
		return use(ref.Namespace, target, ref.Name)
	}
	var code, msg string
	awaiting := false
	switch {
	case !target.KeepRunning.Allowed:
		code, msg = stateStop(target)
	case target.State == api.StateDraft, target.State == api.StateApproved && (target.NewUse.Code == CodeAwaitingApproval || target.NewUse.Code == CodeLapsed):
		code, msg, awaiting = CodeAwaitingApproval, "the version "+target.Version+" of the tool profile "+ref.Name+" waits: "+target.NewUse.Message, true
	case target.State == api.StateLapsed:
		// the same outcome as for a draft: what the caller remembers changes the name and the sentence, never the outcome
		code, msg, awaiting = CodeLapsed, "the version "+target.Version+" of the tool profile "+ref.Name+" waits: "+target.StateMessage, true
	case target.State == api.StateDeprecated:
		code, msg = CodeDeprecated, "the version "+target.Version+" of the tool profile "+ref.Name+" is deprecated: a new reference to it is refused, name a newer version"
	case target.State == api.StateLapsed:
		code, msg = CodeLapsed, "the version "+target.Version+" of the tool profile "+ref.Name+" has no approval that counts now: a new reference to it is refused. "+target.StateMessage
	default:
		code, msg = target.NewUse.Code, target.NewUse.Message
		awaiting = code == CodeAwaitingApproval
	}
	if changed {
		return keepPrevious(in, run, code, msg)
	}
	if awaiting {
		return Resolution{Outcome: OutcomeAwaiting, Code: code, Message: msg}
	}
	return Resolution{Outcome: OutcomeRefused, Code: code, Message: msg}
}

// runningVersion finds the exact version an agent runs: by name, and by hash. Unknown when it is not in the cache or when the caller
// did not say which content runs; refused when the content is another one.
func runningVersion(item *ItemResult, run *Running) (*VersionResult, *Resolution) {
	v := item.Version(api.VersionObjectName(run.Profile, run.Version))
	if v == nil {
		r := unknown("the version " + run.Version + " of the tool profile " + run.Profile + " that the agent runs is not in the cache: nothing is changed, try again")
		return nil, &r
	}
	// a stop comes first: a version that must stop (retired or blocked) stops whatever hash the caller gave, so a missing or wrong
	// hash never keeps a retired version running
	if !v.KeepRunning.Allowed {
		return v, nil // the caller applies the stop (or, for an unpinned agent, the fall back)
	}
	switch {
	case run.Hash == "":
		r := unknown("the hash of the content the agent runs was not given: nothing is changed")
		return nil, &r
	case v.Hash != run.Hash:
		r := Resolution{Outcome: OutcomeRefused, Code: CodeHashMismatch, Message: "the content of the version " + run.Version + " is not the content the agent runs"}
		return nil, &r
	}
	if hasUnknownPin(v) {
		r := unknown("a server version the version " + run.Version + " pins cannot be judged yet (its namespace is not loaded): nothing is changed, try again")
		return nil, &r
	}
	return v, nil
}

// hasUnknownPin says whether a version pins a server version that cannot be judged because its namespace is not loaded.
func hasUnknownPin(v *VersionResult) bool {
	for _, p := range v.Pins {
		if p.Unknown {
			return true
		}
	}
	return false
}

// keepPrevious keeps what the previous generation runs, after a refused change: reason PreviousGenerationRunning.
func keepPrevious(in ResolveInput, run *Running, waitCode, waitMsg string) Resolution {
	item := in.RunningProfile
	if item == nil {
		return unknown("the profile the agent runs is not in the cache, so it cannot be checked: nothing is changed, try again")
	}
	v, early := runningVersion(item, run)
	if early != nil {
		return *early
	}
	if !v.KeepRunning.Allowed {
		code, msg := stateStop(v)
		return Resolution{Outcome: OutcomeRefused, Code: code, Message: msg + " (the change was refused because: " + waitMsg + ")"}
	}
	r := keepResult(v, run, item)
	r.Outcome = OutcomeKeep
	r.Code = CodePreviousGenerationRunning
	r.Message = waitCode + ": " + waitMsg
	return r
}

// keepResult fills the version fields and the RegistryCurrent condition for a version that keeps running.
func keepResult(v *VersionResult, run *Running, item *ItemResult) Resolution {
	r := Resolution{Namespace: run.Ref.Namespace, Profile: item.Name, Version: v.Version, Hash: v.Hash, Servers: pinsOf(v), Current: true, CurrentCode: CodeAccepted}
	switch v.State {
	case api.StateDeprecated:
		r.Current, r.CurrentCode, r.CurrentMessage = false, CodeDeprecated, "the version "+v.Version+" is deprecated; move to a newer one"
	case api.StateLapsed:
		r.Current, r.CurrentCode, r.CurrentMessage = false, CodeLapsed, "the version "+v.Version+" has no approval that counts now: what runs keeps running"
	case api.StateDraft:
		if v.StateCode == CodeNamespaceTerminating {
			r.CurrentMessage = "the namespace of the registry is being deleted"
		} else {
			// it ran, so it was approved when it started: its approval is gone, which is what lapsed means
			r.Current, r.CurrentCode, r.CurrentMessage = false, CodeLapsed, "the version "+v.Version+" has no approval that counts now: what runs keeps running"
		}
	}
	return r
}

// narrow handles an unchanged reference that can no longer be used for new use (the item object is missing, the namespace list or the
// allow-list no longer admits it): what runs keeps running and new use is refused. currentCode is the RegistryCurrent reason.
func narrow(in ResolveInput, run *Running, currentCode, msg string) Resolution {
	v, early := runningVersion(in.Profile, run)
	if early != nil {
		return *early
	}
	if !v.KeepRunning.Allowed {
		code, m := stateStop(v)
		return Resolution{Outcome: OutcomeRefused, Code: code, Message: m}
	}
	r := keepResult(v, run, in.Profile)
	r.Outcome = OutcomeKeep
	// narrowing never hard-stops: what runs keeps running and new use is refused (ADR 0033 3b rule 6)
	r.Current, r.CurrentCode, r.CurrentMessage = false, currentCode, msg+"; what runs keeps running and a new reference is refused"
	r.Code, r.Message = currentCode, r.CurrentMessage
	return r
}

// followRunning is the case of an unchanged reference of an agent that already runs. An unpinned agent only moves forward, to a newer
// version that is approved now. It moves back only when the version it runs must stop.
func followRunning(in ResolveInput, ref Reference, run *Running, item *ItemResult, chartOnly bool) Resolution {
	cur, early := runningVersion(item, run)
	if early != nil {
		return *early
	}
	unpinned := ref.Version == ""
	var srv, blind *VersionResult
	if unpinned {
		srv, blind = servedVersion(item, chartOnly)
	}
	if cur.KeepRunning.Allowed {
		if blind != nil && (srv == nil || newer(blind, srv)) && newer(blind, cur) {
			return unknown("a newer version of the tool profile " + item.Name + " cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again")
		}
		if srv != nil && srv.Name != cur.Name && newer(srv, cur) && srv.NewUse.Allowed {
			return use(ref.Namespace, srv, item.Name)
		}
		r := keepResult(cur, run, item)
		r.Namespace = ref.Namespace
		if cur.State == api.StateApproved {
			r.Outcome, r.Code, r.Message = OutcomeUse, CodeAccepted, "the version "+cur.Version+" is approved"
			return r
		}
		r.Outcome, r.Code, r.Message = OutcomeKeep, r.CurrentCode, r.CurrentMessage
		if cur.State == api.StateDraft && cur.StateCode == CodeNamespaceTerminating {
			r.Code = CodeNamespaceTerminating
		}
		return r
	}
	// what runs must stop. An unpinned agent falls back to the newest version that has a counting approval now, unless a newer one cannot be judged.
	if blind != nil && (srv == nil || newer(blind, srv)) {
		return unknown("a version of the tool profile " + item.Name + " cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again")
	}
	if srv != nil {
		r := use(ref.Namespace, srv, item.Name)
		if srv.State != api.StateApproved {
			r.Outcome = OutcomeKeep
			rk := keepResult(srv, run, item)
			r.Current, r.CurrentCode, r.CurrentMessage = rk.Current, rk.CurrentCode, rk.CurrentMessage
			r.Code, r.Message = r.CurrentCode, r.CurrentMessage
		}
		return r
	}
	code, msg := stateStop(cur)
	return Resolution{Outcome: OutcomeRefused, Code: code, Message: msg}
}
