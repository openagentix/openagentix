package api

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// The registry kinds of ADR 0033, slice 1: ToolServer and ToolProfile (the items), ToolServerVersion and ToolProfileVersion (one object per version, the
// whole spec immutable) and RegistryApproval (a decision about one version). In this release the types, the CRDs and the admission guard exist; the
// controller does not act on them yet. No upstream vocabulary: nothing here names a runtime, a gateway or a tool server product.

const (
	ToolServerKind           = "ToolServer"
	ToolServerPlural         = "toolservers"
	ToolServerVersionKind    = "ToolServerVersion"
	ToolServerVersionPlural  = "toolserverversions"
	ToolProfileKind          = "ToolProfile"
	ToolProfilePlural        = "toolprofiles"
	ToolProfileVersionKind   = "ToolProfileVersion"
	ToolProfileVersionPlural = "toolprofileversions"
	RegistryApprovalKind     = "RegistryApproval"
	RegistryApprovalPlural   = "registryapprovals"

	// The limits of ADR 0033, "Size limits". The CRDs say the same (a test compares them).
	MaxItemNameLength    = 40
	MaxVersionLength     = 40
	MaxDescriptionLength = 512
	MaxReasonLength      = 1024
	MaxURLLength         = 1008
	MaxToolNameLength    = 64
	MaxServerTools       = 256
	MaxProfileServers    = 16
	MaxToolsPerReference = 128
	MaxProfileTools      = 256

	// ItemNamePattern is a DNS label (no dots). VersionPattern is 1 to 40 characters of lower case letters, digits, '.' and '-', starting and ending with a
	// letter or digit. The name of a version object is <item>.<version>, so the first dot always splits it.
	ItemNamePattern = "^[a-z0-9]([-a-z0-9]*[a-z0-9])?$"
	VersionPattern  = "^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$"
	HashPattern     = "^sha256:[0-9a-f]{64}$"

	// The states of a version (section 3). They come from RegistryApproval objects, never from the version's own spec.
	StateDraft      = "Draft"
	StateApproved   = "Approved"
	StateDeprecated = "Deprecated"
	StateLapsed     = "Lapsed"
	StateRetired    = "Retired"

	// The approval modes of slice 1. The third mode, policy, follows in release 0.5 and is refused by the chart until then.
	ModeSelf      = "self"
	ModeTwoPerson = "two-person"

	TransportStreamableHTTP = "streamable-http"
	TransportSSE            = "sse"

	EffectRead    = "read"
	EffectWrite   = "write"
	EffectUnknown = "unknown"

	// The approver Role names the chart renders (unbound, no aggregation labels).
	RolePublisher = "openagentix-registry-publisher"
	RoleApprover  = "openagentix-registry-approver"
	RoleViewer    = "openagentix-registry-viewer"
)

var (
	itemNameRE = regexp.MustCompile(ItemNamePattern)
	versionRE  = regexp.MustCompile(VersionPattern)
	hashRE     = regexp.MustCompile(HashPattern)
)

// VersionStates in the order of ADR 0033, section 3.
var VersionStates = []string{StateDraft, StateApproved, StateDeprecated, StateLapsed, StateRetired}

// StateRank orders the decisions of approvals: when several valid approvals name one version, the most restrictive wins (Retired, then Deprecated, then
// Approved). Other states have rank 0.
func StateRank(state string) int {
	switch state {
	case StateRetired:
		return 3
	case StateDeprecated:
		return 2
	case StateApproved:
		return 1
	}
	return 0
}

// ValidItemName reports whether s is an item name: a DNS label of at most 40 characters, no dots.
func ValidItemName(s string) bool { return len(s) <= MaxItemNameLength && itemNameRE.MatchString(s) }

// ValidVersion reports whether s is a version string.
func ValidVersion(s string) bool { return len(s) <= MaxVersionLength && versionRE.MatchString(s) }

// ValidHash reports whether s is "sha256:" and 64 lower case hex characters.
func ValidHash(s string) bool { return hashRE.MatchString(s) }

// VersionObjectName is the name of a version object: <item>.<version>.
func VersionObjectName(item, version string) string { return item + "." + version }

// SplitVersionObjectName splits a version object's name at its first dot (an item name has no dot, a version string may have some).
func SplitVersionObjectName(name string) (item, version string, ok bool) {
	item, version, found := strings.Cut(name, ".")
	if !found || !ValidItemName(item) || !ValidVersion(version) {
		return "", "", false
	}
	return item, version, true
}

// RegistryOwner is spec.owner of an item: a team name, informational. It never decides access.
type RegistryOwner struct {
	Team string `json:"team"`
}

