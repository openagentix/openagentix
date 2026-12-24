// Package access turns AgentAccess resources into the access list of the A2A gate (ADR 0016): it checks each rule against the
// policy and against the other rules, and writes the accepted ones, one entry per (rule, agent), into the ConfigMap the gate
// mounts. Evaluate is a pure function of the objects and the policy, so the list is the same for any order of input and any
// number of controller replicas that read the same objects. The package knows no upstream product.
package access

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
)

// Rule is one AgentAccess as the evaluation needs it.
type Rule struct {
	Name       string
	Namespace  string // "" means the agents namespace
	Generation int64
	Created    string // RFC 3339, from metadata.creationTimestamp
	Spec       api.AccessSpec
	Deleting   bool
}

// Verdict is the outcome for one rule.
type Verdict struct {
	Accepted   bool
	Reason     string // a reason of the Accepted condition (api.AccessReasonsFor)
	Message    string
	Violations []string
	Caller     string   // "serviceaccount:<ns>/<name>"; "" when the spec has no usable caller
	Agents     []string // "<namespace>/<name>" as published; empty unless accepted
	Methods    []string // as published; empty unless accepted
	Entries    map[string]string
}

// Result is the whole evaluation.
type Result struct {
	// Verdicts by rule name. A rule being deleted has none.
	Verdicts map[string]*Verdict
	// Entries is the access list: key "<rule>.<agent>", value "caller=<ns>/<sa> user=<kind>:<value> methods=<A,B>".
	Entries map[string]string
}

// MaxValueBytes is the longest value of one entry; the gate and the admission policy refuse a longer one.
const MaxValueBytes = 512

var (
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	saName   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
)

type ident struct{ ns, name string }

func (i ident) String() string { return i.ns + "/" + i.name }

type space struct{ kind, val string }

func overlap(a, b space) bool {
	switch {
	case a.kind != "prefix" && b.kind != "prefix":
		return a.val == b.val
	case a.kind == "prefix" && b.kind == "prefix":
		return strings.HasPrefix(a.val, b.val) || strings.HasPrefix(b.val, a.val)
	case a.kind == "prefix":
		return strings.HasPrefix(b.val, a.val)
	default:
		return strings.HasPrefix(a.val, b.val)
	}
}

// held is a user id rule that an identity holds, and by which rule ("" for a chart caller).
type held struct {
	owner string
	sp    space
	by    string
}

