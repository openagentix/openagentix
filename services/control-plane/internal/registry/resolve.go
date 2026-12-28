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
	// RunningGone is true when the version object the agent runs is gone from a cache that is loaded (the caller's Lookup says Absent).
	// It is not true for an object that is merely not in the cache: that stays Unknown. The running version then must stop, because it
	// can no longer be checked for a retirement (ADR 0033 Amendment 6, point 2). Ignored when Running is not used.
	RunningGone bool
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
	// Code and Message are the reason of the outcome. For OutcomeUse the code is Accepted, or Deprecated when the agent was moved to a
	// deprecated version because its own had to stop.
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

// Resolve decides what one agent gets for its tool profile reference. It has three steps, and one place where an outcome is made:
//
//  1. stopOfRunning decides only whether what runs now must stop. It reads the running version and nothing else: not the hash the caller
//     gave, not any other version, not what the caller remembers, not whether other namespaces are loaded.
//  2. target decides what a new use or a move would get: a version, a wait, a refusal, or unknown. It knows nothing about step 1.
//  3. combine is the only function that builds a Resolution. A stop is never hidden by anything that cannot be judged.
func Resolve(in ResolveInput) Resolution {
	ref := in.Ref.normalized(in.PlatformNamespace)
	var run *Running
	if !in.New && in.Running != nil {
		r := *in.Running
		r.Ref = r.Ref.normalized(in.PlatformNamespace)
		run = &r
	}
	if run == nil {
		return combine(in, ref, nil, stopVerdict{}, target(in, ref), false)
	}
	unchanged := sameRef(run.Ref, ref)
	runItem := in.RunningProfile
	if unchanged {
		runItem = in.Profile
	}
	stop := stopOfRunning(runItem, run)
	if in.RunningGone {
		// the version object the agent runs is gone from a loaded cache: it cannot be checked for a retirement any more, so it must stop. This is
		// decided from the flag alone, before anything else (ADR 0033 Amendment 6, point 2).
		stop = stopVerdict{kind: stopYes, code: CodeReferenceNotFound, msg: "the version " + run.Version + " of the tool profile " + run.Profile +
			" that the agent runs does not exist any more, so it cannot be checked for a retirement: its tools stop"}
	}
	return combine(in, ref, run, stop, target(in, ref), unchanged)
}

// ---- step 1: must what runs stop? ----------------------------------------------------------------------------------

type stopKind int

const (
	stopNo       stopKind = iota // what runs need not stop
	stopYes                      // what runs must stop: code and msg say why
	stopUnjudged                 // its own object or one of its own pins is in a namespace that is not loaded: nothing is known
)

type stopVerdict struct {
	kind      stopKind
	cur       *VersionResult
	code, msg string
}

// stopOfRunning decides whether the version an agent runs must stop, from that version's own judged state (retired, on the deny list, a
// server it pins is retired or blocked, ...). It takes no input about any other version, the running hash, what the caller remembers or
// the other namespaces. The only answer that is not a decision is stopUnjudged, for its own object or its own pins.
func stopOfRunning(item *ItemResult, run *Running) stopVerdict {
	if item == nil {
		return stopVerdict{kind: stopUnjudged, msg: "the profile the agent runs is not in the cache, so it cannot be checked: nothing is changed, try again"}
	}
	v := item.Version(api.VersionObjectName(run.Profile, run.Version))
	switch {
	case v == nil && !item.Exists:
		return stopVerdict{kind: stopUnjudged, msg: "the tool profile " + run.Profile + " that the agent runs does not exist in the namespace that is loaded, so its version " + run.Version + " cannot be checked: nothing is changed, try again"}
	case v == nil:
		return stopVerdict{kind: stopUnjudged, msg: "the version " + run.Version + " of the tool profile " + run.Profile + " that the agent runs is not in the cache: nothing is changed, try again"}
	case !v.KeepRunning.Allowed:
		code, msg := stateStop(v)
		return stopVerdict{kind: stopYes, cur: v, code: code, msg: msg}
	case hasUnknownPin(v):
		return stopVerdict{kind: stopUnjudged, cur: v, msg: "a server version the version " + run.Version + " pins cannot be judged yet (its namespace is not loaded): nothing is changed, try again"}
	}
	return stopVerdict{kind: stopNo, cur: v}
}

// ---- step 2: what would a new use or a move get? ------------------------------------------------------------------------

type targetKind int

const (
	tUse     targetKind = iota // use the version in v
	tAwait                     // wait for an approval
	tRefused                   // refused
	tUnknown                   // cannot be decided (the cache is not complete)
)

