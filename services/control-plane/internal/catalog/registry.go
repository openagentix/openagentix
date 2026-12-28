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
	modeOK := func(m string) bool { return m == api.ModeSelf || m == api.ModeTwoPerson }
	if !modeOK(r.Approval.DefaultMode) {
		errs = append(errs, fmt.Errorf("registry.approval.defaultMode %q must be self or two-person (the mode policy follows in release 0.5)", r.Approval.DefaultMode))
	}
	for n, e := range r.Approval.Namespaces {
		if !nsLabelRE.MatchString(n) {
			errs = append(errs, fmt.Errorf("registry.approval.namespaces key %q is not a namespace name", n))
		}
		if !modeOK(e.Mode) {
			errs = append(errs, fmt.Errorf("registry.approval.namespaces.%s.mode %q must be self or two-person", n, e.Mode))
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
	// The deny list. An entry that has no normal form can never match anything, so it blocks nothing: refuse the whole policy, naming
	// the list and the entry. The origin rules are the decision logic's own (registry.InvalidDenyEntries), so the two cannot differ.
	for _, p := range registry.InvalidDenyEntries(r.RegistryPolicy()) {
		errs = append(errs, fmt.Errorf("registry.blocked.origins entry %q is refused: %s", p.Entry, p.Reason))
	}
	// The logic reads a URL down to its origin, so an entry with a path would block the whole origin without saying so. An entry is an origin, not a URL.
	for _, o := range r.Blocked.Origins {
		if _, rest, ok := strings.Cut(strings.TrimSpace(o), "://"); ok && strings.ContainsAny(rest, "/?#@") {
			errs = append(errs, fmt.Errorf("registry.blocked.origins entry %q is refused: write the origin only (scheme://host[:port]), with no path, query, fragment or user name", o))
		}
	}
	for _, d := range r.Blocked.Digests {
		if !denyDigestRE.MatchString(d) {
			errs = append(errs, fmt.Errorf("registry.blocked.digests entry %q is refused: it is not an image digest in normal form (sha256: and 64 lower case hex characters), so it could never match", strings.TrimSpace(d)))
		}
	}
	return errs
}
