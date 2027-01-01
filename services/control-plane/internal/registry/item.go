package registry

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// naturalLess compares two version strings so that digit runs compare as numbers ("9" < "10") and everything else by
// bytes. It is a total order: equal numbers with different leading zeros fall back to the plain byte comparison.
func naturalLess(a, b string) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if isDigit(a[i]) && isDigit(b[j]) {
			si := i
			for i < len(a) && isDigit(a[i]) {
				i++
			}
			sj := j
			for j < len(b) && isDigit(b[j]) {
				j++
			}
			na, nb := strings.TrimLeft(a[si:i], "0"), strings.TrimLeft(b[sj:j], "0")
			if len(na) != len(nb) {
				return len(na) < len(nb)
			}
			if na != nb {
				return na < nb
			}
			continue
		}
		if a[i] != b[j] {
			return a[i] < b[j]
		}
		i++
		j++
	}
	if len(a)-i != len(b)-j {
		return len(a)-i < len(b)-j
	}
	return a < b
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// newer orders versions newest first: creation time, then the version string read as numbers where it has them, then the
// object name.
func newer(a, b *VersionResult) bool {
	if !a.Created.Equal(b.Created) {
		return a.Created.After(b.Created)
	}
	if a.Version != b.Version {
		return naturalLess(b.Version, a.Version)
	}
	if a.Name != b.Name {
		return a.Name > b.Name
	}
	return a.Hash > b.Hash
}

// counts says whether a version has a counting approval now: the only states that can be served or newly used.
func counts(r *VersionResult) bool {
	return r.State == api.StateApproved || r.State == api.StateDeprecated
}

// servable: the version has a counting approval now (Approved, or Deprecated on top of one), and nothing stops or holds it. A lapsed
// or draft version is never served: all it can get is to be kept by an agent that already runs it.
func servable(r *VersionResult) bool {
	return counts(r) && r.Accepted && !r.Blocked && !r.seedUnknown && r.KeepRunning.Allowed && pinsOK(r) && r.Held == "" && !r.BeyondCap
}

// evalItem evaluates one item and its versions. byVersion holds the approvals that name each version.
func (e *engine) evalItem(kind, name string, exists bool, versions []Version, byVersion map[VersionKey][]Approval) ItemResult {
	res := ItemResult{Kind: kind, Name: name, Exists: exists}
	res.Versions = make([]VersionResult, 0, len(versions))
	for _, v := range versions {
		vr := e.evalVersion(v, exists, byVersion[VersionKey{v.Kind, v.Name}])
		if vr.Item != name && vr.Accepted { // a version that names another item than the group it was given
			vr.Accepted, vr.AcceptedCode, vr.AcceptedMessage = false, CodePolicyViolation, "the version names the item "+vr.Item+", not "+name
			e.decideUse(&vr)
		}
		res.Versions = append(res.Versions, vr)
	}
	sort.SliceStable(res.Versions, func(i, j int) bool { return newer(&res.Versions[i], &res.Versions[j]) })

	considered := 0
	for i := range res.Versions {
		r := &res.Versions[i]
		if counts(r) {
			considered++
			if considered > MaxVersionsPerItem {
				r.BeyondCap = true
			}
		}
		if msg := e.held[VersionKey{r.Kind, r.Name}]; msg != "" {
			r.Held = msg
		}
		// the two limits only narrow new use
		if r.NewUse.Allowed {
			switch {
			case r.BeyondCap:
				r.NewUse = Decision{false, CodeNotConsidered, fmt.Sprintf("only the newest %d versions of an item are considered for new use", MaxVersionsPerItem)}
			case r.Held != "":
				r.NewUse = Decision{false, CodeNotRendered, r.Held}
			}
		}
		switch r.State {
		case api.StateApproved:
			res.Counts.Approved++
		case api.StateDeprecated:
			res.Counts.Deprecated++
		case api.StateLapsed:
			res.Counts.Lapsed++
		case api.StateRetired:
			res.Counts.Retired++
		default:
			res.Counts.Draft++
		}
		if r.Blocked {
			res.Counts.Blocked++
		}
	}
	for i := range res.Versions {
		if r := &res.Versions[i]; servable(r) {
			r.Served = true
			res.Served, res.ServedObject = r.Version, r.Name
			break
		}
	}
	e.itemReason(&res)
	return res
}