type targetAnswer struct {
	kind targetKind
	v    *VersionResult // tUse: the version to use
	// usable is a version that is judged and counts (approved or deprecated) and that the reference would give: the only version an agent
	// may be moved to when what it runs must stop. It is set whatever the kind.
	usable *VersionResult
	// blind is, for an unpinned reference, the newest version that cannot be judged and is newer than the served one.
	blind     *VersionResult
	code, msg string
	// gate is true when the reference cannot be used for new use at all (the item is gone, the namespace is not served, the allow-list says
	// no). narrow is then the RegistryCurrent reason for an agent that keeps running.
	gate   bool
	narrow string
}

// target never looks at what runs. It checks the reference in this order, and the first failure is the answer: the namespace is served, the
// allow-list admits it (both need only the reference, never the item: ADR 0033 Amendment 6, point 1), the profile is in the cache, the item exists.
func target(in ResolveInput, ref Reference) targetAnswer {
	served := false
	for _, n := range in.ServedNamespaces {
		if n == ref.Namespace {
			served = true
		}
	}
	if !served || !allowed(in.Allow, in.PlatformNamespace, ref.Namespace, ref.Name) {
		msg := "the namespace " + ref.Namespace + " is not a served registry namespace"
		if served {
			msg = "the policy allow-list does not admit " + ref.Namespace + "/" + ref.Name
		}
		return targetAnswer{kind: tRefused, code: CodePolicyViolation, msg: msg, gate: true, narrow: CodeLapsed}
	}
	if in.Profile == nil {
		return targetAnswer{kind: tUnknown, msg: "the tool profile " + ref.Namespace + "/" + ref.Name + " is not in the cache: nothing is changed, try again"}
	}
	item := in.Profile
	if !item.Exists {
		msg := "the tool profile " + ref.Namespace + "/" + ref.Name + " does not exist"
		return targetAnswer{kind: tRefused, code: CodeReferenceNotFound, msg: msg, gate: true, narrow: CodeReferenceNotFound}
	}
	chartOnly := ref.FromString
	if ref.Version != "" {
		v := item.Version(api.VersionObjectName(ref.Name, ref.Version))
		if v == nil || (chartOnly && !strings.HasPrefix(v.Version, seedPrefix)) {
			return targetAnswer{kind: tRefused, code: CodeReferenceNotFound, msg: "the version " + ref.Version + " of the tool profile " + ref.Name + " does not exist"}
		}
		a := judgeTarget(ref, v)
		if a.kind == tUse {
			a.usable = v
		}
		return a
	}
	srv, blind := servedVersion(item, chartOnly)
	if srv == nil {
		code, msg := noServed(item, chartOnly)
		kind := tRefused
		if code == CodeAwaitingApproval {
			kind = tAwait
		}
		a := targetAnswer{kind: kind, code: code, msg: msg, blind: blind}
		if blind != nil {
			a.kind, a.msg = tUnknown, "the version "+blind.Version+" of the tool profile "+item.Name+" cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again"
		}
		return a
	}
	a := judgeTarget(ref, srv)
	a.usable, a.blind = srv, blind
	if blind != nil {
		a.kind, a.msg = tUnknown, "the version "+blind.Version+" of the tool profile "+item.Name+" cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again"
	}
	return a
}

// judgeTarget is the rule for a new reference to the version the reference picked.
func judgeTarget(ref Reference, v *VersionResult) targetAnswer {
	if v.Accepted && v.KeepRunning.Allowed && hasUnknownPin(v) {
		return targetAnswer{kind: tUnknown, msg: "the version " + v.Version + " of the tool profile " + ref.Name + " cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again"}
	}
	if v.NewUse.Allowed {
		return targetAnswer{kind: tUse, v: v}
	}
	switch {
	case !v.KeepRunning.Allowed:
		code, msg := stateStop(v)
		return targetAnswer{kind: tRefused, code: code, msg: msg}
	case v.State == api.StateDraft, v.State == api.StateApproved && (v.NewUse.Code == CodeAwaitingApproval || v.NewUse.Code == CodeLapsed):
		return targetAnswer{kind: tAwait, code: CodeAwaitingApproval, msg: "the version " + v.Version + " of the tool profile " + ref.Name + " waits: " + v.NewUse.Message}
	case v.State == api.StateLapsed:
		// the same outcome as for a draft: what the caller remembers changes the name and the sentence, never the outcome
		return targetAnswer{kind: tAwait, code: CodeLapsed, msg: "the version " + v.Version + " of the tool profile " + ref.Name + " waits: " + v.StateMessage}
	case v.State == api.StateDeprecated:
		return targetAnswer{kind: tRefused, code: CodeDeprecated, msg: "the version " + v.Version + " of the tool profile " + ref.Name + " is deprecated: a new reference to it is refused, name a newer version"}
	}
	a := targetAnswer{kind: tRefused, code: v.NewUse.Code, msg: v.NewUse.Message}
	if a.code == CodeAwaitingApproval {
		a.kind = tAwait
	}
	return a
}

// ---- step 3: the one place where an outcome is made --------------------------------------------------------------------

