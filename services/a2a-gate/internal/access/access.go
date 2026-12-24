// Package access holds the caller rules that come from AgentAccess resources (ADR 0016), as the A2A gate sees them: a
// directory that the control plane writes, one file per grant, which the gate reads strictly, checks again and swaps in
// atomically. The gate never talks to the API server for it. Chart rules (package rules) keep their own file and win.
//
// One file per (AgentAccess, agent) pair. The file name is "<access name>.<agent name>" (two DNS labels). The content is
// one line of exactly three fields in a fixed order, separated by single spaces:
//
//	caller=<namespace>/<serviceaccount> user=<exact|prefix|fixed>:<value> methods=<Method>[,<Method>...]
//
// No URL, host, header, key or free text can be written in it.
package access

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/openagentix/openagentix/services/a2a-gate/internal/rules"
)

// Limits of one access list. The control plane stays below them, and the admission policy of the list uses the same.
const (
	MaxEntries    = 500
	MaxBytes      = 512 << 10
	MaxValueBytes = 512
	MaxMethods    = 8
	MaxUserBytes  = 128
)

// KnownMethods are the A2A methods a grant may list. ListTasks and the push notification configuration methods are not
// among them (ADR 0016): the first can show the tasks of other users, the others make the runtime call a URL the caller chooses.
var KnownMethods = []string{"SendMessage", "SendStreamingMessage", "GetTask", "CancelTask", "SubscribeToTask"}

var (
	dnsLabel   = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	dnsSubdom  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
	userValRE  = regexp.MustCompile(`^[a-z0-9._:@+-]{1,128}$`)
	userKinds  = []string{"exact", "prefix", "fixed"}
	errRefused = errors.New("access list refused")
)

// UserIDPrefix is what every user id of a grant starts with: it names the caller, so the user ids of two callers can never
// meet, and no id of the chart, of a runtime default or of a person who calls the runtime directly can be taken. A chart caller
// that takes grants (a grantee) keeps its own user id rule instead.
func UserIDPrefix(ns, sa string) string { return "access:" + ns + ":" + sa + ":" }

// Config says what a list may contain.
type Config struct {
	// AgentsNamespace is the one namespace whose agents a grant may name.
	AgentsNamespace string
	// CallerNamespaces are the namespaces whose ServiceAccounts a grant may name.
	CallerNamespaces []string
	// AllowedMethods are the methods the operator allows in a grant of a plain caller (controlPlane.policy.access.allowedMethods).
	// Empty means none. A grantee keeps the methods of its chart rule instead.
	AllowedMethods []string
	// Grantees are names of chart callers (with a ServiceAccount) that also take resource grants, for the agents their own
	// rule does not name. Their grants must repeat the chart rule's user id rule and stay within its methods.
	Grantees []string
	// Chart is the parsed chart rules file.
	Chart *rules.Rules
}

// Check validates the configuration: each grantee must be a plain ServiceAccount caller of the chart.
func (c Config) Check() error {
	if !dnsLabel.MatchString(c.AgentsNamespace) {
		return errors.New("the agents namespace must be a DNS label")
	}
	for _, n := range c.CallerNamespaces {
		if !dnsLabel.MatchString(n) {
			return fmt.Errorf("caller namespace %q is not a DNS label", n)
		}
	}
	for _, m := range c.AllowedMethods {
		if !slices.Contains(KnownMethods, m) {
			return fmt.Errorf("allowed method %q is not one a grant may list", m)
		}
	}
	for _, g := range c.Grantees {
		var found *rules.Caller
		if c.Chart != nil {
			found = c.Chart.ByName(g)
		}
		if found == nil || found.ServiceAccount == nil || found.Key || found.Memory || found.Event != nil {
			return fmt.Errorf("grantee %q must be a chart caller with a ServiceAccount, no key, no memory and no event block", g)
		}
	}
	return nil
}

type identity struct{ ns, name string }

func (i identity) String() string { return i.ns + "/" + i.name }

// space is a user id rule.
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

func spaceOf(u rules.UserRule) space {
	switch {
	case u.Exact != "":
		return space{"exact", u.Exact}
	case u.Prefix != "":
		return space{"prefix", u.Prefix}
	default:
		return space{"fixed", u.Fixed}
	}
}

// Snapshot is one parsed, checked list.
type Snapshot struct {
	idents map[identity]*rules.Caller
	n      int
}

