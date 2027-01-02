package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// PolicyRegistry is the policy of the governed registry (ADR 0033 and its Amendment 4). The block is present only when the chart switch
// controlPlane.registry.enabled is true: an absent block means the registry is off and the controller starts no registry watch.
// The chart renders it; the controller is the authority and refuses to start on a block it cannot use (an invalid deny list entry
// blocks nothing, so it is a hard refusal of the whole policy, never a warning).
type PolicyRegistry struct {
	// PlatformNamespace is the controller's own namespace, where the platform's items live (ADR 0033 Amendment 2, point 1).
	PlatformNamespace string `json:"platformNamespace"`
	// Namespaces are the namespaces whose registry objects the controller serves. It lists the platform namespace too.
	Namespaces []string               `json:"namespaces"`
	Approval   PolicyRegistryApproval `json:"approval"`
	// PlatformApproverIdentities may write approver.platform in the platform namespace. BreakGlassIdentities may delete registry objects.
	// GitOpsIdentities are the appliers a two-person namespace accepts as both sides of a version.
	PlatformApproverIdentities []string `json:"platformApproverIdentities"`
	BreakGlassIdentities       []string `json:"breakGlassIdentities"`
	GitOpsIdentities           []string `json:"gitOpsIdentities"`
	// Blocked is the platform deny list: an image digest or a remote origin stops a version under any version string and item name.
	Blocked PolicyRegistryBlocked `json:"blocked"`
	// AllowedRemoteOrigins is the origin allow-list for remote servers (ADR 0033 Amendment 6, point 3): origins in the normal form of the deny list. A remote
	// server version counts only when its origin is listed, and is https unless its host is inside the cluster (.svc or .svc.cluster.local). Empty: none counts.
	AllowedRemoteOrigins []string `json:"allowedRemoteOrigins"`
	// Quota is the number of objects of each kind the chart lets one served namespace hold (a ResourceQuota). The controller reads no more than this
	// (plus a margin) in one list, so a namespace that has no more than the quota can always be listed. 0 means the default of the ADR (section 7).
	Quota PolicyRegistryQuota `json:"quota"`
	// Gateways are the caps of the tool gateways the controller renders (ADR 0033 Amendment 7, point 4). 0 means the default of the ADR (section 7).
	Gateways PolicyRegistryGateways `json:"gateways"`
	// AgentStatusRate is the most status patches of AgentDefinitions in one second when a registry event starts the pass (ADR 0033 Amendment 10, point 9).
	// 0 means the default of 20.
	AgentStatusRate int `json:"agentStatusRate"`
}

// DefaultAgentStatusRate is the default of AgentStatusRate.
const DefaultAgentStatusRate = 20

// StatusRate is the most agent status patches a second (the default when 0).
func (r *PolicyRegistry) StatusRate() int {
	if r.AgentStatusRate > 0 {
		return r.AgentStatusRate
	}
	return DefaultAgentStatusRate
}

// PolicyRegistryGateways are the caps on the tool gateways (one pod each): per served namespace, and in the cluster.
type PolicyRegistryGateways struct {
	MaxPerNamespace int `json:"maxPerNamespace"`
	Max             int `json:"max"`
}

// The defaults of ADR 0033 section 7.
const (
	DefaultMaxGatewaysPerNamespace = 20
	DefaultMaxGateways             = 200
)

// PerNamespace is the most gateways of one served namespace (the default when 0).
func (g PolicyRegistryGateways) PerNamespace() int {
	if g.MaxPerNamespace > 0 {
		return g.MaxPerNamespace
	}
	return DefaultMaxGatewaysPerNamespace
}

// Total is the most gateways in the cluster (the default when 0).
func (g PolicyRegistryGateways) Total() int {
	if g.Max > 0 {
		return g.Max
	}
	return DefaultMaxGateways
}

// PolicyRegistryQuota holds the object counts, per kind, of one served namespace.
type PolicyRegistryQuota struct {
	ToolServers         int `json:"toolServers"`
	ToolServerVersions  int `json:"toolServerVersions"`
	ToolProfiles        int `json:"toolProfiles"`
	ToolProfileVersions int `json:"toolProfileVersions"`
	RegistryApprovals   int `json:"registryApprovals"`
}

// The defaults are the design targets of ADR 0033 section 7 (per cluster; the quota applies per served namespace, so one namespace may hold all of them).
const (
	DefaultQuotaToolServers         = 1000
	DefaultQuotaToolServerVersions  = 10000
	DefaultQuotaToolProfiles        = 2000
	DefaultQuotaToolProfileVersions = 10000
	DefaultQuotaRegistryApprovals   = 50000
)

// MaxObjects is the most objects of a kind one namespace may hold: the quota, or the default when it is 0. kind is the Kubernetes kind name.
func (q PolicyRegistryQuota) MaxObjects(kind string) int {
	pick := func(v, d int) int {
		if v > 0 {
			return v
		}
		return d
	}
	switch kind {
	case api.ToolServerKind:
		return pick(q.ToolServers, DefaultQuotaToolServers)
	case api.ToolServerVersionKind:
		return pick(q.ToolServerVersions, DefaultQuotaToolServerVersions)
	case api.ToolProfileKind:
		return pick(q.ToolProfiles, DefaultQuotaToolProfiles)
	case api.ToolProfileVersionKind:
		return pick(q.ToolProfileVersions, DefaultQuotaToolProfileVersions)
	}
	return pick(q.RegistryApprovals, DefaultQuotaRegistryApprovals)
}