// Sharing is reserved in slice 1: any value is refused with "not available yet".
type Sharing struct {
	Namespaces []string `json:"namespaces,omitempty"`
}

// ItemSpec is the spec of a ToolServer or a ToolProfile.
type ItemSpec struct {
	Description string        `json:"description"`
	Owner       RegistryOwner `json:"owner"`
	Sharing     *Sharing      `json:"sharing,omitempty"`
}

// RemoteCredential names the header and the Secret key. The Secret's name is derived by the controller, never written here.
type RemoteCredential struct {
	Header string `json:"header"`
	Key    string `json:"key"`
}

// RemoteSource is an MCP endpoint that already runs.
type RemoteSource struct {
	URL        string            `json:"url"`
	Transport  string            `json:"transport"`
	Credential *RemoteCredential `json:"credential,omitempty"`
}

// ImageSource is a server image pinned by digest. In slice 1 only chart seeding writes it (the admission guard).
type ImageSource struct {
	Reference string `json:"reference"`
	Port      int32  `json:"port"`
}

// ServerSource has exactly one member set.
type ServerSource struct {
	Remote *RemoteSource `json:"remote,omitempty"`
	Image  *ImageSource  `json:"image,omitempty"`
}

// ToolEntry is one tool a server version is expected to offer.
type ToolEntry struct {
	Name   string `json:"name"`
	Effect string `json:"effect"`
}

// ToolServerVersionSpec is the immutable spec of a ToolServerVersion.
type ToolServerVersionSpec struct {
	ToolServer  string       `json:"toolServer"`
	Version     string       `json:"version"`
	PublishedBy string       `json:"publishedBy"`
	Source      ServerSource `json:"source"`
	Tools       []ToolEntry  `json:"tools"`
}

// ServerVersionRef names an exact server version and its content hash.
type ServerVersionRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Hash      string `json:"hash"`
}

// ProfileServer is one server version a profile version draws tools from.
type ProfileServer struct {
	ToolServerVersion ServerVersionRef `json:"toolServerVersion"`
	Tools             []string         `json:"tools"`
}

// ToolProfileVersionSpec is the immutable spec of a ToolProfileVersion.
type ToolProfileVersionSpec struct {
	ToolProfile string          `json:"toolProfile"`
	Version     string          `json:"version"`
	PublishedBy string          `json:"publishedBy"`
	CodeMode    bool            `json:"codeMode"`
	Servers     []ProfileServer `json:"servers"`
}

// ApprovalSubject is the version a decision is about, in the namespace of the approval. Hash is for Approved only.
type ApprovalSubject struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Hash string `json:"hash,omitempty"`
}

// PlatformApprover is the member `platform: {}` of an approver: a decision by the platform itself.
type PlatformApprover struct{}

// Approver has exactly one member set.
type Approver struct {
	User     string            `json:"user,omitempty"`
	Platform *PlatformApprover `json:"platform,omitempty"`
}

// RegistryApprovalSpec is the spec of a RegistryApproval. It never changes after create (the admission guard).
type RegistryApprovalSpec struct {
	Subject  ApprovalSubject `json:"subject"`
	State    string          `json:"state"`
	Approver Approver        `json:"approver"`
	Reason   string          `json:"reason"`
}

// RegistryStatusBase is the part of every registry status: observedGeneration and conditions.
type RegistryStatusBase struct {
	ObservedGeneration int64       `json:"observedGeneration"`
	Conditions         []Condition `json:"conditions"`
}

// Condition returns the condition of type t (zero value when absent).
func (s RegistryStatusBase) Condition(t string) Condition {
	for _, c := range s.Conditions {
		if c.Type == t {
			return c
		}
	}
	return Condition{}
}

// SetCondition sets c. LastTransitionTime moves only when the status value changes.
func (s *RegistryStatusBase) SetCondition(c Condition, now string, generation int64) {
	c.ObservedGeneration = generation
	for i, old := range s.Conditions {
		if old.Type != c.Type {
			continue
		}
		if old.Status == c.Status && old.LastTransitionTime != "" {
			c.LastTransitionTime = old.LastTransitionTime
		} else {
			c.LastTransitionTime = now
		}
		s.Conditions[i] = c
		return
	}
	c.LastTransitionTime = now
	s.Conditions = append(s.Conditions, c)
}

// VersionCounts is how many versions of a ToolServer are in each state.
type VersionCounts struct {
	Approved   int32 `json:"approved"`
	Draft      int32 `json:"draft"`
	Deprecated int32 `json:"deprecated"`
	Lapsed     int32 `json:"lapsed"`
	Retired    int32 `json:"retired"`
}