// Len is the number of grants in the list (shadowed ones included).
func (s *Snapshot) Len() int {
	if s == nil {
		return 0
	}
	return s.n
}

// Identity returns the caller of a ServiceAccount that has grants, or nil. Its Agents are empty; every grant is in Grants.
// A ServiceAccount that a chart rule names is not here, unless the chart marks it as a grantee.
func (s *Snapshot) Identity(ns, name string) *rules.Caller {
	if s == nil {
		return nil
	}
	return s.idents[identity{ns, name}]
}

type entry struct {
	key, agent, accessName string
	id                     identity
	user                   space
	methods                []string
}

// Parse reads a whole list. Any fault refuses all of it; the error never quotes the content.
func Parse(files map[string]string, c Config) (*Snapshot, error) {
	if err := c.Check(); err != nil {
		return nil, err
	}
	if len(files) > MaxEntries {
		return nil, fmt.Errorf("%w: more than %d entries", errRefused, MaxEntries)
	}
	total := 0
	keys := make([]string, 0, len(files))
	for k, v := range files {
		total += len(k) + len(v)
		keys = append(keys, k)
	}
	if total > MaxBytes {
		return nil, fmt.Errorf("%w: more than %d bytes", errRefused, MaxBytes)
	}
	sort.Strings(keys)

	chartSA := map[identity]*rules.Caller{} // chart rules by ServiceAccount
	chartSpaces := map[string]space{}       // identity string -> user rule, for every chart caller
	if c.Chart != nil {
		for i := range c.Chart.Callers {
			ch := &c.Chart.Callers[i]
			id := "key:" + ch.Name
			if ch.ServiceAccount != nil {
				i := identity{ch.ServiceAccount.Namespace, ch.ServiceAccount.Name}
				chartSA[i] = ch
				id = i.String()
			}
			chartSpaces[id] = spaceOf(ch.UserID)
		}
	}
	grantee := map[identity]*rules.Caller{}
	for _, n := range c.Grantees {
		ch := c.Chart.ByName(n)
		grantee[identity{ch.ServiceAccount.Namespace, ch.ServiceAccount.Name}] = ch
	}

	var entries []entry
	seen := map[string]bool{}
	for _, k := range keys {
		e, err := parseEntry(k, files[k], c, grantee)
		if err != nil {
			return nil, fmt.Errorf("%w: entry %d: %v", errRefused, len(entries), err)
		}
		pair := e.id.String() + "\x00" + e.agent
		if seen[pair] {
			return nil, fmt.Errorf("%w: one identity has the same agent twice", errRefused)
		}
		seen[pair] = true
		if g := grantee[e.id]; g != nil {
			if want := spaceOf(g.UserID); want != e.user {
				return nil, fmt.Errorf("%w: a grant for the chart caller %q must repeat its user id rule", errRefused, g.Name)
			}
			allowed := g.Methods
			if len(allowed) == 0 {
				allowed = rules.DefaultMethods
			}
			for _, m := range e.methods {
				if !slices.Contains(allowed, m) {
					return nil, fmt.Errorf("%w: a grant for the chart caller %q is wider than its methods", errRefused, g.Name)
				}
			}
		}
		entries = append(entries, e)
	}

	// user id spaces of different identities must not overlap: one could read the other's sessions
	// (two chart callers that overlap are the operator's own configuration; they never switch off a grant)
	type held struct {
		id    string
		sp    space
		chart bool
	}
	var all []held
	for id, sp := range chartSpaces {
		all = append(all, held{id, sp, true})
	}
	uniq := map[held]bool{}
	for _, e := range entries {
		h := held{e.id.String(), e.user, false}
		if !uniq[h] {
			uniq[h] = true
			all = append(all, h)
		}
	}
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			if all[i].id != all[j].id && !(all[i].chart && all[j].chart) && overlap(all[i].sp, all[j].sp) {
				return nil, fmt.Errorf("%w: the user id rules of two callers overlap", errRefused)
			}
		}
	}

	s := &Snapshot{idents: map[identity]*rules.Caller{}, n: len(entries)}
	for _, e := range entries {
		if ch := chartSA[e.id]; ch != nil && grantee[e.id] == nil {
			continue // the chart rule names this ServiceAccount: it wins, the resource grant is ignored
		}
		id := s.idents[e.id]
		if id == nil {
			id = &rules.Caller{Name: "serviceaccount:" + e.id.String(), ServiceAccount: &rules.ServiceAccount{Namespace: e.id.ns, Name: e.id.name}, Grants: map[string]*rules.Caller{}}
			s.idents[e.id] = id
		}
		g := &rules.Caller{
			Name: id.Name, ServiceAccount: id.ServiceAccount, Agents: []string{c.AgentsNamespace + "/" + e.agent},
			UserID: userRule(e.user), Methods: e.methods, Access: c.AgentsNamespace + "/" + e.accessName,
		}
		// the same checks as a chart rule (fields, defaults and refusals): a grant has no maxInFlight (the default per-caller cap
		// applies), no taskIds, no memory and no event block, and only methods the rule model supports
		if err := g.Validate(); err != nil {
			return nil, fmt.Errorf("%w: a grant is not a valid caller rule", errRefused)
		}
		id.Grants[c.AgentsNamespace+"/"+e.agent] = g
	}
	return s, nil
}