func (e *engine) itemReason(res *ItemResult) {
	noun := "server"
	if res.Kind == api.ToolProfileKind {
		noun = "profile"
	}
	switch {
	case !res.Exists:
		res.Code, res.Message = CodeReferenceNotFound, "the "+noun+" "+res.Name+" does not exist in the namespace"
	case res.Served != "":
		res.Code, res.Message = CodeReady, "the version "+res.Served+" is served"
	case len(res.Versions) == 0:
		res.Code, res.Message = CodeAwaitingApproval, "no version has been published. "+e.guidance()
	default:
		stopped := 0
		blocked := 0
		for i := range res.Versions {
			r := &res.Versions[i]
			if r.Blocked {
				blocked++
			}
			if r.Blocked || r.State == api.StateRetired {
				stopped++
			}
		}
		if stopped == len(res.Versions) {
			if blocked == len(res.Versions) {
				res.Code, res.Message = CodeBlocked, "every version is blocked (the deny list, the origin allow-list, or a spec that cannot be read)"
				for i := range res.Versions {
					if r := &res.Versions[i]; r.BlockedBy == BlockedByAllowList {
						res.Message = r.KeepRunning.Message // the way forward: the value to set
						break
					}
				}
			} else {
				res.Code, res.Message = CodeAllRetired, "every version is retired or blocked"
			}
			return
		}
		// the namespace is being deleted: nothing is served from it, and that is the reason (ADR 0033 Amendment 6, point 8)
		for i := range res.Versions {
			if r := &res.Versions[i]; r.StateCode == CodeNamespaceTerminating {
				res.Code, res.Message = CodeNamespaceTerminating, r.StateMessage
				return
			}
		}
		// something has a counting approval and still is not served: say what holds the newest one back
		for i := range res.Versions {
			r := &res.Versions[i]
			if r.Blocked || !counts(r) || !r.Accepted {
				continue
			}
			switch {
			case r.Held != "":
				res.Code, res.Message = CodeNotRendered, r.Held
			case r.BeyondCap:
				continue
			default:
				for _, p := range r.Pins {
					if !p.OK {
						res.Code, res.Message = p.Code, p.Message
						if p.Code == CodeServerRetired || p.Code == CodeBlocked || p.Code == CodeAwaitingApproval {
							break
						}
					}
				}
				if res.Code == "" {
					res.Code, res.Message = CodeAwaitingApproval, r.NewUse.Message
				}
			}
			return
		}
		res.Code, res.Message = CodeAwaitingApproval, "no version has an approval that counts now. "+e.guidance()
	}
}

// ItemInput is the input of EvaluateItem.
type ItemInput struct {
	Namespace Namespace
	// PlatformNamespace is the name of the platform namespace (the controller's namespace in slice 1).
	PlatformNamespace string
	Policy            Policy
	Now               time.Time
	Kind              string // api.ToolServerKind or api.ToolProfileKind
	Name              string
	// Exists is true when the item object is in the namespace.
	Exists   bool
	Versions []Version
	// Approvals may hold approvals that name other versions; they are ignored.
	Approvals []Approval
	// Known holds the versions the caller has itself seen counted as approved (see NamespaceInput.Known).
	Known map[KnownKey]bool
	// Stopped holds the versions the caller has itself seen as Retired or Deprecated in this run (the value is the state), by kind, name and content
	// hash. Like Known it is memory that can only say no: while the namespace is terminating, or its phase is unknown (Namespace.Terminating,
	// Namespace.TerminatingUnknown), such a version never moves to a more permissive state when the approval that stopped it is gone (ADR 0033
	// Amendment 6, point 6). It is never filled from a status value.
	Stopped map[KnownKey]string
	// Seeds is the current list of seeded hashes; nil means there is no seed list.
	Seeds map[string]bool
	Held  Held
	// Servers is where a profile's pins are looked up: the evaluated server versions of this namespace and of the platform namespace.
	Servers map[ServerKey]VersionResult
	// LoadedNamespaces are the namespaces other than the one under evaluation (which always counts as loaded) whose server versions are in Servers (an empty one included). A pin to a server version in a
	// namespace that is not listed is Unknown, not not found: the caller has not read it yet. In a listed namespace an absent object is not found.
	LoadedNamespaces []string
}

// EvaluateItem evaluates one item with its versions and the approvals that name them.
func EvaluateItem(in ItemInput) ItemResult {
	e := newEngine(in.Namespace, in.PlatformNamespace, in.Policy, in.Now, in.Known, in.Seeds, in.Held)
	e.stopped = in.Stopped
	for k, v := range in.Servers {
		v := v
		e.servers[k] = &v
	}
	e.loaded[in.Namespace.Name] = true // the namespace under evaluation is always loaded
	for _, n := range in.LoadedNamespaces {
		e.loaded[n] = true
	}
	by := map[VersionKey][]Approval{}
	for _, a := range in.Approvals {
		k := VersionKey{a.Spec.Subject.Kind, a.Spec.Subject.Name}
		by[k] = append(by[k], a)
	}
	res := e.evalItem(in.Kind, in.Name, in.Exists, in.Versions, by)
	res.PolicyProblems = InvalidDenyEntries(in.Policy)
	return res
}

// NamespaceInput is the input of EvaluateNamespace: everything of the registry in one namespace.
type NamespaceInput struct {
	Namespace         Namespace
	PlatformNamespace string
	Policy            Policy
	Now               time.Time
	ToolServers       []Item
	ToolProfiles      []Item
	Versions          []Version // both version kinds
	Approvals         []Approval
	// Known holds the versions the caller has itself seen counted as approved in an earlier pass of its own run. It is the
	// only memory of the logic: a version in it that has no approval that counts now is Lapsed, not a Draft. It must never
	// be filled from a status value found on an object.
	Known map[KnownKey]bool
	// Stopped is the memory of stops, see ItemInput.
	Stopped map[KnownKey]string
	// Seeds is the list of seeded hashes in force; nil means there is none (nothing is retired for leaving it).
	Seeds map[string]bool
	Held  Held
	// PlatformServers holds the evaluated server versions of the platform namespace, for the pins of a team's profiles.
	PlatformServers map[ServerKey]VersionResult
	// LoadedNamespaces are the namespaces other than this one whose server versions are in PlatformServers (see ItemInput). This namespace is always loaded.
	LoadedNamespaces []string
}

