// Package registry is the decision logic of the governed registry (ADR 0033): the state of every version, which
// approval decided it, which version an item serves, and what an agent gets when it names a tool profile.
//
// It is pure. It reads no cluster, no file and no clock (the time is an input), imports no client library and holds no
// upstream vocabulary. It never trusts a status value found on an object: the callers pass specs, and the state is
// recomputed from them on every call (ADR 0033 Amendment 2, point 12). Labels and annotations are not inputs.
//
// The same input in any order gives the same output. Ties are broken by creation time, then by name.
package registry

import (
	"encoding/json"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// The limits of this package. They are not in the ADR (it names size limits for objects and targets per cluster, not caps
// for an evaluation); these are chosen and recorded in the reference page.
const (
	// MaxVersionsPerItem is how many versions of one item that have a counting approval (Approved or Deprecated) are considered
	// for new use and for serving: the newest ones by creation time, then version order, then name. Drafts and lapsed versions
	// are not counted, so they never push an approved version out. An older version is still evaluated (a retirement must keep
	// applying), but a new reference to it is refused with NotConsidered and it is never served. The number of objects is bounded
	// by the ResourceQuota of the namespace (ADR 0033, section 2).
	MaxVersionsPerItem = 500
	// MaxApprovalsPerVersion is how many Approved decisions of one version are judged, oldest first, then by name. A decision
	// that is malformed does not use a place. Every Retired and Deprecated decision is judged, with no cap: each costs the same
	// small amount, and a flood must never hide a stop.
	MaxApprovalsPerVersion = 64
)

// KnownKey names content the caller remembers having counted as approved: the kind, the object name and the hash. A version whose
// content hash differs from the remembered one is not known.
type KnownKey struct {
	Kind string
	Name string
	Hash string
}

// VersionKey names a version object in the namespace being evaluated.
type VersionKey struct {
	Kind string // api.ToolServerVersionKind or api.ToolProfileVersionKind
	Name string // the object name, <item>.<version>
}

// ServerKey names a server version object in any namespace.
type ServerKey struct {
	Namespace string
	Name      string
}

// Namespace is what the policy says about the namespace of the objects.
type Namespace struct {
	Name string
	// Mode is "self" or "two-person". Anything else is read as "two-person" (the stricter): the mode "policy" is not built.
	Mode string
	// StrictFrom is the date the namespace's mode entry may carry (ADR 0033 Amendment 3). When it is set and the mode is not
	// self, an approval is judged under self only if both the approval and the version it names were created before it.
	// Zero means there is no date: the mode applies to every approval.
	StrictFrom time.Time
	// Terminating is true when the namespace has a deletion timestamp.
	Terminating bool
	// TerminatingUnknown is true when the caller needed the phase of the namespace and could not read it. It is treated like Terminating for one
	// purpose only: a version that the caller remembers as stopped (ItemInput.Stopped) is not brought back to a yes (ADR 0033 Amendment 6, point 6).
	TerminatingUnknown bool
	// ApproverContact is the team or group name the policy gives for the namespace. Shown in sentences, never a person.
	ApproverContact string
}

// Policy holds the identity lists and the deny list of the platform policy.
type Policy struct {
	PlatformApprovers []string
	BreakGlass        []string
	GitOps            []string
	DenyDigests       []string
	DenyOrigins       []string
	// AllowOrigins is the origin allow-list for remote servers (controlPlane.policy.registry.allowedRemoteOrigins, ADR 0033 Amendment 6, point 3).
	// A remote server version counts only when its normalised origin equals an entry, and is https unless its host is inside the cluster (ends in
	// .svc or .svc.cluster.local). Empty means no remote server counts. Image-sourced versions are not affected. The deny list wins.
	AllowOrigins []string
	// SeedOrigins are the origins of the chart's seeded endpoints (the catalog's registry.seedOrigins, ADR 0033 Amendment 11, point 7). They are not an allow-list:
	// an origin here lets a version count only when that version is a chart- version of the platform namespace whose hash is in the seed list. A team version on
	// the same origin is judged by AllowOrigins alone. They never reach the tool gateway controller.
	SeedOrigins []string
}

// Item is an item object (a ToolServer or a ToolProfile). Only its existence and name matter: its spec carries no trust.
type Item struct {
	Name    string
	Created time.Time
}

// Version is a version object: its kind, name, creation time and the spec exactly as stored.
type Version struct {
	Kind    string
	Name    string
	Created time.Time
	Spec    json.RawMessage
}

// Approval is a RegistryApproval object.
type Approval struct {
	Name    string
	Created time.Time
	Spec    api.RegistryApprovalSpec
	// Creator is the authenticated identity that created the object, when the caller knows it from a source it trusts
	// (an audit record). Empty means unknown. The kind carries no such field.
	Creator string
}

// ApprovalResult is the verdict on one approval.
type ApprovalResult struct {
	Name     string
	Decision string // the approval's own state: Approved, Deprecated or Retired
	Accepted bool   // valid, and it counts
	Decisive bool   // it is the approval that decided the version's state
	Code     string
	Message  string
	// Mode is the approval mode the verdict was made under (for status.evaluatedMode).
	Mode string
	// ApprovedVia is "GitOps" when the cluster saw listed applier identities and not two people: two listed identities, or one listed system: identity that both published and approved (ADR 0033 Amendment 5).
	ApprovedVia string
}

// Decision is a yes or no with its reason: Code is a code of reasons.go and Message a sentence for a person.
type Decision struct {
	Allowed bool
	Code    string
	Message string
}

// PolicyProblem is an entry of the policy that has no normal form (so it can never match). It must be refused when the policy is loaded (a duty of the controller work and the chart); until then the evaluation reports it and keeps working with the valid entries.
type PolicyProblem struct {
	List   string // the policy list the entry is in, for example denyOrigins
	Entry  string
	Reason string
}

// PinResult is the verdict on one server version a profile version pins.
type PinResult struct {
	Namespace string
	Name      string
	Hash      string // the hash the profile version pins
	OK        bool
	// Stop is true when the pin makes a running use stop (retired, blocked, wrong hash, not allowed), as opposed to one
	// that only is not usable yet (a draft).
	Stop bool
	// Unknown is true when the namespace the server version is in is not loaded: nothing is known, so nothing is refused.
	Unknown bool
	Code    string
	Message string
}

// VersionResult is the evaluation of one version.
type VersionResult struct {
	Kind    string
	Name    string
	Item    string
	Version string
	Created time.Time
	Hash    string // computed from the spec; "" when the spec cannot be hashed

	// State is Draft, Approved, Deprecated, Lapsed or Retired (api.State...). Blocked is separate: a blocked version has the
	// state its approvals give, and is not served.
	State        string
	StateCode    string // why: for Draft the reason it is not approved, for the others the code of the state
	StateMessage string
	DecidedBy    string // the approval that decided the state, "" when none (Draft, Lapsed, a seed that left the list)
	Approvals    []ApprovalResult
	// ApprovalNames are the names of the approvals that count, for status.approvals, sorted.
	ApprovalNames []string

	Accepted        bool // the Accepted condition
	AcceptedCode    string
	AcceptedMessage string

	Blocked   bool
	BlockedBy string // "digest", "origin", "origin allow-list" or "spec"
	// Origin is the normal form of the origin of a remote source, "" for any other source or when it has no normal form.
	Origin string

	NewUse      Decision // may a new reference name it
	KeepRunning Decision // may what already uses it keep using it
	Served      bool     // it is the version its item serves
	BeyondCap   bool     // older than the newest MaxVersionsPerItem versions of its item
	Held        string   // a sentence when a cap of the tool gateways holds it back (input), "" otherwise

	Tools       []string            // server versions: the tool names it offers
	toolSet     map[string]struct{} // Tools as a set, built once per version
	seedUnknown bool                // a chart- version while the list of seeded hashes is not loaded
	Pins        []PinResult         // profile versions: one per server reference
}

// Counts is status.versions of an item, plus the number of blocked versions.
type Counts struct {
	api.VersionCounts
	Blocked int32
}

// ItemResult is the evaluation of one item.
type ItemResult struct {
	Kind     string // api.ToolServerKind or api.ToolProfileKind
	Name     string
	Exists   bool
	Versions []VersionResult // newest first
	Counts   Counts
	Served   string // the version string it serves, "" when none
	// ServedObject is the name of the served version object, "" when none.
	ServedObject string
	// Code and Message are the item's Ready reason: CodeReady when something is served.
	Code    string
	Message string
	// PolicyProblems are the entries of the policy that have no normal form.
	PolicyProblems []PolicyProblem
}

// Version returns the result for a version object name.
func (r *ItemResult) Version(objectName string) *VersionResult {
	for i := range r.Versions {
		if r.Versions[i].Name == objectName {
			return &r.Versions[i]
		}
	}
	return nil
}

// Held names version objects that a cap of the tool gateways holds back (value: the sentence).
type Held map[VersionKey]string