// PolicyRegistryApproval is the approval mode: a default and one entry per namespace.
type PolicyRegistryApproval struct {
	DefaultMode string                             `json:"defaultMode"`
	Namespaces  map[string]PolicyRegistryNamespace `json:"namespaces"`
}

// PolicyRegistryNamespace is the entry of one namespace. StrictFrom is the optional date of ADR 0033 Amendment 3, point 6 ("2027-01-15" or an
// RFC 3339 time): an approval created before it, on a version created before it, is judged under self.
type PolicyRegistryNamespace struct {
	Mode            string `json:"mode"`
	ApproverContact string `json:"approverContact,omitempty"`
	StrictFrom      string `json:"strictFrom,omitempty"`
}

// PolicyRegistryBlocked is the deny list.
type PolicyRegistryBlocked struct {
	Digests []string `json:"digests"`
	Origins []string `json:"origins"`
}

var (
	denyDigestRE   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	registryUserRE = regexp.MustCompile(`^[^\s"'\\]{1,256}$`)
)

// StrictFromTime returns the date of the entry. ok is false when there is none.
func (n PolicyRegistryNamespace) StrictFromTime() (time.Time, bool) {
	if n.StrictFrom == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{"2006-01-02", time.RFC3339} {
		if t, err := time.Parse(layout, n.StrictFrom); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// RegistryPolicy is the identity lists and the deny list in the form the decision logic reads.
func (r *PolicyRegistry) RegistryPolicy() registry.Policy {
	return registry.Policy{
		PlatformApprovers: slices.Clone(r.PlatformApproverIdentities),
		BreakGlass:        slices.Clone(r.BreakGlassIdentities),
		GitOps:            slices.Clone(r.GitOpsIdentities),
		DenyDigests:       slices.Clone(r.Blocked.Digests),
		DenyOrigins:       slices.Clone(r.Blocked.Origins),
		AllowOrigins:      slices.Clone(r.AllowedRemoteOrigins),
	}
}

// NamespaceFor is what the policy says about one namespace: its mode (the default when it has no entry), its date and its contact.
func (r *PolicyRegistry) NamespaceFor(name string) registry.Namespace {
	ns := registry.Namespace{Name: name, Mode: r.Approval.DefaultMode}
	if e, ok := r.Approval.Namespaces[name]; ok {
		ns.Mode, ns.ApproverContact = e.Mode, e.ApproverContact
		if t, ok := e.StrictFromTime(); ok {
			ns.StrictFrom = t
		}
	}
	return ns
}

// Check reports every reason the policy cannot be used, or nil.
// originListKey is the policy key of a list the logic names in its problems.
func originListKey(list string) string {
	if list == "allowOrigins" {
		return "registry.allowedRemoteOrigins"
	}
	return "registry.blocked.origins"
}

func (r *PolicyRegistry) Check() error { return errors.Join(r.validate()...) }

func (r *PolicyRegistry) validate() []error {
	var errs []error
	if !nsLabelRE.MatchString(r.PlatformNamespace) {
		errs = append(errs, fmt.Errorf("registry.platformNamespace %q must be a namespace name", r.PlatformNamespace))
	}
	seen := map[string]bool{}
	for _, n := range r.Namespaces {
		switch {
		case !nsLabelRE.MatchString(n):
			errs = append(errs, fmt.Errorf("registry.namespaces entry %q is not a namespace name", n))
		case seen[n]:
			errs = append(errs, fmt.Errorf("registry.namespaces lists %q twice", n))
		}
		seen[n] = true
	}
	if r.PlatformNamespace != "" && !seen[r.PlatformNamespace] {
		errs = append(errs, fmt.Errorf("registry.platformNamespace %q must be one of registry.namespaces: the controller reads it before it judges any other namespace", r.PlatformNamespace))
	}
	if len(r.Namespaces) > 50 {
		errs = append(errs, fmt.Errorf("registry.namespaces lists %d namespaces; slice 1 serves at most 50", len(r.Namespaces)))
	}
	// Only the two modes of release 0.4 are accepted, and an empty value is not one of them: it is never read as the default.
	modeErr := func(where, m string) error {
		switch m {
		case api.ModeSelf, api.ModeTwoPerson:
			return nil
		case "policy":
			return fmt.Errorf("%s %q is refused: the mode policy follows in release 0.5 and is refused until then; use self or two-person", where, m)
		}
		return fmt.Errorf("%s %q must be self or two-person", where, m)
	}
	if err := modeErr("registry.approval.defaultMode", r.Approval.DefaultMode); err != nil {
		errs = append(errs, err)
	}
	for n, e := range r.Approval.Namespaces {
		if !nsLabelRE.MatchString(n) {
			errs = append(errs, fmt.Errorf("registry.approval.namespaces key %q is not a namespace name", n))
		}
		if err := modeErr("registry.approval.namespaces."+n+".mode", e.Mode); err != nil {
			errs = append(errs, err)
		}
		if e.StrictFrom != "" {
			if _, ok := e.StrictFromTime(); !ok {
				errs = append(errs, fmt.Errorf("registry.approval.namespaces.%s.strictFrom %q must be a date (2027-01-15) or an RFC 3339 time", n, e.StrictFrom))
			}
		}
	}
	for _, l := range []struct {
		name string
		list []string
	}{{"platformApproverIdentities", r.PlatformApproverIdentities}, {"breakGlassIdentities", r.BreakGlassIdentities}, {"gitOpsIdentities", r.GitOpsIdentities}} {
		dup := map[string]bool{}
		for _, id := range l.list {
			switch {
			case !registryUserRE.MatchString(id):
				errs = append(errs, fmt.Errorf("registry.%s entry %q must be a user name of at most 256 characters with no space, quote or backslash", l.name, id))
			case dup[id]:
				errs = append(errs, fmt.Errorf("registry.%s lists %q twice", l.name, id))
			}
			dup[id] = true
		}
	}
	// A listed GitOps applier may publish and approve alone in mode two-person (ADR 0033 Amendment 5). A ServiceAccount of a served namespace is
	// refused: whoever can run a pod as it there, or make a token for it, could then do both, and in a team namespace that is often the whole team.
	served := map[string]bool{}
	for _, n := range r.Namespaces {
		served[n] = true
	}
	for _, id := range r.GitOpsIdentities {
		if p := strings.Split(id, ":"); len(p) == 4 && p[0] == "system" && p[1] == "serviceaccount" && served[p[2]] {
			errs = append(errs, fmt.Errorf("registry.gitOpsIdentities entry %q is a ServiceAccount of the served namespace %s: list an applier that lives outside the served namespaces", id, p[2]))
		}
	}
	// The deny list. An entry that has no normal form can never match anything, so it blocks nothing: refuse the whole policy, naming
	// the list and the entry. The origin rules are the decision logic's own (registry.InvalidDenyEntries), so the two cannot differ.
	for _, q := range []struct {
		name string
		v    int
	}{{"toolServers", r.Quota.ToolServers}, {"toolServerVersions", r.Quota.ToolServerVersions}, {"toolProfiles", r.Quota.ToolProfiles}, {"toolProfileVersions", r.Quota.ToolProfileVersions}, {"registryApprovals", r.Quota.RegistryApprovals}} {
		if q.v < 0 || q.v > 1000000 {
			errs = append(errs, fmt.Errorf("registry.quota.%s %d must be between 0 (the default) and 1000000", q.name, q.v))
		}
	}
	if r.AgentStatusRate < 0 || r.AgentStatusRate > 1000 {
		errs = append(errs, fmt.Errorf("registry.agentStatusRate %d must be between 0 (the default) and 1000", r.AgentStatusRate))
	}
	if g := r.Gateways; g.MaxPerNamespace < 0 || g.MaxPerNamespace > 100000 || g.Max < 0 || g.Max > 100000 {
		errs = append(errs, fmt.Errorf("registry.gateways.maxPerNamespace %d and registry.gateways.max %d must be between 0 (the default) and 100000", g.MaxPerNamespace, g.Max))
	} else if g.PerNamespace() > g.Total() {
		errs = append(errs, fmt.Errorf("registry.gateways.maxPerNamespace %d is more than registry.gateways.max %d", g.PerNamespace(), g.Total()))
	}
	for _, p := range registry.InvalidDenyEntries(r.RegistryPolicy()) {
		errs = append(errs, fmt.Errorf("%s entry %q is refused: %s", originListKey(p.List), p.Entry, p.Reason))
	}
	for _, l := range []struct {
		key  string
		list []string
	}{{"registry.blocked.origins", r.Blocked.Origins}, {"registry.allowedRemoteOrigins", r.AllowedRemoteOrigins}} {
		for _, o := range l.list {
			if scheme, _, ok := strings.Cut(strings.TrimSpace(o), "://"); ok && scheme != "http" && scheme != "https" {
				errs = append(errs, fmt.Errorf("%s entry %q is refused: only http and https origins can match a source, so an entry with the scheme %q would match nothing", l.key, o, scheme))
				continue
			}
			if _, rest, ok := strings.Cut(strings.TrimSpace(o), "://"); ok && strings.ContainsAny(rest, "/?#@") {
				errs = append(errs, fmt.Errorf("%s entry %q is refused: write the origin only (scheme://host[:port]), with no path, query, fragment or user name", l.key, o))
			}
		}
	}
	for _, d := range r.Blocked.Digests {
		if !denyDigestRE.MatchString(d) {
			errs = append(errs, fmt.Errorf("registry.blocked.digests entry %q is refused: it is not an image digest in normal form (sha256: and 64 lower case hex characters), so it could never match", strings.TrimSpace(d)))
		}
	}
	return errs
}
