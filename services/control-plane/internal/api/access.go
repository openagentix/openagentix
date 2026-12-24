package api

import (
	"encoding/json"
	"fmt"
)

// AgentAccess (ADR 0016): one caller identity may call some agents of the same namespace, with which user ids and which
// A2A methods. The controller checks it against the policy and publishes the accepted rules for the A2A gate.

const (
	AccessKind   = "AgentAccess"
	AccessPlural = "agentaccesses"

	// AccessIdentityPrefix starts the identity string of a ServiceAccount as the gate matches it: status.caller.
	AccessIdentityPrefix = "serviceaccount:"
	// MaxAccessAgents is the most agents one AgentAccess may name; MaxAccessMethods the most methods.
	MaxAccessAgents  = 16
	MaxAccessMethods = 8
	// MaxAccessEntries and MaxAccessBytes are what the access list may hold: the controller stops below the gate's own
	// ceilings (500 entries, 512 KiB) so a list it writes always fits the gate and the admission policy.
	MaxAccessEntries = 500
	MaxAccessBytes   = 448 << 10

	CondAccessAccepted = CondAccepted
	CondAccessReady    = CondReady
	CondAccessSynced   = CondSynced
)

// AccessMethods are the A2A methods a rule may list at all. ListTasks and the push notification configuration methods are not
// here and can never be offered by the policy (ADR 0016).
var AccessMethods = []string{"SendMessage", "SendStreamingMessage", "GetTask", "CancelTask", "SubscribeToTask"}

// DefaultAccessMethods is the policy's default for access.allowedMethods.
var DefaultAccessMethods = []string{"SendMessage", "SendStreamingMessage"}

// ServiceAccountRef names a ServiceAccount.
type ServiceAccountRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

// AccessCaller is the identity source: exactly one member is set. Only a ServiceAccount exists in 0.3.
type AccessCaller struct {
	ServiceAccount *ServiceAccountRef `json:"serviceAccount,omitempty"`
}

// AccessAgent names an agent of the namespace.
type AccessAgent struct {
	Name string `json:"name"`
}

