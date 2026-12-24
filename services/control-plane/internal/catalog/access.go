package catalog

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// PolicyAccess is the policy of AgentAccess (ADR 0016). The block is present only when the chart switch
// controlPlane.agentAccess.enabled is true: an absent block means the feature is off and nothing is read, written or published.
type PolicyAccess struct {
	// CallerNamespaces are the namespaces whose ServiceAccounts a rule may name. Empty: every rule is refused (deny by default).
	CallerNamespaces []string `json:"callerNamespaces"`
	// AllowedMethods are the methods a rule may list. A subset of api.AccessMethods.
	AllowedMethods []string `json:"allowedMethods"`
	// MaxGrants is the most accepted rules in the namespace; the oldest keep their place.
	MaxGrants int `json:"maxGrants"`
	// GateNamespace is where the A2A gate and its access list ConfigMap are. Derived by the chart.
	GateNamespace string `json:"gateNamespace"`
	// Grantees are chart callers that also take rules for agents their own chart rule does not name (the console's Playground).
	// A rule for one repeats its user id rule and stays within its methods. Derived by the chart.
	Grantees []AccessGrantee `json:"grantees"`
	// Reserved are the chart's own callers: their ServiceAccounts (a rule for one is ShadowedByChart) and their user id spaces
	// (a rule of another caller may not overlap them). Derived by the chart.
	Reserved AccessReserved `json:"reserved"`
}

// AccessGrantee is a chart caller that takes grants.
type AccessGrantee struct {
	Name           string                `json:"name"`
	ServiceAccount api.ServiceAccountRef `json:"serviceAccount"`
	UserID         api.AccessUserID      `json:"userId"`
	Methods        []string              `json:"methods"`
}

// AccessReserved lists what the chart's own callers hold.
type AccessReserved struct {
	// ServiceAccounts are "<namespace>/<name>" of the chart's callers that have a ServiceAccount.
	ServiceAccounts []string `json:"serviceAccounts"`
	// UserIDs are the user id rules of every chart caller, with the owner's identity: "<namespace>/<name>" of its ServiceAccount, or
	// "key:<caller>" for a caller with a static key.
	UserIDs []AccessReservedUserID `json:"userIds"`
}

// AccessReservedUserID is one reserved user id rule: exactly one of Exact, Prefix and Fixed.
type AccessReservedUserID struct {
	Owner  string `json:"owner"`
	Exact  string `json:"exact,omitempty"`
	Prefix string `json:"prefix,omitempty"`
	Fixed  string `json:"fixed,omitempty"`
}

var (
	nsNameRE  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?/[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
	ownerRE   = regexp.MustCompile(`^(key:[A-Za-z0-9][A-Za-z0-9._-]{0,62}|[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?/[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?)$`)
	nsLabelRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	// AccessUserIDRE is the character set of a user id in a rule: lower case only, so two values that differ only in case cannot exist.
	AccessUserIDRE = regexp.MustCompile(`^[a-z0-9._:@+-]{1,128}$`)
)

// Grantee returns the grantee that owns the ServiceAccount, or nil.
func (a *PolicyAccess) Grantee(ns, name string) *AccessGrantee {
	for i := range a.Grantees {
		if a.Grantees[i].ServiceAccount.Namespace == ns && a.Grantees[i].ServiceAccount.Name == name {
			return &a.Grantees[i]
		}
	}
	return nil
}

// UserIDKind is the kind and value of a rule: "" when not exactly one member is set.
func UserIDKind(u api.AccessUserID) (kind, val string) {
	n := 0
	for _, x := range []struct{ k, v string }{{"exact", u.Exact}, {"prefix", u.Prefix}, {"fixed", u.Fixed}} {
		if x.v != "" {
			n++
			kind, val = x.k, x.v
		}
	}
	if n != 1 {
		return "", ""
	}
	return kind, val
}

func (a *PolicyAccess) validate() []error {
	var errs []error
	seen := map[string]bool{}
	for _, n := range a.CallerNamespaces {
		switch {
		case !nsLabelRE.MatchString(n):
			errs = append(errs, fmt.Errorf("access.callerNamespaces entry %q is not a namespace name", n))
		case n == "kube-system":
			errs = append(errs, errors.New("access.callerNamespaces may never list kube-system"))
		case seen[n]:
			errs = append(errs, fmt.Errorf("access.callerNamespaces lists %q twice", n))
		}
		seen[n] = true
	}
	if len(a.AllowedMethods) == 0 {
		errs = append(errs, errors.New("access.allowedMethods must list at least one method"))
	}
	seenM := map[string]bool{}
	for _, m := range a.AllowedMethods {
		if !slices.Contains(api.AccessMethods, m) {
			errs = append(errs, fmt.Errorf("access.allowedMethods entry %q is not a method a rule may list (allowed to list: %s)", m, strings.Join(api.AccessMethods, ", ")))
		}
		if seenM[m] {
			errs = append(errs, fmt.Errorf("access.allowedMethods lists %q twice", m))
		}
		seenM[m] = true
	}
	if a.MaxGrants < 1 || a.MaxGrants*api.MaxAccessAgents > api.MaxAccessEntries {
		errs = append(errs, fmt.Errorf("access.maxGrants must be 1 to %d (maxGrants times %d agents per rule may not pass the %d entries of the access list)", api.MaxAccessEntries/api.MaxAccessAgents, api.MaxAccessAgents, api.MaxAccessEntries))
	}
	if !nsLabelRE.MatchString(a.GateNamespace) {
		errs = append(errs, errors.New("access.gateNamespace must be a namespace name"))
	}
	for _, g := range a.Grantees {
		k, v := UserIDKind(g.UserID)
		switch {
		case !nsLabelRE.MatchString(g.ServiceAccount.Namespace) || g.ServiceAccount.Name == "":
			errs = append(errs, fmt.Errorf("access.grantees entry %q needs a serviceAccount", g.Name))
		case k != "prefix" || !strings.HasSuffix(v, ":") || !AccessUserIDRE.MatchString(v):
			errs = append(errs, fmt.Errorf("access.grantees entry %q: a grantee's userId must be a prefix that ends with ':'", g.Name))
		case len(g.Methods) == 0:
			errs = append(errs, fmt.Errorf("access.grantees entry %q needs methods", g.Name))
		}
		for _, m := range g.Methods {
			if !slices.Contains(api.AccessMethods, m) {
				errs = append(errs, fmt.Errorf("access.grantees entry %q: method %q is not one a rule may list", g.Name, m))
			}
		}
	}
	for _, s := range a.Reserved.ServiceAccounts {
		if !nsNameRE.MatchString(s) {
			errs = append(errs, fmt.Errorf("access.reserved.serviceAccounts entry %q must be namespace/name", s))
		}
	}
	for _, u := range a.Reserved.UserIDs {
		if k, _ := UserIDKind(api.AccessUserID{Exact: u.Exact, Prefix: u.Prefix, Fixed: u.Fixed}); k == "" || !ownerRE.MatchString(u.Owner) {
			errs = append(errs, errors.New("access.reserved.userIds entries need an owner (namespace/name or key:<caller>) and exactly one of exact, prefix, fixed"))
		}
	}
	return errs
}

// AccessUserIDPrefix is what every user id of a rule starts with (a chart caller that takes rules keeps its own user id rule).
// It names the caller, so the user ids of two callers cannot meet, and no id of the chart or of the runtime can be taken. The gate
// checks the same.
func AccessUserIDPrefix(ns, sa string) string { return "access:" + ns + ":" + sa + ":" }