// ServerUsers and ProfileUsers are counts, never lists.
type ServerUsers struct {
	Profiles int32 `json:"profiles"`
	Agents   int32 `json:"agents"`
}
type ProfileUsers struct {
	Agents int32 `json:"agents"`
}

// ToolServerStatus is the status contract of a ToolServer.
type ToolServerStatus struct {
	RegistryStatusBase
	Versions   VersionCounts  `json:"versions"`
	UsedBy     ServerUsers    `json:"usedBy"`
	Controller map[string]any `json:"controller,omitempty"`
}

// ToolServerVersionStatus is the status contract of a ToolServerVersion. Reachable is "true", "false" or "unknown", as strings.
type ToolServerVersionStatus struct {
	RegistryStatusBase
	Hash             string         `json:"hash,omitempty"`
	State            string         `json:"state,omitempty"`
	Approvals        []string       `json:"approvals"`
	CredentialSecret string         `json:"credentialSecret,omitempty"`
	Reachable        string         `json:"reachable,omitempty"`
	Controller       map[string]any `json:"controller,omitempty"`
}

// ToolProfileStatus is the status contract of a ToolProfile.
type ToolProfileStatus struct {
	RegistryStatusBase
	ServedVersion string         `json:"servedVersion,omitempty"`
	UsedBy        ProfileUsers   `json:"usedBy"`
	Controller    map[string]any `json:"controller,omitempty"`
}

// ToolProfileVersionStatus is the status contract of a ToolProfileVersion. Tools are the agent-side tool names.
type ToolProfileVersionStatus struct {
	RegistryStatusBase
	Hash       string         `json:"hash,omitempty"`
	State      string         `json:"state,omitempty"`
	Approvals  []string       `json:"approvals"`
	Tools      []string       `json:"tools"`
	Gateway    string         `json:"gateway,omitempty"`
	Controller map[string]any `json:"controller,omitempty"`
}

// RegistryApprovalStatus is the status contract of a RegistryApproval. EvaluatedMode is the mode under which the approval was first accepted.
type RegistryApprovalStatus struct {
	RegistryStatusBase
	EvaluatedMode string         `json:"evaluatedMode,omitempty"`
	ApprovedVia   string         `json:"approvedVia,omitempty"`
	Controller    map[string]any `json:"controller,omitempty"`
}

func statusPatch(s any) map[string]any {
	b, _ := json.Marshal(s)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return map[string]any{"status": m}
}

// Patch returns the merge patch body for the status subresource. Lists are always present (empty, never null).
func (s ToolServerStatus) Patch() map[string]any {
	if s.Conditions == nil {
		s.Conditions = []Condition{}
	}
	return statusPatch(s)
}
func (s ToolServerVersionStatus) Patch() map[string]any {
	if s.Conditions == nil {
		s.Conditions = []Condition{}
	}
	if s.Approvals == nil {
		s.Approvals = []string{}
	}
	return statusPatch(s)
}
func (s ToolProfileStatus) Patch() map[string]any {
	if s.Conditions == nil {
		s.Conditions = []Condition{}
	}
	return statusPatch(s)
}
func (s ToolProfileVersionStatus) Patch() map[string]any {
	if s.Conditions == nil {
		s.Conditions = []Condition{}
	}
	if s.Approvals == nil {
		s.Approvals = []string{}
	}
	if s.Tools == nil {
		s.Tools = []string{}
	}
	return statusPatch(s)
}
func (s RegistryApprovalStatus) Patch() map[string]any {
	if s.Conditions == nil {
		s.Conditions = []Condition{}
	}
	return statusPatch(s)
}

// RegistryObject is a decoded registry object: S is its spec type, T its status type.
type RegistryObject[S, T any] struct {
	APIVersion string     `json:"apiVersion"`
	Kind       string     `json:"kind"`
	Metadata   ObjectMeta `json:"metadata"`
	Spec       S          `json:"spec"`
	Status     T          `json:"status"`
}

// Deleting reports whether deletion was requested.
func (o *RegistryObject[S, T]) Deleting() bool { return o.Metadata.DeletionTimestamp != "" }

type (
	ToolServer         = RegistryObject[ItemSpec, ToolServerStatus]
	ToolServerVersion  = RegistryObject[ToolServerVersionSpec, ToolServerVersionStatus]
	ToolProfile        = RegistryObject[ItemSpec, ToolProfileStatus]
	ToolProfileVersion = RegistryObject[ToolProfileVersionSpec, ToolProfileVersionStatus]
	RegistryApproval   = RegistryObject[RegistryApprovalSpec, RegistryApprovalStatus]
)