func userRule(s space) rules.UserRule {
	switch s.kind {
	case "exact":
		return rules.UserRule{Exact: s.val}
	case "prefix":
		return rules.UserRule{Prefix: s.val}
	}
	return rules.UserRule{Fixed: s.val}
}

// parseEntry reads one file. Errors name the position or the rule, never the value.
func parseEntry(key, val string, c Config, grantee map[identity]*rules.Caller) (entry, error) {
	var e entry
	parts := strings.Split(key, ".")
	if len(parts) != 2 || !dnsLabel.MatchString(parts[0]) || !dnsLabel.MatchString(parts[1]) {
		return e, errors.New("the key is not <name>.<agent>, two lower case DNS labels")
	}
	e.accessName, e.agent, e.key = parts[0], parts[1], key
	if len(val) > MaxValueBytes {
		return e, errors.New("the value is longer than 512 bytes")
	}
	f := strings.Split(val, " ")
	if len(f) != 3 {
		return e, errors.New("the value must have exactly three fields separated by single spaces")
	}
	callerV, ok1 := strings.CutPrefix(f[0], "caller=")
	userV, ok2 := strings.CutPrefix(f[1], "user=")
	methV, ok3 := strings.CutPrefix(f[2], "methods=")
	if !ok1 || !ok2 || !ok3 {
		return e, errors.New("the fields must be caller, user, methods, in this order")
	}
	ns, sa, ok := strings.Cut(callerV, "/")
	if !ok || !dnsLabel.MatchString(ns) || !dnsSubdom.MatchString(sa) {
		return e, errors.New("caller must be <namespace>/<serviceaccount> in lower case")
	}
	e.id = identity{ns, sa}
	if !slices.Contains(c.CallerNamespaces, ns) && grantee[e.id] == nil {
		return e, errors.New("the caller's namespace is not one of the allowed caller namespaces")
	}
	kind, v, ok := strings.Cut(userV, ":")
	if !ok || !slices.Contains(userKinds, kind) || !userValRE.MatchString(v) {
		return e, errors.New("user must be exact, prefix or fixed, then a value of a-z 0-9 . _ : @ + - (at most 128)")
	}
	if kind == "prefix" && !strings.HasSuffix(v, ":") {
		return e, errors.New("a user id prefix must end with ':'")
	}
	if grantee[e.id] == nil {
		if want := UserIDPrefix(ns, sa); !strings.HasPrefix(v, want) || (kind != "prefix" && len(v) == len(want)) {
			return e, errors.New("the user id must start with access:<namespace>:<serviceaccount>: of its own caller")
		}
	}
	e.user = space{kind, v}
	ms := strings.Split(methV, ",")
	if len(ms) > MaxMethods {
		return e, errors.New("more than 8 methods")
	}
	for _, m := range ms {
		if !slices.Contains(KnownMethods, m) {
			return e, errors.New("a method is not one the gate allows in a grant")
		}
		if grantee[e.id] == nil && !slices.Contains(c.AllowedMethods, m) {
			return e, errors.New("a method is not in the operator's allowed methods")
		}
	}
	slices.Sort(ms)
	if len(slices.Compact(slices.Clone(ms))) != len(ms) {
		return e, errors.New("a method is listed twice")
	}
	e.methods = ms
	return e, nil
}