// combine turns the answers of steps 1 and 2 into a Resolution. Nothing else builds a Resolution with Keep, Unknown or Refused.
//
//	what runs must stop    -> Use of a judged version that counts, else Refused with the stop's reason. Never Keep, never Unknown.
//	changed reference      -> Use of the new version when it may be used.
//	what runs cannot be judged -> Unknown
//	what runs need not stop -> the hash is compared (missing: Unknown, wrong: HashMismatch); then the target: forward only, else keep.
//	nothing runs           -> the answer of the target as it is.
func combine(in ResolveInput, ref Reference, run *Running, stop stopVerdict, t targetAnswer, unchanged bool) Resolution {
	if run == nil {
		switch t.kind {
		case tUse:
			return use(ref.Namespace, t.v, ref.Name)
		case tAwait:
			return Resolution{Outcome: OutcomeAwaiting, Code: t.code, Message: t.msg}
		case tUnknown:
			return unknown(t.msg)
		}
		return Resolution{Outcome: OutcomeRefused, Code: t.code, Message: t.msg}
	}
	changed := !unchanged
	if stop.kind == stopYes {
		// the version that must stop is never handed back, on either path. The two copies of an item the caller gives (one for what runs,
		// one for the reference) can disagree when one is older; the stop known from one copy wins.
		stopped := func(v *VersionResult) bool {
			return ref.Namespace == run.Ref.Namespace && ref.Name == run.Profile && v.Version == run.Version
		}
		if changed {
			// a changed reference gets exactly what a new agent with that reference gets, nothing more
			if t.kind == tUse && !stopped(t.v) {
				return use(ref.Namespace, t.v, ref.Name)
			}
		} else if u := t.usable; u != nil && !stopped(u) {
			// the reference is the same: the agent moves to the version the profile serves now (a version that cannot be judged is neither a wait nor a target)
			return useFallback(ref.Namespace, u, in.Profile.Name)
		}
		msg := stop.msg
		if changed && t.msg != "" {
			msg += " (the change was refused because: " + t.msg + ")"
		}
		return Resolution{Outcome: OutcomeRefused, Code: stop.code, Message: msg}
	}
	if changed && t.kind == tUse {
		return use(ref.Namespace, t.v, ref.Name)
	}
	if stop.kind == stopUnjudged {
		return unknown(stop.msg)
	}
	cur := stop.cur
	switch {
	case run.Hash == "":
		return unknown("the hash of the content the agent runs was not given: nothing is changed")
	case cur.Hash != run.Hash:
		return Resolution{Outcome: OutcomeRefused, Code: CodeHashMismatch, Message: "the content of the version " + run.Version + " is not the content the agent runs"}
	}
	if changed {
		if t.kind == tUnknown {
			return unknown(t.msg)
		}
		// the change is refused (or waits): the previous generation keeps running
		r := keepResult(cur, run, in.RunningProfile)
		r.Outcome, r.Code, r.Message = OutcomeKeep, CodePreviousGenerationRunning, t.code+": "+t.msg
		return r
	}
	item := in.Profile
	if t.gate {
		// narrowing never hard-stops: what runs keeps running and new use is refused (ADR 0033 3b rule 6)
		r := keepResult(cur, run, item)
		r.Outcome = OutcomeKeep
		r.Current, r.CurrentCode, r.CurrentMessage = false, t.narrow, t.msg+"; what runs keeps running and a new reference is refused"
		r.Code, r.Message = t.narrow, r.CurrentMessage
		return r
	}
	// an unpinned agent moves only forward, and waits when a newer version cannot be judged
	if t.blind != nil && newer(t.blind, cur) {
		return unknown("a newer version of the tool profile " + item.Name + " cannot be judged yet (a namespace it pins is not loaded): nothing is changed, try again")
	}
	if u := t.usable; u != nil && ref.Version == "" && u.Name != cur.Name && newer(u, cur) && u.NewUse.Allowed {
		return use(ref.Namespace, u, item.Name)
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

// useFallback is the move of an agent whose version must stop to a judged version that counts. A deprecated one is allowed: it counts.
func useFallback(ns string, v *VersionResult, item string) Resolution {
	r := use(ns, v, item)
	if v.State == api.StateDeprecated {
		r.Current, r.CurrentCode, r.CurrentMessage = false, CodeDeprecated, "the version "+v.Version+" is deprecated; move to a newer one"
		r.Code, r.Message = CodeDeprecated, "the version the agent ran had to stop, so it was moved to the deprecated version "+v.Version+": it should move to a newer version"
	}
	return r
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

// hasUnknownPin says whether a version pins a server version that cannot be judged because its namespace is not loaded.
func hasUnknownPin(v *VersionResult) bool {
	for _, p := range v.Pins {
		if p.Unknown {
			return true
		}
	}
	return false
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