func registryFromObject[S, T any](o map[string]any, kind string) (*RegistryObject[S, T], error) {
	b, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	var x RegistryObject[S, T]
	if err := json.Unmarshal(b, &x); err != nil {
		return nil, fmt.Errorf("decode %s: %w", kind, err)
	}
	if x.Kind != kind || x.APIVersion != APIVersion {
		return nil, fmt.Errorf("object is %s %s, not %s %s", x.APIVersion, x.Kind, APIVersion, kind)
	}
	return &x, nil
}

// The decoders take an unstructured object. Unknown fields are ignored (the CRD schema prunes them).
func ToolServerFromObject(o map[string]any) (*ToolServer, error) {
	return registryFromObject[ItemSpec, ToolServerStatus](o, ToolServerKind)
}
func ToolServerVersionFromObject(o map[string]any) (*ToolServerVersion, error) {
	return registryFromObject[ToolServerVersionSpec, ToolServerVersionStatus](o, ToolServerVersionKind)
}
func ToolProfileFromObject(o map[string]any) (*ToolProfile, error) {
	return registryFromObject[ItemSpec, ToolProfileStatus](o, ToolProfileKind)
}
func ToolProfileVersionFromObject(o map[string]any) (*ToolProfileVersion, error) {
	return registryFromObject[ToolProfileVersionSpec, ToolProfileVersionStatus](o, ToolProfileVersionKind)
}
func RegistryApprovalFromObject(o map[string]any) (*RegistryApproval, error) {
	return registryFromObject[RegistryApprovalSpec, RegistryApprovalStatus](o, RegistryApprovalKind)
}

// RegistryPublicStatusFields lists, per kind, the status fields that are part of the contract, besides status.controller.
var RegistryPublicStatusFields = map[string][]string{
	ToolServerKind:         {"conditions", "observedGeneration", "versions", "usedBy"},
	ToolServerVersionKind:  {"conditions", "observedGeneration", "hash", "state", "approvals", "credentialSecret", "reachable"},
	ToolProfileKind:        {"conditions", "observedGeneration", "servedVersion", "usedBy"},
	ToolProfileVersionKind: {"conditions", "observedGeneration", "hash", "state", "approvals", "tools", "gateway"},
	RegistryApprovalKind:   {"conditions", "observedGeneration", "evaluatedMode", "approvedVia"},
}