// NamespaceResult is the evaluation of a namespace. Items are sorted by name. An item that is named by a version and does
// not exist is in the list with Exists false; so is a version whose name gives no item (item name "").
type NamespaceResult struct {
	ToolServers  []ItemResult
	ToolProfiles []ItemResult
	// OrphanApprovals are approvals that name no version of the namespace (SubjectNotFound), sorted by name.
	OrphanApprovals []ApprovalResult
	// PolicyProblems are the entries of the policy that have no normal form (see InvalidDenyEntries).
	PolicyProblems []PolicyProblem
}

// Servers returns the server versions of the namespace, by key, for the pins of profiles in other namespaces.
func (r NamespaceResult) Servers(namespace string) map[ServerKey]VersionResult {
	m := map[ServerKey]VersionResult{}
	for _, it := range r.ToolServers {
		for _, v := range it.Versions {
			m[ServerKey{namespace, v.Name}] = v
		}
	}
	return m
}

// EvaluateNamespace evaluates every item of a namespace. Its cost is linear in the number of objects.
func EvaluateNamespace(in NamespaceInput) NamespaceResult {
	e := newEngine(in.Namespace, in.PlatformNamespace, in.Policy, in.Now, in.Known, in.Seeds, in.Held)
	e.stopped = in.Stopped
	for k, v := range in.PlatformServers {
		v := v
		e.servers[k] = &v
	}
	e.loaded[in.Namespace.Name] = true
	for _, n := range in.LoadedNamespaces {
		e.loaded[n] = true
	}
	by := map[VersionKey][]Approval{}
	for _, a := range in.Approvals {
		k := VersionKey{a.Spec.Subject.Kind, a.Spec.Subject.Name}
		by[k] = append(by[k], a)
	}
	exists := map[string]map[string]bool{api.ToolServerKind: {}, api.ToolProfileKind: {}}
	for _, it := range in.ToolServers {
		exists[api.ToolServerKind][it.Name] = true
	}
	for _, it := range in.ToolProfiles {
		exists[api.ToolProfileKind][it.Name] = true
	}
	// group the versions by the item they name
	groups := map[string]map[string][]Version{api.ToolServerKind: {}, api.ToolProfileKind: {}}
	seen := map[VersionKey]bool{}
	for _, v := range in.Versions {
		kind := api.ToolServerKind
		if v.Kind == api.ToolProfileVersionKind {
			kind = api.ToolProfileKind
		} else if v.Kind != api.ToolServerVersionKind {
			continue
		}
		// the object name must equal <item>.<version> (a version whose name differs is refused when it is evaluated), so the name
		// groups the versions and the spec is read once, there
		item, _ := splitObjectName(v.Name)
		groups[kind][item] = append(groups[kind][item], v)
		seen[VersionKey{v.Kind, v.Name}] = true
	}
	var out NamespaceResult
	out.PolicyProblems = InvalidDenyEntries(in.Policy)
	build := func(kind string, items []Item) []ItemResult {
		names := map[string]bool{}
		for n := range groups[kind] {
			names[n] = true
		}
		for _, it := range items {
			names[it.Name] = true
		}
		sorted := make([]string, 0, len(names))
		for n := range names {
			sorted = append(sorted, n)
		}
		sort.Strings(sorted)
		res := make([]ItemResult, 0, len(sorted))
		for _, n := range sorted {
			res = append(res, e.evalItem(kind, n, exists[kind][n], groups[kind][n], by))
		}
		return res
	}
	out.ToolServers = build(api.ToolServerKind, in.ToolServers)
	for i := range out.ToolServers {
		for j := range out.ToolServers[i].Versions {
			v := out.ToolServers[i].Versions[j]
			e.servers[ServerKey{in.Namespace.Name, v.Name}] = &v
		}
	}
	out.ToolProfiles = build(api.ToolProfileKind, in.ToolProfiles)

	for _, a := range in.Approvals {
		if seen[VersionKey{a.Spec.Subject.Kind, a.Spec.Subject.Name}] {
			continue
		}
		out.OrphanApprovals = append(out.OrphanApprovals, ApprovalResult{Name: a.Name, Decision: a.Spec.State, Mode: e.mode,
			Code: CodeSubjectNotFound, Message: "the version " + a.Spec.Subject.Name + " of kind " + a.Spec.Subject.Kind + " does not exist in the namespace " + e.ns.Name})
	}
	sort.Slice(out.OrphanApprovals, func(i, j int) bool { return out.OrphanApprovals[i].Name < out.OrphanApprovals[j].Name })
	return out
}
