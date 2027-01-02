package registryctl

import (
	"encoding/json"
	"sort"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// The status of each kind is built from the result of the decision logic and from nothing found on the object, except the time a condition
// last changed (kept while its status value stays the same).

// conditions builds the conditions of one object. A reason that the reference page does not document is a bug: it is logged and replaced by
// the kind's catch-all reason, so the public vocabulary stays the documented one.
func (c *Controller) conditions(kind string, o *obj, stamp string, want ...api.Condition) []api.Condition {
	var found struct {
		Conditions []api.Condition `json:"conditions"`
	}
	if len(o.Status) > 0 {
		_ = json.Unmarshal(o.Status, &found)
	}
	out := make([]api.Condition, 0, len(want))
	for _, w := range want {
		if !api.ValidRegistryReason(kind, w.Type, w.Reason) {
			c.cfg.Log.Error("registry reason is not documented: this is a bug", "outcome", "bad_reason", "kind", kind, "condition", w.Type, "reason", w.Reason)
			w = fallback(kind, w)
		}
		w.Message = limitText(w.Message, 1024)
		w.ObservedGeneration = o.Gen
		w.LastTransitionTime = stamp
		// keep the time of the last change while the status value is the same as the one found (the only thing read from a found status)
		for _, f := range found.Conditions {
			if f.Type == w.Type && f.Status == w.Status && f.LastTransitionTime != "" {
				w.LastTransitionTime = f.LastTransitionTime
			}
		}
		out = append(out, w)
	}
	return out
}

func fallback(kind string, w api.Condition) api.Condition {
	switch w.Type {
	case "Accepted":
		w.Status, w.Reason = "False", "PolicyViolation"
		if kind == api.RegistryApprovalKind {
			w.Reason = "PolicyViolation"
		}
	default:
		w.Status, w.Reason = "Unknown", "GatewayUnknown"
		if kind == api.ToolServerKind {
			w.Reason = "ReachabilityUnknown"
		}
	}
	return w
}

func accepted(ok bool) string {
	if ok {
		return "True"
	}
	return "False"
}

// itemStatus is the status of a ToolServer or a ToolProfile.
func (c *Controller) itemStatus(k Key, res registry.ItemResult, snap snapshot, stamp string) map[string]any {
	o := c.objOf(k.NS, k.Kind, k.Name)
	if o == nil {
		o = &obj{}
	}
	status, reason, msg := readyOf(k.Kind, res, snap.facts, c.seededVersion(k.NS, res.Served))
	conds := c.conditions(k.Kind, o, stamp, api.Condition{Type: "Ready", Status: status, Reason: reason, Message: msg})
	base := api.RegistryStatusBase{ObservedGeneration: o.Gen, Conditions: conds}
	if k.Kind == api.ToolServerKind {
		// usedBy.agents is 0 because no agent can name a registry item in this release (toolProfileRef is refused), not because it was counted.
		return api.ToolServerStatus{RegistryStatusBase: base, Versions: res.Counts.VersionCounts, UsedBy: api.ServerUsers{Profiles: snap.usedBy}}.Patch()["status"].(map[string]any)
	}
	return api.ToolProfileStatus{RegistryStatusBase: base, ServedVersion: res.Served}.Patch()["status"].(map[string]any)
}

// readyOf is the Ready condition of an item. A ToolServer is Ready when a version is served: its promise asks for a gateway report only "where the
// tool gateway can report on it", and the gateways report per profile, not per server (the versions say reachable). A ToolProfile's promise needs a rendered
// tool gateway that reports ready: with no facts from the gateway controller it is Unknown, never True; with them it is True when the served version's gateway
// is ready, and False with NotRendered or GatewayNotReady otherwise.
func readyOf(kind string, res registry.ItemResult, facts *GatewayFacts, seeded bool) (status, reason, msg string) {
	switch {
	case res.Code == registry.CodeReady && kind == api.ToolServerKind:
		return "True", "Ready", res.Message
	case res.Code == registry.CodeReady && seeded:
		// a chart-seeded version: its tool gateway is the chart's, which this controller does not read, so the fact is unknown and not a guess (ADR 0033 Amendment 11)
		return "Unknown", "GatewayUnknown", "the version " + res.Served + " is seeded by the chart: it is served, and its tool gateway is the chart's own, which this controller does not read"
	case res.Code == registry.CodeReady:
		return profileReady(res, facts)
	case res.Code == registry.CodeUnknown:
		return "Unknown", "Unknown", res.Message
	}
	return "False", res.Code, res.Message
}

func profileReady(res registry.ItemResult, facts *GatewayFacts) (status, reason, msg string) {
	noReport := "no tool gateway has reported on the version " + res.Served + ", the one the profile serves"
	if facts == nil {
		return "Unknown", "GatewayUnknown", noReport
	}
	g, ok := facts.Versions[res.ServedObject]
	switch {
	case !ok:
		return "Unknown", "GatewayUnknown", noReport
	case g.Name == "":
		m := g.NotRendered
		if m == "" {
			m = "the version " + res.Served + " is not on a tool gateway yet"
		}
		return "False", registry.HeldCode(m), m
	}
	m := g.Message
	if m == "" {
		m = "the tool gateway of the version " + res.Served + " reports " + g.Ready
	}
	switch g.Ready {
	case "True":
		return "True", "Ready", "the version " + res.Served + " is served and its tool gateway reports ready"
	case "False":
		return "False", "GatewayNotReady", m
	}
	return "Unknown", "GatewayUnknown", m
}

// versionStatus is the status of a ToolServerVersion or a ToolProfileVersion.
func (c *Controller) versionStatus(kind, ns string, v registry.VersionResult, o *obj, snap snapshot, stamp string) map[string]any {
	aobj := snap.aobj
	st, reason, msg := "True", v.AcceptedCode, v.AcceptedMessage
	if !v.Accepted {
		st = "False"
	}
	switch {
	case v.Blocked && v.BlockedBy == registry.BlockedByAllowList:
		// the deny list did not name it: the origin allow-list does not (ADR 0033 Amendment 6, point 3). The message names the origin and the value to set.
		st, reason, msg = "False", registry.CodeOriginNotAllowed, v.KeepRunning.Message
	case v.Blocked && v.BlockedBy != "spec":
		st, reason, msg = "False", registry.CodeBlocked, "the platform deny list stops it ("+v.BlockedBy+"), whatever its approvals"
	}
	conds := c.conditions(kind, o, stamp, api.Condition{Type: "Accepted", Status: st, Reason: reason, Message: msg})
	base := api.RegistryStatusBase{ObservedGeneration: o.Gen, Conditions: conds}
	private := map[string]any{"stateCode": v.StateCode, "stateMessage": v.StateMessage}
	if v.DecidedBy != "" {
		private["decidedBy"] = v.DecidedBy
	}
	approvals, leftOut := capApprovals(v, aobj)
	if leftOut > 0 {
		private["approvalsLeftOut"] = leftOut
	}
	if kind == api.ToolServerVersionKind {
		// reachable is what the gateways that hold this version report about its entry (gateway.go), "unknown" when none does. credentialSecret is derived
		// from the spec alone: the controller cannot tell whether the Secret exists, and reads no Secret.
		reach := snap.reach[v.Name]
		if reach == "" {
			reach = "unknown"
		}
		return api.ToolServerVersionStatus{RegistryStatusBase: base, Hash: v.Hash, State: v.State, Approvals: approvals, CredentialSecret: credentialSecretOf(ns, o), Reachable: reach, Controller: private}.Patch()["status"].(map[string]any)
	}
	ps := api.ToolProfileVersionStatus{RegistryStatusBase: base, Hash: v.Hash, State: v.State, Approvals: approvals, Controller: private}
	if snap.facts != nil {
		if g, ok := snap.facts.Versions[v.Name]; ok && g.Name != "" {
			ps.Gateway, ps.Tools = g.Name, g.Tools
		}
	}
	return ps.Patch()["status"].(map[string]any)
}

// credentialSecretOf is the derived name of the credential Secret of a remote server version that declares one, "" for any other version.
func credentialSecretOf(ns string, o *obj) string {
	var s api.ToolServerVersionSpec
	if json.Unmarshal(o.Spec, &s) != nil || s.Source.Remote == nil || s.Source.Remote.Credential == nil {
		return ""
	}
	name, _ := registry.CredentialSecretName(ns, s.ToolServer, s.Source.Remote.URL)
	return name
}

// approvalStatus is the status of a RegistryApproval that names a version of the namespace.
func (c *Controller) approvalStatus(a registry.ApprovalResult, o *obj, stamp string) map[string]any {
	conds := c.conditions(api.RegistryApprovalKind, o, stamp, api.Condition{Type: "Accepted", Status: accepted(a.Accepted), Reason: a.Code, Message: a.Message})
	st := api.RegistryApprovalStatus{RegistryStatusBase: api.RegistryStatusBase{ObservedGeneration: o.Gen, Conditions: conds}}
	if a.Accepted {
		st.EvaluatedMode, st.ApprovedVia = a.Mode, a.ApprovedVia
	}
	return st.Patch()["status"].(map[string]any)
}

// orphanStatus is the status of an approval whose subject version is not in the namespace: it counts for nothing.
func (c *Controller) orphanStatus(a orphan, stamp string) map[string]any {
	msg := "the version " + a.spec.Subject.Name + " of kind " + a.spec.Subject.Kind + " does not exist in this namespace (or is another kind). If it is published later, this approval is judged again"
	conds := c.conditions(api.RegistryApprovalKind, a.obj, stamp, api.Condition{Type: "Accepted", Status: "False", Reason: registry.CodeSubjectNotFound, Message: msg})
	return api.RegistryApprovalStatus{RegistryStatusBase: api.RegistryStatusBase{ObservedGeneration: a.obj.Gen, Conditions: conds}}.Patch()["status"].(map[string]any)
}

func (c *Controller) objOf(ns, kind, name string) *obj {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stores[skey{ns, kind}].objs[name]
}

// maxStatusApprovals is the limit of status.approvals in the CRDs (maxItems). A status over a limit of its schema is refused whole by the API server, so
// the list is cut here and never sent longer.
const maxStatusApprovals = 64

// capApprovals returns the names for status.approvals and how many counting approvals were left out. The approval that decided the state stays first
// in line, then every Retired, every Deprecated, and then the newest Approved ones: a stop never falls out of the list. The names are sorted.
func capApprovals(v registry.VersionResult, aobj map[string]*obj) ([]string, int) {
	if len(v.ApprovalNames) <= maxStatusApprovals {
		return v.ApprovalNames, 0
	}
	rank := func(a registry.ApprovalResult) int {
		switch {
		case a.Decisive:
			return 0
		case a.Decision == api.StateRetired:
			return 1
		case a.Decision == api.StateDeprecated:
			return 2
		}
		return 3
	}
	var counting []registry.ApprovalResult
	for _, a := range v.Approvals {
		if a.Accepted {
			counting = append(counting, a)
		}
	}
	created := func(name string) (t time.Time) {
		if o := aobj[name]; o != nil {
			t = o.Created
		}
		return
	}
	sort.SliceStable(counting, func(i, j int) bool {
		a, b := counting[i], counting[j]
		if ra, rb := rank(a), rank(b); ra != rb {
			return ra < rb
		}
		if ca, cb := created(a.Name), created(b.Name); !ca.Equal(cb) {
			return ca.After(cb)
		}
		return a.Name < b.Name
	})
	if len(counting) > maxStatusApprovals {
		counting = counting[:maxStatusApprovals]
	}
	out := make([]string, 0, len(counting))
	for _, a := range counting {
		out = append(out, a.Name)
	}
	sort.Strings(out)
	return out, len(v.ApprovalNames) - len(out)
}

// limitText cuts s to n characters (the schema counts characters), so a long sentence never makes the status invalid.
func limitText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-3]) + "..."
}