// Reasons of the registry kinds, by kind and condition type. The promises (what Ready or Accepted means) are in the CRDs and the reference page. The table
// is the whole vocabulary: when the controller starts to set conditions, a test fails on a reason that is not here, and the reference page prints this table.
var registryReasons = map[string][]Reason{
	"ToolServer/Ready": {
		{"Ready", "True", "at least one version is Approved, Deprecated or Lapsed and, where the tool gateway can report on it, the gateway reports it reachable"},
		{"AwaitingApproval", "False", "no version is approved yet; the message names the mode, the Role that can approve and the approver contact"},
		{"AllRetired", "False", "every version is retired"},
		{"NamespaceTerminating", "False", "the namespace is being deleted, so no version in it is served, gets new use or is kept running"},
		{"Blocked", "False", "the platform deny list stops it (an image digest or an origin), or, for every version, the origin allow-list does not name the origin (the message names the value to set)"},
		{"NotReachable", "False", "the tool gateway reports a backend of it not ready"},
		{"ReachabilityUnknown", "Unknown", "no report from the tool gateway"},
		{"Unknown", "Unknown", "the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes"},
	},
	"ToolServer/Synced": {
		{"Synced", "True", "the last pass could read everything it needed"},
		{"TransientError", "False", "a read failed; the other conditions are the last known state"},
	},
	"ToolServerVersion/Accepted": {
		{"Accepted", "True", "the version passes the schema, the policy and its reference checks"},
		{"PolicyViolation", "False", "the policy refuses it (for example an origin that is not allowed); each refusal is a sentence in the message"},
		{"OriginNotAllowed", "False", "a remote server version whose origin is not in controlPlane.policy.registry.allowedRemoteOrigins, or is http for a host outside the cluster: it cannot count as approved, whatever its approvals. The message names the origin and the value to set. The deny list wins over it (the reason is then Blocked)"},
		{"ReferenceNotFound", "False", "an object it names does not exist (its ToolServer)"},
		{"HashMismatch", "False", "a hash that something pins does not match the version's content"},
		{"Blocked", "False", "the platform deny list stops it"},
		{"Unknown", "Unknown", "the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes"},
	},
	"ToolProfile/Ready": {
		{"Ready", "True", "status.servedVersion is rendered on the tool gateway, no server version it names is retired or blocked, and the gateway reports it ready"},
		{"AwaitingApproval", "False", "no version is approved yet; the message names the mode, the Role that can approve and the approver contact"},
		{"AllRetired", "False", "every version is retired or blocked"},
		{"ServerRetired", "False", "a server version the profile names is retired"},
		{"NamespaceTerminating", "False", "the namespace is being deleted, or a server version the profile names is in a namespace that is being deleted: nothing is served, gets new use or is kept running"},
		{"Blocked", "False", "the platform policy stops a server version the profile names (the deny list, or an origin the allow-list does not name)"},
		{"ReferenceNotFound", "False", "a server version a version of the profile names does not exist"},
		{"HashMismatch", "False", "the hash a version of the profile pins is not the hash of that server version"},
		{"PolicyViolation", "False", "a version of the profile names a server version the policy does not admit, or a tool that server version does not offer; the message says which"},
		{"Lapsed", "False", "a server version a version of the profile names has no approval that counts now, so a new use waits"},
		{"Unknown", "Unknown", "a server version the profile names is in a namespace the controller has not loaded: nothing was decided, it tries again. Also used when the API server refused the full status (see the same reason of the other kinds)"},
		{"NotRendered", "False", "the version is not on a ready tool gateway yet, a gateway cap held it back, or its gateway name is in use by another profile version (the message starts with NameCollision); the message says which"},
		{"RenderRefused", "False", "the cluster refused the tool gateway of the served version when the controller checked it with a dry run, before any write (or refused a write after the check accepted it): an admission policy, a schema or a right, and a name is not taken; the message repeats the chart's own policy sentence when there is one; it is checked again at a longer wait each time (ADR 0033 Amendment 9)"},
		{"GatewayNotReady", "False", "the tool gateway reports it not ready"},
		{"GatewayUnknown", "Unknown", "no report from the tool gateway yet: the controller has not read the gateway of the served version, or the gateway does not report a state. Without the gateway settings in the catalog (the registry on but no gateways) a profile that has a version to serve stays Unknown"},
	},
	"ToolProfile/Synced": {
		{"Synced", "True", "the last pass could read everything it needed"},
		{"TransientError", "False", "a read failed; the other conditions are the last known state"},
	},
	"ToolProfileVersion/Accepted": {
		{"Accepted", "True", "the version passes the schema, the policy and its reference checks"},
		{"PolicyViolation", "False", "the policy refuses it (for example a server version in another team's namespace); each refusal is a sentence in the message"},
		{"ReferenceNotFound", "False", "a server version it names does not exist"},
		{"HashMismatch", "False", "the hash of a reference does not match that server version's hash"},
		{"Blocked", "False", "the platform policy stops a server version it names (the deny list, or an origin the allow-list does not name)"},
		{"Unknown", "Unknown", "the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes"},
	},
	"RegistryApproval/Accepted": {
		{"Accepted", "True", "the approval is valid and counts"},
		{"SubjectNotFound", "False", "the version it names does not exist in this namespace"},
		{"HashMismatch", "False", "an Approved decision whose hash does not equal the version's hash counts as no approval"},
		{"SelfApproval", "False", "mode two-person: the approver is the version's publisher, unless that one identity is a listed GitOps identity whose name starts with system: (Approved only)"},
		{"SharedIdentity", "False", "mode two-person: the publisher or the approver is a ServiceAccount, and not both are listed GitOps identities (Approved only)"},
		{"PlatformApprovalNotAllowed", "False", "approver.platform from an identity that is not listed (the admission guard refuses this first; this is the controller's second check)"},
		{"PolicyViolation", "False", "the approval is malformed: the decision is not Approved, Deprecated or Retired, or the approver is not exactly one of a user and the platform"},
		{"NotConsidered", "False", "more than 64 Approved decisions name the version: only the oldest 64 are judged"},
		{"Unknown", "Unknown", "the controller could not write the full status of this object because the API server refused it: nothing is reported, not even the state. The controller logs it once and writes the full status again when the object changes"},
	},
}

// RegistryReasonsFor returns the documented reasons of a condition type of a registry kind, in table order.
func RegistryReasonsFor(kind, condType string) []Reason {
	return append([]Reason(nil), registryReasons[kind+"/"+condType]...)
}

// ValidRegistryReason reports whether reason is documented for the condition type of the kind.
func ValidRegistryReason(kind, condType, reason string) bool {
	for _, r := range registryReasons[kind+"/"+condType] {
		if r.Reason == reason {
			return true
		}
	}
	return false
}