// AccessUserID is the user id rule: exactly one member is set.
type AccessUserID struct {
	Exact  string `json:"exact,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Fixed  string `json:"fixed,omitempty"`
}

// AccessSpec is the spec of an AgentAccess.
type AccessSpec struct {
	Caller  AccessCaller  `json:"caller"`
	Agents  []AccessAgent `json:"agents"`
	UserID  AccessUserID  `json:"userId"`
	Methods []string      `json:"methods"`
}

// AccessControllerState is private bookkeeping under status.controller. It may change without notice.
type AccessControllerState struct {
	// ListHash is the hash of the access list that was last written (the same for every rule).
	ListHash string `json:"listHash"`
	// AgentUIDs are the objects that stood behind the agent names of the rule when the controller first saw each of them for this
	// generation of the rule. A name whose object is another one now is not kept in force (reason AgentChanged).
	AgentUIDs []AgentUID `json:"agentUIDs"`
}

// AgentUID is the object (uid) behind an agent name.
type AgentUID struct {
	Name string `json:"name"`
	UID  string `json:"uid"`
}

// AccessStatus is the status contract of an AgentAccess: conditions, observedGeneration and the facts below.
type AccessStatus struct {
	ObservedGeneration int64       `json:"observedGeneration"`
	Conditions         []Condition `json:"conditions"`
	// Caller is the identity as the gate matches it, "serviceaccount:<namespace>/<name>": an opaque string.
	Caller     string   `json:"caller"`
	Agents     []string `json:"agents"`  // "<namespace>/<name>" as published
	Methods    []string `json:"methods"` // as published
	Violations []string `json:"violations"`

	Controller AccessControllerState `json:"controller"`
}

// AgentAccess is the decoded object.
type AgentAccess struct {
	APIVersion string       `json:"apiVersion"`
	Kind       string       `json:"kind"`
	Metadata   ObjectMeta   `json:"metadata"`
	Spec       AccessSpec   `json:"spec"`
	Status     AccessStatus `json:"status"`
}

// AccessFromObject decodes an unstructured object. Unknown fields are ignored (the CRD schema prunes them).
func AccessFromObject(o map[string]any) (*AgentAccess, error) {
	b, err := json.Marshal(o)
	if err != nil {
		return nil, err
	}
	var a AgentAccess
	if err := json.Unmarshal(b, &a); err != nil {
		return nil, fmt.Errorf("decode AgentAccess: %w", err)
	}
	if a.Kind != AccessKind || a.APIVersion != APIVersion {
		return nil, fmt.Errorf("object is %s %s, not %s %s", a.APIVersion, a.Kind, APIVersion, AccessKind)
	}
	return &a, nil
}

// Deleting reports whether deletion was requested.
func (a *AgentAccess) Deleting() bool { return a.Metadata.DeletionTimestamp != "" }

// Condition returns the condition of type t (zero value when absent).
func (s AccessStatus) Condition(t string) Condition {
	for _, c := range s.Conditions {
		if c.Type == t {
			return c
		}
	}
	return Condition{}
}

// SetCondition sets c. LastTransitionTime moves only when the status value changes.
func (s *AccessStatus) SetCondition(c Condition, now string, generation int64) {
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

// Patch returns the merge patch body for the status subresource. Lists are always present (empty, never null).
func (s AccessStatus) Patch() map[string]any {
	if s.Conditions == nil {
		s.Conditions = []Condition{}
	}
	if s.Agents == nil {
		s.Agents = []string{}
	}
	if s.Methods == nil {
		s.Methods = []string{}
	}
	if s.Violations == nil {
		s.Violations = []string{}
	}
	if s.Controller.AgentUIDs == nil {
		s.Controller.AgentUIDs = []AgentUID{}
	}
	b, _ := json.Marshal(s)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return map[string]any{"status": m}
}

// AccessPublicStatusFields lists the status fields that are part of the contract, besides status.controller.
var AccessPublicStatusFields = []string{"conditions", "observedGeneration", "caller", "agents", "methods", "violations"}

// Reasons of an AgentAccess. The table is the whole vocabulary: a test fails when the code sets a reason that is not here,
// and the README prints it.
var accessReasons = map[string][]Reason{
	CondAccepted: {
		{"Accepted", "True", "the rule passes the policy and conflicts with no other rule"},
		{"ShadowedByChart", "True", "a chart caller rule names the same ServiceAccount: the rule is published, the gate uses the chart rule while it exists"},
		{"PolicyViolation", "False", "one or more policy rules refused it; each is one sentence in status.violations"},
		{"Conflict", "False", "another accepted rule already holds this identity for one of these agents, or its user id space overlaps another caller's; the message names the other rule"},
		{"LimitReached", "False", "accepting it would pass the policy's maxGrants or the size ceiling of the access list; older rules keep their place"},
	},
	CondReady: {
		{"Ready", "True", "the rule is in the published access list, as written for status.observedGeneration; every gate replica loads it within 120 seconds on default kubelet settings"},
		{"NotAccepted", "False", "the rule is refused; it is not in the list"},
		{"PublishFailed", "False", "writing the access list failed; the message says whether the controller then wrote the empty list"},
		{"AgentChanged", "False", "an agent named by the rule is another object now (deleted, or deleted and created again under the same name); its grant is not in the list until the rule is edited"},
		{"NotSynced", "False", "the controller has not finished reading all rules since it started; nothing is published yet"},
	},
	CondSynced: {
		{"Synced", "True", "the last pass could read everything it needed"},
		{"TransientError", "False", "a read failed; the other conditions are the last known state"},
	},
}

// AccessReasonsFor returns the documented reasons of a condition type of an AgentAccess, in table order.
func AccessReasonsFor(condType string) []Reason {
	return append([]Reason(nil), accessReasons[condType]...)
}

// ValidAccessReason reports whether reason is documented for the condition type of an AgentAccess.
func ValidAccessReason(condType, reason string) bool {
	for _, r := range accessReasons[condType] {
		if r.Reason == reason {
			return true
		}
	}
	return false
}