// Evaluate checks the rules in the order of their age (creation time, then name): an older rule always keeps its place, so a new
// object can never take over an existing grant, and the result does not depend on the order of the input.
func Evaluate(rules []Rule, p *catalog.PolicyAccess, agentsNS string) Result {
	res := Result{Verdicts: map[string]*Verdict{}, Entries: map[string]string{}}
	order := make([]Rule, 0, len(rules))
	for _, r := range rules {
		if !r.Deleting {
			order = append(order, r)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		if order[i].Created != order[j].Created {
			return order[i].Created < order[j].Created
		}
		return order[i].Name < order[j].Name
	})
	shadow := map[string]bool{}
	for _, s := range p.Reserved.ServiceAccounts {
		shadow[s] = true
	}
	var spaces []held // chart callers first, then accepted rules
	for _, u := range p.Reserved.UserIDs {
		k, v := catalog.UserIDKind(api.AccessUserID{Exact: u.Exact, Prefix: u.Prefix, Fixed: u.Fixed})
		spaces = append(spaces, held{owner: u.Owner, sp: space{k, v}})
	}
	pairs := map[string]string{} // identity + agent -> rule that holds it
	accepted, bytes := 0, 0
	for _, r := range order {
		v := &Verdict{Reason: "PolicyViolation"}
		res.Verdicts[r.Name] = v
		id, sp, agents, methods := check(r, p, agentsNS, v)
		if id.ns != "" {
			v.Caller = api.AccessIdentityPrefix + id.String()
		}
		if len(v.Violations) > 0 {
			v.Message = "the rule is refused by the policy"
			continue
		}
		if n := len(fmt.Sprintf("caller=%s user=%s:%s methods=%s", id.String(), sp.kind, sp.val, strings.Join(methods, ","))); n > MaxValueBytes {
			v.Violations = append(v.Violations, fmt.Sprintf("the caller, the user id rule and the methods together are %d bytes; one entry of the access list holds at most %d", n, MaxValueBytes))
			v.Message = "the rule is refused by the policy"
			continue
		}
		// a second rule for the same identity and agent: the older rule keeps it
		var clash string
		for _, a := range agents {
			if other, ok := pairs[id.String()+"\x00"+a]; ok {
				clash = other
				break
			}
		}
		if clash != "" {
			v.Reason, v.Message = "Conflict", fmt.Sprintf("the AgentAccess %q already holds this caller for one of these agents", clash)
			continue
		}
		// a user id space of another identity may not overlap: one could read the other's sessions
		for _, h := range spaces {
			if h.owner != id.String() && overlap(h.sp, sp) {
				by := "a chart caller"
				if h.by != "" {
					by = fmt.Sprintf("the AgentAccess %q", h.by)
				}
				v.Reason, v.Message = "Conflict", fmt.Sprintf("its user id rule overlaps the one of %s that belongs to another caller", by)
				break
			}
		}
		if v.Reason == "Conflict" {
			continue
		}
		ents := map[string]string{}
		size := 0
		val := fmt.Sprintf("caller=%s user=%s:%s methods=%s", id.String(), sp.kind, sp.val, strings.Join(methods, ","))
		for _, a := range agents {
			k := r.Name + "." + a
			ents[k] = val
			size += len(k) + len(val)
		}
		if accepted >= p.MaxGrants || len(res.Entries)+len(ents) > api.MaxAccessEntries || bytes+size > api.MaxAccessBytes {
			v.Reason = "LimitReached"
			v.Message = fmt.Sprintf("accepting it would pass the policy's maxGrants (%d) or the size of the access list (%d entries, %d KiB); older rules keep their place", p.MaxGrants, api.MaxAccessEntries, api.MaxAccessBytes>>10)
			continue
		}
		accepted++
		bytes += size
		v.Accepted, v.Reason, v.Message = true, "Accepted", "the rule passes the policy and conflicts with no other rule"
		if shadow[id.String()] && p.Grantee(id.ns, id.name) == nil {
			v.Reason, v.Message = "ShadowedByChart", "a chart caller rule names this ServiceAccount: the gate uses the chart rule while it exists, and this rule when it is removed"
		}
		v.Methods, v.Entries = methods, ents
		for _, a := range agents {
			v.Agents = append(v.Agents, agentsNS+"/"+a)
			pairs[id.String()+"\x00"+a] = r.Name
		}
		for k, e := range ents {
			res.Entries[k] = e
		}
		spaces = append(spaces, held{owner: id.String(), sp: sp, by: r.Name})
	}
	return res
}

// check applies the policy to one rule and returns what it needs. Every refusal is a sentence in v.Violations.
func check(r Rule, p *catalog.PolicyAccess, agentsNS string, v *Verdict) (id ident, sp space, agents, methods []string) {
	add := func(f string, a ...any) { v.Violations = append(v.Violations, fmt.Sprintf(f, a...)) }
	if r.Namespace != "" && r.Namespace != agentsNS {
		add("an AgentAccess is only served in the agents namespace %q; this one is in %q and would do nothing", agentsNS, r.Namespace)
	}
	if !dnsLabel.MatchString(r.Name) {
		add("metadata.name must be a DNS label (lower case letters, digits and '-', at most 63, no dots): it is the first part of the key in the access list")
	}
	var grantee *catalog.AccessGrantee
	if sa := r.Spec.Caller.ServiceAccount; sa == nil {
		add("caller.serviceAccount is required: it is the only identity source in this release")
	} else {
		id = ident{sa.Namespace, sa.Name}
		switch {
		case !dnsLabel.MatchString(sa.Namespace):
			add("the ServiceAccount namespace %q is not a namespace name", sa.Namespace)
		case !saName.MatchString(sa.Name):
			add("the ServiceAccount name %q is not a valid name (lower case letters, digits, '-' and '.')", sa.Name)
		default:
			grantee = p.Grantee(sa.Namespace, sa.Name)
			if grantee == nil && !slices.Contains(p.CallerNamespaces, sa.Namespace) {
				add("the caller's namespace %q is not in the policy's access.callerNamespaces", sa.Namespace)
			}
		}
	}
	// agents
	n := len(r.Spec.Agents)
	if n < 1 || n > api.MaxAccessAgents {
		add("agents must list 1 to %d agents, it lists %d", api.MaxAccessAgents, n)
	}
	seen := map[string]bool{}
	for _, a := range r.Spec.Agents {
		switch {
		case !dnsLabel.MatchString(a.Name):
			add("agent name %q must be a DNS label (lower case letters, digits and '-', at most 63, no dots)", clipName(a.Name))
		case seen[a.Name]:
			add("agent %q is listed twice", a.Name)
		default:
			agents = append(agents, a.Name)
		}
		seen[a.Name] = true
	}
	slices.Sort(agents)
	// user id rule
	kind, val := catalog.UserIDKind(r.Spec.UserID)
	switch {
	case kind == "":
		add("userId needs exactly one of exact, prefix and fixed")
	case !catalog.AccessUserIDRE.MatchString(val):
		add("the userId value must be 1 to 128 characters of a-z 0-9 . _ : @ + -")
	case kind == "prefix" && !strings.HasSuffix(val, ":"):
		add("a userId prefix must end with ':'")
	default:
		sp = space{kind, val}
		if want := catalog.AccessUserIDPrefix(id.ns, id.name); grantee == nil && id.ns != "" && (!strings.HasPrefix(val, want) || (kind != "prefix" && len(val) == len(want))) {
			add("a userId of a rule must start with %q (access:<namespace>:<serviceaccount>:), so that the ids of two callers cannot meet; for an exact or fixed value something must follow it", want)
		}
		if grantee != nil {
			if gk, gv := catalog.UserIDKind(grantee.UserID); gk != kind || gv != val {
				add("a rule for the chart caller %q must use its own user id rule (prefix %q)", grantee.Name, gv)
			}
		}
	}
	// methods
	m := r.Spec.Methods
	if len(m) < 1 || len(m) > api.MaxAccessMethods {
		add("methods must list 1 to %d methods, it lists %d", api.MaxAccessMethods, len(m))
	}
	seenM := map[string]bool{}
	for _, x := range m {
		allowed := slices.Contains(p.AllowedMethods, x) && slices.Contains(api.AccessMethods, x)
		if grantee != nil {
			allowed = slices.Contains(grantee.Methods, x)
		}
		switch {
		case seenM[x]:
			add("method %q is listed twice", clipName(x))
		case !allowed && grantee != nil:
			add("method %q is not one the chart caller %q may use", clipName(x), grantee.Name)
		case !allowed:
			add("method %q is not in the policy's access.allowedMethods", clipName(x))
		default:
			methods = append(methods, x)
		}
		seenM[x] = true
	}
	slices.Sort(methods)
	return id, sp, agents, methods
}

func clipName(s string) string {
	if len(s) > 40 {
		return s[:40] + "..."
	}
	return s
}

// Hash is the fingerprint of an access list: the SHA-256 of its entries in key order. Not a secret.
func Hash(entries map[string]string) string {
	keys := make([]string, 0, len(entries))
	for k := range entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k + "\x00" + entries[k] + "\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}
