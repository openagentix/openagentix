package registry

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry/contenthash"
)

const sharedIdentityPrefix = "system:"
const seedPrefix = "chart-"

// engine holds what one evaluation reads: the policy as sets, and the lookups. It is built once for a namespace.
type engine struct {
	ns                Namespace
	platformNS        string
	platform          bool // the namespace being evaluated is the platform namespace
	mode              string
	now               time.Time
	platformApprovers map[string]bool
	breakGlass        map[string]bool
	gitOps            map[string]bool
	denyDigests       map[string]bool
	denyOrigins       map[string]bool
	seedOrigins       map[string]bool // normal forms of the origins of the chart's seeded endpoints: they admit a seeded version and no other (Amendment 11, point 7)
	allowOrigins      map[string]bool // normal forms of the origins that may count (an http entry outside the cluster is left out: it could never count)
	stopped           map[KnownKey]string
	known             map[KnownKey]bool
	seeds             map[string]bool
	held              Held
	servers           map[ServerKey]*VersionResult
	loaded            map[string]bool // namespaces whose server versions are in servers, whether or not they hold the one asked for
}

func set(list []string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, s := range list {
		m[s] = true
	}
	return m
}

func newEngine(ns Namespace, platformNS string, p Policy, now time.Time, known map[KnownKey]bool, seeds map[string]bool, held Held) *engine {
	e := &engine{
		ns:                ns,
		platformNS:        platformNS,
		platform:          platformNS != "" && ns.Name == platformNS, // an empty name matches no namespace
		mode:              api.ModeTwoPerson,
		now:               now,
		platformApprovers: set(p.PlatformApprovers),
		breakGlass:        set(p.BreakGlass),
		gitOps:            set(p.GitOps),
		denyDigests:       map[string]bool{},
		denyOrigins:       map[string]bool{},
		allowOrigins:      map[string]bool{},
		seedOrigins:       map[string]bool{},
		known:             known,
		seeds:             seeds,
		held:              held,
		servers:           map[ServerKey]*VersionResult{},
		loaded:            map[string]bool{},
	}
	if ns.Mode == api.ModeSelf {
		e.mode = api.ModeSelf
	}
	for _, d := range p.DenyDigests {
		e.denyDigests[normalizeDigest(d)] = true
	}
	for _, o := range p.DenyOrigins {
		if n, ok := normalOrigin(o); ok { // an entry without a normal form can never match; InvalidDenyEntries reports it
			e.denyOrigins[n] = true
		}
	}
	for _, o := range p.AllowOrigins {
		if n, ok := normalOrigin(o); ok && originUsable(n) { // an entry that cannot count is reported by InvalidDenyEntries
			e.allowOrigins[n] = true
		}
	}
	for _, o := range p.SeedOrigins {
		if n, ok := normalOrigin(o); ok && originUsable(n) {
			e.seedOrigins[n] = true
		}
	}
	return e
}

// originUsable says whether an origin in normal form may count at all: https anywhere, http only for a host inside the cluster.
func originUsable(n string) bool {
	scheme, rest, _ := strings.Cut(n, "://")
	switch scheme {
	case "https":
		return true
	case "http":
		return insideCluster(rest)
	}
	return false
}

// insideCluster says whether the host of an origin in normal form (host or host:port) is inside the cluster: it has at least one label and ends in .svc
// or .svc.cluster.local (ADR 0033 Amendment 6, point 3).
func insideCluster(hostPort string) bool {
	host := hostPort
	if i := strings.LastIndexByte(host, ':'); i >= 0 && !strings.HasSuffix(host, "]") {
		host = host[:i]
	}
	for _, suf := range []string{".svc.cluster.local", ".svc"} {
		if strings.HasSuffix(host, suf) && len(host) > len(suf) {
			return true
		}
	}
	return false
}

// BlockedByAllowList is the value of VersionResult.BlockedBy for a remote server version whose origin the allow-list does not admit.
const BlockedByAllowList = "origin allow-list"

// normalizeDigest reads the digest of an image reference or a bare digest, in lower case.
func normalizeDigest(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	return strings.ToLower(s)
}

// InvalidDenyEntries returns the entries of the origin lists (the deny list, and the origin allow-list of ADR 0033 Amendment 6) that cannot work, each
// with a reason. A deny entry that has no normal form can never match anything. An allow entry that has none, or that is http for a host outside the
// cluster, can never let anything count. Such an entry must be refused when the policy is loaded, not ignored: the loaders do that; the evaluation also
// reports the entries and keeps working with the valid ones. The two lists use the one normal form.
func InvalidDenyEntries(p Policy) []PolicyProblem {
	var out []PolicyProblem
	const form = "it is not an origin in normal form: write scheme://host[:port], with an ASCII host (an international name as punycode), an IPv4 address as four plain decimal parts, and no wildcard"
	for _, o := range p.DenyOrigins {
		if _, ok := normalOrigin(o); !ok {
			out = append(out, PolicyProblem{List: "denyOrigins", Entry: o, Reason: form})
		}
	}
	for _, o := range p.AllowOrigins {
		n, ok := normalOrigin(o)
		switch {
		case !ok:
			out = append(out, PolicyProblem{List: "allowOrigins", Entry: o, Reason: form})
		case !originUsable(n):
			out = append(out, PolicyProblem{List: "allowOrigins", Entry: o,
				Reason: "only an https origin, or an http origin whose host is inside the cluster (it ends in .svc or .svc.cluster.local), can ever count, so this entry would allow nothing"})
		}
	}
	return out
}

func isSharedIdentity(user string) bool { return strings.HasPrefix(user, sharedIdentityPrefix) }

func decisionRank(state string) int {
	switch state {
	case api.StateRetired:
		return 3
	case api.StateDeprecated:
		return 2
	case api.StateApproved:
		return 1
	}
	return 0
}

// versionInfo is what an approval's evaluation needs to know about its subject.
type versionInfo struct {
	hash        string
	publishedBy string
	created     time.Time
}

func (e *engine) guidance() string { return e.guidanceIn(e.ns.Name) }

func (e *engine) guidanceIn(namespace string) string {
	if namespace != e.ns.Name && namespace == e.platformNS {
		return "A platform approver can approve it in the platform namespace " + namespace + "."
	}
	who := "a person who holds the Role " + api.RoleApprover + " in the namespace " + namespace
	if e.mode == api.ModeTwoPerson {
		who += " and is not the publisher of the version"
	} else {
		who += " (the publisher may approve, mode self)"
	}
	s := "In mode " + e.mode + " " + who + " can approve it."
	if e.ns.ApproverContact != "" {
		s += " Contact: " + e.ns.ApproverContact + "."
	}
	return s
}

// shapeOK says whether an approval has a known decision and exactly one approver.
func shapeOK(a Approval) bool {
	switch a.Spec.State {
	case api.StateApproved, api.StateDeprecated, api.StateRetired:
	default:
		return false
	}
	return (a.Spec.Approver.User == "") == (a.Spec.Approver.Platform != nil)
}

// modeFor is the mode an approval is judged under: the namespace's mode, or self when the namespace's mode entry has a date and
// both the approval and its version have a creation time and were created before it. A date in the future means self until that date.
func (e *engine) modeFor(a Approval, vi versionInfo) string {
	if e.mode == api.ModeTwoPerson && !e.ns.StrictFrom.IsZero() && !a.Created.IsZero() && !vi.created.IsZero() && a.Created.Before(e.ns.StrictFrom) && vi.created.Before(e.ns.StrictFrom) {
		return api.ModeSelf
	}
	return e.mode
}

// evalApproval decides whether one approval counts for its subject.
func (e *engine) evalApproval(vi versionInfo, a Approval) ApprovalResult {
	mode := e.modeFor(a, vi)
	r := ApprovalResult{Name: a.Name, Decision: a.Spec.State, Mode: mode}
	ignore := func(code, format string, args ...any) ApprovalResult {
		r.Code = code
		r.Message = fmt.Sprintf(format, args...)
		return r
	}
	if !shapeOK(a) {
		switch a.Spec.State {
		case api.StateApproved, api.StateDeprecated, api.StateRetired:
			return ignore(CodePolicyViolation, "the approver must be exactly one of a user and the platform")
		}
		return ignore(CodePolicyViolation, "the decision %q is not Approved, Deprecated or Retired", a.Spec.State)
	}
	user, platform := a.Spec.Approver.User, a.Spec.Approver.Platform != nil
	if a.Spec.State != api.StateApproved {
		// Deprecated and Retired bind the version, whatever its content. Any approver counts, in every mode, the publisher
		// included: a stop never needs a second person, and ignoring one would be the unsafe way to be wrong.
		r.Accepted, r.Code, r.Message = true, CodeAccepted, "a "+a.Spec.State+" decision names the version and applies whatever its content"
		return r
	}
	if vi.hash == "" {
		return ignore(CodeHashMismatch, "the version's content cannot be hashed, so no hash can match")
	}
	if a.Spec.Subject.Hash == "" {
		return ignore(CodeHashMismatch, "an Approved decision carries no hash")
	}
	if a.Spec.Subject.Hash != vi.hash {
		return ignore(CodeHashMismatch, "the approved hash is not the hash of the version's content")
	}
	if platform {
		// Only in the platform namespace. When the caller knows who created the object, that identity must be listed. A break-glass
		// approval in a team namespace does not count in slice 1: it needs a trusted record of who created it.
		allowed := e.platform
		if allowed && a.Creator != "" {
			allowed = e.platformApprovers[a.Creator] || e.breakGlass[a.Creator]
		}
		if !allowed {
			return ignore(CodePlatformApprovalNotAllowed, "a platform approval counts only from a listed identity, and only in the platform namespace")
		}
		r.Accepted, r.Code, r.Message = true, CodeAccepted, "a platform approval of the exact content"
		return r
	}
	oneApplier := false
	if mode == api.ModeTwoPerson {
		if user == vi.publishedBy {
			// One listed applier on both sides is the normal GitOps case (ADR 0033 Amendment 5). Only a system: name that the operator
			// listed counts; a person, listed or not, and an applier that is not listed stay a self approval.
			if !(isSharedIdentity(user) && e.gitOps[user]) {
				return ignore(CodeSelfApproval, "in mode two-person the approver may not be the publisher of the version")
			}
			r.ApprovedVia, oneApplier = "GitOps", true
		} else if isSharedIdentity(user) || isSharedIdentity(vi.publishedBy) {
			if !(e.gitOps[user] && e.gitOps[vi.publishedBy]) {
				return ignore(CodeSharedIdentity, "in mode two-person a name that starts with system: (a ServiceAccount or a system user) cannot stand for a person on either side, unless both identities are listed GitOps identities")
			}
			r.ApprovedVia = "GitOps"
		}
	}
	r.Accepted, r.Code = true, CodeAccepted
	r.Message = "an approval of the exact content, mode " + mode
	if oneApplier {
		r.Message += ", via GitOps: the cluster saw one applier identity, not two people"
	} else if r.ApprovedVia != "" {
		r.Message += ", via GitOps: the cluster saw two applier identities, not two people"
	}
	return r
}

type parsed struct {
	item        string
	version     string
	publishedBy string
	digest      string
	origin      string
	originBad   bool
	urlProblem  string // the tool gateway guard would refuse the URL (GatewayURLProblem)
	tools       []string
	pins        []api.ProfileServer
	err         string
}

// node describes the fields a spec may hold: an object has keys, a list has elem, a scalar has neither.
type node struct {
	keys map[string]*node
	elem *node
}

var leaf = &node{}

func obj(k map[string]*node) *node { return &node{keys: k} }

var serverSpecShape = obj(map[string]*node{
	"toolServer": leaf, "version": leaf, "publishedBy": leaf,
	"source": obj(map[string]*node{
		"remote": obj(map[string]*node{"url": leaf, "transport": leaf, "credential": obj(map[string]*node{"header": leaf, "key": leaf})}),
		"image":  obj(map[string]*node{"reference": leaf, "port": leaf}),
	}),
	"tools": {elem: obj(map[string]*node{"name": leaf, "effect": leaf})},
})

var profileSpecShape = obj(map[string]*node{
	"toolProfile": leaf, "version": leaf, "publishedBy": leaf, "codeMode": leaf,
	"servers": {elem: obj(map[string]*node{
		"toolServerVersion": obj(map[string]*node{"namespace": leaf, "name": leaf, "hash": leaf}),
		"tools":             {elem: leaf},
	})},
})

// checkShape refuses a key the schema does not know, and a key written in another case: the fields the logic reads are exactly
// the fields the hash covers.
func checkShape(v any, n *node, path string) error {
	switch x := v.(type) {
	case map[string]any:
		if n.keys == nil {
			return fmt.Errorf("%s: an object where the schema has none", path)
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			child, ok := n.keys[k]
			if !ok {
				return fmt.Errorf("%s.%s: a field the schema does not know (the names are case sensitive)", path, k)
			}
			if err := checkShape(x[k], child, path+"."+k); err != nil {
				return err
			}
		}
	case []any:
		if n.elem == nil {
			return fmt.Errorf("%s: a list where the schema has none", path)
		}
		for i, e := range x {
			if err := checkShape(e, n.elem, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	return nil
}

func parseVersion(v Version) parsed {
	var p parsed
	var shape *node
	switch v.Kind {
	case api.ToolServerVersionKind:
		shape = serverSpecShape
	case api.ToolProfileVersionKind:
		shape = profileSpecShape
	default:
		p.err = "the kind " + v.Kind + " is not a version kind"
		return p
	}
	var generic any
	dec := json.NewDecoder(bytes.NewReader(v.Spec))
	dec.UseNumber()
	if err := dec.Decode(&generic); err != nil {
		p.err = "the spec cannot be read: " + err.Error()
		return p
	}
	if err := checkShape(generic, shape, "spec"); err != nil {
		p.err = "the spec is not read: " + err.Error()
		return p
	}
	switch v.Kind {
	case api.ToolServerVersionKind:
		var s api.ToolServerVersionSpec
		if err := json.Unmarshal(v.Spec, &s); err != nil {
			p.err = "the spec cannot be read: " + err.Error()
			return p
		}
		p.item, p.version, p.publishedBy = s.ToolServer, s.Version, s.PublishedBy
		if s.Source.Image != nil && strings.Contains(s.Source.Image.Reference, "@") {
			p.digest = normalizeDigest(s.Source.Image.Reference)
		}
		if s.Source.Remote != nil {
			p.urlProblem = GatewayURLProblem(s.Source.Remote.URL)
			if o, ok := normalOrigin(s.Source.Remote.URL); ok {
				p.origin = o
			} else {
				p.originBad = true
			}
		}
		for _, t := range s.Tools {
			p.tools = append(p.tools, t.Name)
		}
	case api.ToolProfileVersionKind:
		var s api.ToolProfileVersionSpec
		if err := json.Unmarshal(v.Spec, &s); err != nil {
			p.err = "the spec cannot be read: " + err.Error()
			return p
		}
		p.item, p.version, p.publishedBy, p.pins = s.ToolProfile, s.Version, s.PublishedBy, s.Servers
	}
	return p
}

// evalVersion evaluates one version with the approvals that name it. itemExists says whether the item object is in the same namespace.
func (e *engine) evalVersion(v Version, itemExists bool, approvals []Approval) VersionResult {
	p := parseVersion(v)
	res := VersionResult{Kind: v.Kind, Name: v.Name, Created: v.Created, Item: p.item, Version: p.version, State: api.StateDraft, Tools: p.tools}
	if len(p.tools) > 0 {
		res.toolSet = make(map[string]struct{}, len(p.tools))
		for _, t := range p.tools {
			res.toolSet[t] = struct{}{}
		}
	}
	if p.err != "" {
		res.Item, res.Version = splitObjectName(v.Name)
	}
	hash, herr := contenthash.JSON(v.Spec)
	if herr == nil {
		res.Hash = hash
	}

	// The Accepted condition: the first failure wins, in this order.
	switch {
	case p.err != "":
		res.AcceptedCode, res.AcceptedMessage = CodePolicyViolation, p.err
	case herr != nil:
		res.AcceptedCode, res.AcceptedMessage = CodePolicyViolation, "the spec cannot be hashed: "+herr.Error()
	case !api.ValidItemName(p.item) || !api.ValidVersion(p.version):
		res.AcceptedCode, res.AcceptedMessage = CodePolicyViolation, "the item name or the version string is not valid"
	case v.Name != api.VersionObjectName(p.item, p.version):
		res.AcceptedCode, res.AcceptedMessage = CodePolicyViolation, "the object name is not <item>.<version>"
	case !itemExists:
		res.AcceptedCode, res.AcceptedMessage = CodeReferenceNotFound, "the item "+p.item+" does not exist in the namespace "+e.ns.Name
	case strings.HasPrefix(p.version, seedPrefix) && !e.platform:
		res.AcceptedCode, res.AcceptedMessage = CodePolicyViolation, "a version string that starts with chart- is reserved to the platform namespace"
	case p.urlProblem != "":
		res.AcceptedCode, res.AcceptedMessage = CodePolicyViolation, p.urlProblem
	default:
		res.Accepted, res.AcceptedCode, res.AcceptedMessage = true, CodeAccepted, "the version passes the schema, the policy and its reference checks"
	}

	// The deny list. A spec that cannot be read strictly, and an origin that has no normal form, are blocked: fail closed.
	switch {
	case p.err != "" && v.Kind != "":
		res.Blocked, res.BlockedBy = true, "spec"
	case p.originBad:
		res.Blocked, res.BlockedBy = true, "origin"
	case p.digest != "" && e.denyDigests[p.digest]:
		res.Blocked, res.BlockedBy = true, "digest"
	case p.origin != "" && e.denyOrigins[p.origin]:
		res.Blocked, res.BlockedBy = true, "origin"
	case p.origin != "" && !e.allowOrigins[p.origin] && !(e.seedOrigins[p.origin] && e.isSeeded(res.Version, res.Hash)):
		// a remote origin that the allow-list does not name (and an http origin outside the cluster, which no entry can admit) never counts
		res.Blocked, res.BlockedBy = true, BlockedByAllowList
	}
	res.Origin = p.origin

	e.decideState(&res, approvals, versionInfo{hash: res.Hash, publishedBy: p.publishedBy, created: v.Created})
	if res.Kind == api.ToolProfileVersionKind {
		e.checkPins(&res, p)
	}
	e.decideUse(&res)
	return res
}

func splitObjectName(name string) (item, version string) {
	i := strings.Index(name, ".")
	if i < 0 {
		return name, ""
	}
	return name[:i], name[i+1:]
}

// lessApproval is a total order on approvals: creation time, name, then the content of the spec, so that two objects with the same
// name (which the API server never allows) still sort the same way.
func lessApproval(a, b Approval) bool {
	if !a.Created.Equal(b.Created) {
		return a.Created.Before(b.Created)
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	if a.Spec.Subject.Hash != b.Spec.Subject.Hash {
		return a.Spec.Subject.Hash < b.Spec.Subject.Hash
	}
	if a.Spec.Approver.User != b.Spec.Approver.User {
		return a.Spec.Approver.User < b.Spec.Approver.User
	}
	if a.Spec.State != b.Spec.State {
		return a.Spec.State < b.Spec.State
	}
	if (a.Spec.Approver.Platform != nil) != (b.Spec.Approver.Platform != nil) {
		return a.Spec.Approver.Platform == nil
	}
	return a.Creator < b.Creator
}

func (e *engine) isKnown(res *VersionResult) bool {
	return res.Hash != "" && e.known[KnownKey{res.Kind, res.Name, res.Hash}]
}

// decideState sets the state of a version from its approvals and the deny list. Nothing remembered is a reason for a yes: Known only
// gives the name Lapsed to a version that has no counting approval now.
func (e *engine) decideState(res *VersionResult, approvals []Approval, vi versionInfo) {
	// The order in which approvals are looked at: Retired, Deprecated, Approved, any other; oldest first; then by name.
	ordered := append([]Approval(nil), approvals...)
	sort.SliceStable(ordered, func(i, j int) bool {
		ri, rj := decisionRank(ordered[i].Spec.State), decisionRank(ordered[j].Spec.State)
		if ri != rj {
			return ri > rj
		}
		return lessApproval(ordered[i], ordered[j])
	})
	var retired, deprecated, approved *ApprovalResult
	res.Approvals = make([]ApprovalResult, 0, len(ordered))
	judgedApproved := 0
	for _, a := range ordered {
		var ar ApprovalResult
		if a.Spec.State == api.StateApproved && shapeOK(a) {
			judgedApproved++
			if judgedApproved > MaxApprovalsPerVersion {
				ar = ApprovalResult{Name: a.Name, Decision: a.Spec.State, Mode: e.modeFor(a, vi), Code: CodeNotConsidered,
					Message: fmt.Sprintf("only %d Approved decisions of one version are judged, oldest first", MaxApprovalsPerVersion)}
				res.Approvals = append(res.Approvals, ar)
				continue
			}
		}
		res.Approvals = append(res.Approvals, e.evalApproval(vi, a))
	}
	for i := range res.Approvals {
		ar := &res.Approvals[i]
		if !ar.Accepted {
			continue
		}
		switch ar.Decision {
		case api.StateRetired:
			if retired == nil {
				retired = ar
			}
		case api.StateDeprecated:
			if deprecated == nil {
				deprecated = ar
			}
		case api.StateApproved:
			if approved == nil {
				approved = ar
			}
		}
		res.ApprovalNames = append(res.ApprovalNames, ar.Name)
	}
	sort.Strings(res.ApprovalNames)

	isSeed := e.platform && strings.HasPrefix(res.Version, seedPrefix)
	// A list that is there and empty says that nothing is seeded now, so the chart- versions of an earlier value are retired, as with a shorter list. A list that is
	// missing (nil) says nothing is known yet: see seedUnknown below (ADR 0033 Amendment 11, point 9).
	seedRetired := isSeed && e.seeds != nil && res.Hash != "" && !e.seeds[res.Hash]
	// The memory of stops (ItemInput.Stopped) only ever says no. A remembered Retired holds while the namespace is terminating or its phase is unknown.
	// A remembered Deprecated holds only a version that the approvals alone would make Approved, and then it is Deprecated again: in every other case the
	// decision without the memory stands, which is never more permissive.
	held := ""
	if (e.ns.Terminating || e.ns.TerminatingUnknown) && res.Hash != "" {
		held = e.stopped[KnownKey{res.Kind, res.Name, res.Hash}]
	}
	heldStop := retired == nil && held == api.StateRetired
	heldDeprecated := held == api.StateDeprecated && approved != nil && deprecated == nil
	switch {
	case seedRetired:
		res.State, res.StateCode = api.StateRetired, CodeRetired
		res.StateMessage = "a chart-seeded version whose hash is not in the current seed list is retired: it is never served again"
	case retired != nil:
		retired.Decisive = true
		res.State, res.StateCode, res.DecidedBy = api.StateRetired, CodeRetired, retired.Name
		res.StateMessage = "a Retired approval applies; it is final"
	case heldStop:
		// the caller saw this content retired in this run, its Retired approval is gone, and the namespace is being deleted or its phase is not known: a
		// deletion that goes with the namespace must never bring a stopped tool back (ADR 0033 Amendment 6, point 6)
		res.State, res.StateCode = api.StateRetired, CodeRetired
		res.StateMessage = "a Retired approval of this content was seen and is gone while the namespace is being deleted or its phase is not known: it stays stopped"
	case e.ns.Terminating:
		// The phase is known: the namespace is being deleted. Its objects are going away and what is left of its approvals is not a full record, and the
		// deletion of a namespace cannot be undone, so no version in it is served, gets new use or is kept running (ADR 0033 Amendment 6, point 8).
		// A Retired version stays Retired (the cases above).
		res.State, res.StateCode = api.StateDraft, CodeNamespaceTerminating
		res.StateMessage = "the namespace is being deleted, so no version in it is served, gets new use or is kept running"
	case heldDeprecated:
		// the caller saw this content deprecated in this run, and no Deprecated decision with a counting Approved one applies now, while the namespace is
		// being deleted or its phase is not known: the approvals going away must not give back a new use (ADR 0033 Amendment 6, point 6)
		res.State, res.StateCode = api.StateDeprecated, CodeDeprecated
		res.StateMessage = "a Deprecated approval of this content was seen and is gone while the namespace is being deleted or its phase is not known: it stays deprecated"
	case deprecated != nil && approved != nil:
		deprecated.Decisive = true
		res.State, res.StateCode, res.DecidedBy = api.StateDeprecated, CodeDeprecated, deprecated.Name
		res.StateMessage = "a Deprecated approval applies: what runs keeps it, a new reference is refused"
	case approved != nil:
		approved.Decisive = true
		res.State, res.StateCode, res.DecidedBy = api.StateApproved, CodeAccepted, approved.Name
		res.StateMessage = "an Approved approval of the exact content counts"
	case e.isKnown(res):
		res.State, res.StateCode = api.StateLapsed, CodeLapsed
		res.StateMessage = "it was approved and no approval of this content counts now: what runs keeps it, a new reference is refused. " + e.guidance()
	default:
		res.State, res.StateCode = api.StateDraft, CodeAwaitingApproval
		res.StateMessage = "no approval counts yet. " + e.guidance()
		for _, ar := range res.Approvals { // the first approval of the decision Approved that was ignored says why
			if !ar.Accepted && ar.Decision == api.StateApproved && ar.Code != CodeNotConsidered {
				res.StateCode = ar.Code
				res.StateMessage = "an Approved approval was ignored: " + ar.Message + ". " + e.guidance()
				break
			}
		}
	}
	// a seed list that is not loaded is unknown, not an answer: a chart- version of the platform namespace is not served until it is
	res.seedUnknown = isSeed && e.seeds == nil
}

// isSeeded says whether a version is a chart-seeded one in force: a chart- version of the platform namespace whose hash is in the seed list.
func (e *engine) isSeeded(version, hash string) bool {
	return e.platform && strings.HasPrefix(version, seedPrefix) && hash != "" && e.seeds[hash]
}

// checkPins judges every server version a profile version pins. A pin is usable only when the server version has a counting
// approval now (Approved or Deprecated).
func (e *engine) checkPins(res *VersionResult, p parsed) {
	if len(p.pins) > api.MaxProfileServers {
		res.Pins = append(res.Pins, PinResult{Stop: true, Code: CodePolicyViolation,
			Message: fmt.Sprintf("a profile version may name at most %d server versions", api.MaxProfileServers)})
		return
	}
	total := 0
	for _, s := range p.pins {
		total += len(s.Tools)
	}
	if total > api.MaxProfileTools {
		res.Pins = append(res.Pins, PinResult{Stop: true, Code: CodePolicyViolation,
			Message: fmt.Sprintf("a profile version may offer at most %d tools in total", api.MaxProfileTools)})
	}
	for _, s := range p.pins {
		ref := s.ToolServerVersion
		pr := PinResult{Namespace: ref.Namespace, Name: ref.Name, Hash: ref.Hash}
		sv := e.servers[ServerKey{ref.Namespace, ref.Name}]
		switch {
		case ref.Namespace != e.ns.Name && (e.platformNS == "" || ref.Namespace != e.platformNS):
			pr.Stop, pr.Code, pr.Message = true, CodePolicyViolation, "a server version in another team's namespace cannot be named: only the profile's own namespace and the platform namespace"
		case sv == nil && !e.loaded[ref.Namespace]:
			pr.Unknown, pr.Code, pr.Message = true, CodeUnknown, "the server versions of "+ref.Namespace+" are not loaded, so the server version "+ref.Name+" cannot be judged: nothing is changed, try again"
		case sv == nil:
			pr.Stop, pr.Code, pr.Message = true, CodeReferenceNotFound, "the server version "+ref.Name+" does not exist in "+ref.Namespace
		case sv.Hash == "" || ref.Hash != sv.Hash:
			pr.Stop, pr.Code, pr.Message = true, CodeHashMismatch, "the hash of the reference is not the hash of the server version "+ref.Name
		case !sv.Accepted:
			pr.Stop, pr.Code, pr.Message = true, sv.AcceptedCode, "the server version "+ref.Name+" is not accepted: "+sv.AcceptedMessage
		case sv.Blocked:
			pr.Stop, pr.Code, pr.Message = true, CodeBlocked, "the server version "+ref.Name+" is blocked by the platform policy: "+blockedWhy(sv)
		case sv.State == api.StateRetired:
			pr.Stop, pr.Code, pr.Message = true, CodeServerRetired, "the server version "+ref.Name+" is retired"
		case !sv.KeepRunning.Allowed:
			// A profile version never permits more than a server version it pins: what the server version's own result does not let keep running, the
			// profile version does not keep running either, with the reason of the server version (ADR 0033 Amendment 6, point 8). A server version that
			// only waits (a draft, a lapsed one) has keep running true and is not a stop.
			pr.Stop, pr.Code, pr.Message = true, sv.KeepRunning.Code, "the server version "+ref.Name+" must stop: "+sv.KeepRunning.Message
		case !e.platform && strings.HasPrefix(sv.Version, seedPrefix):
			// a profile in a team namespace that pins a chart-managed server version: not available yet (ADR 0033 Amendment 1 point 5, Amendment 6 point 4).
			// It refuses a new use only. Every stop above (retired, blocked, a wrong hash) was decided first, so this never hides one.
			pr.Code, pr.Message = CodePolicyViolation, "the server version "+ref.Name+" is managed by the chart, and a profile in a team namespace that pins one (a profile that mixes seeded and team servers) is not available yet: pin only server versions of the namespace "+e.ns.Name
		case sv.State == api.StateLapsed:
			pr.Code, pr.Message = CodeLapsed, "the server version "+ref.Name+" has no approval that counts now, so a new use of the profile waits. "+e.guidanceIn(ref.Namespace)
		case sv.State == api.StateDraft:
			pr.Code, pr.Message = CodeAwaitingApproval, "the server version "+ref.Name+" is not approved yet, so the profile waits. "+e.guidanceIn(ref.Namespace)
		case !subset(s.Tools, sv):
			pr.Stop, pr.Code, pr.Message = true, CodePolicyViolation, "a tool the profile names is not offered by the server version "+ref.Name
		default:
			pr.OK, pr.Code, pr.Message = true, CodeAccepted, "the server version "+ref.Name+" is "+sv.State
		}
		res.Pins = append(res.Pins, pr)
	}
}

// originNotAllowedMessage names the origin and the value to set.
func originNotAllowedMessage(origin string) string {
	return "the origin " + origin + " is not in controlPlane.policy.registry.allowedRemoteOrigins (https anywhere; http only for a host inside the cluster): add the origin there to let this server version count"
}

// blockedWhy says in a few words which rule of the platform policy blocks a version.
func blockedWhy(v *VersionResult) string {
	switch v.BlockedBy {
	case BlockedByAllowList:
		return originNotAllowedMessage(v.Origin)
	case "spec":
		return "its spec cannot be read"
	}
	return "it is on the deny list (" + v.BlockedBy + ")"
}

// subset reports whether every wanted tool is offered by the server version. The tool set of a version is built once.
func subset(want []string, sv *VersionResult) bool {
	if len(want) == 0 {
		return true
	}
	set := sv.toolSet
	if set == nil && len(sv.Tools) > 0 { // a result made by hand
		set = make(map[string]struct{}, len(sv.Tools))
		for _, t := range sv.Tools {
			set[t] = struct{}{}
		}
	}
	for _, w := range want {
		if _, ok := set[w]; !ok {
			return false
		}
	}
	return true
}

func pinsOK(r *VersionResult) bool {
	for _, p := range r.Pins {
		if !p.OK {
			return false
		}
	}
	return true
}

func pinsStop(r *VersionResult) *PinResult {
	for i := range r.Pins {
		if r.Pins[i].Stop {
			return &r.Pins[i]
		}
	}
	return nil
}

// decideUse sets the two decisions: a new reference, and what already runs. What already runs is stopped only by a retirement,
// the deny list, a spec that cannot be read, or a pin that must stop; a missing item object is not one of them.
func (e *engine) decideUse(res *VersionResult) {
	stop := pinsStop(res)
	switch {
	case res.Blocked && res.BlockedBy == BlockedByAllowList:
		res.KeepRunning = Decision{false, CodeOriginNotAllowed, originNotAllowedMessage(res.Origin)}
	case res.Blocked:
		res.KeepRunning = Decision{false, CodeBlocked, "the platform deny list stops it (" + res.BlockedBy + ")"}
	case !res.Accepted && res.AcceptedCode != CodeReferenceNotFound:
		res.KeepRunning = Decision{false, res.AcceptedCode, res.AcceptedMessage}
	case res.State == api.StateRetired:
		res.KeepRunning = Decision{false, CodeRetired, res.StateMessage}
	case res.StateCode == CodeNamespaceTerminating:
		res.KeepRunning = Decision{false, CodeNamespaceTerminating, res.StateMessage}
	case stop != nil:
		res.KeepRunning = Decision{false, stop.Code, stop.Message}
	default:
		res.KeepRunning = Decision{true, CodeAccepted, "nothing stops what already uses it"}
	}
	switch {
	case !res.Accepted:
		code, msg := res.AcceptedCode, res.AcceptedMessage
		if res.Blocked && res.BlockedBy == BlockedByAllowList {
			code, msg = CodeOriginNotAllowed, originNotAllowedMessage(res.Origin)
		} else if res.Blocked {
			code, msg = CodeBlocked, "the platform deny list or an unreadable spec stops it ("+res.BlockedBy+")"
		}
		res.NewUse = Decision{false, code, msg}
	case !res.KeepRunning.Allowed:
		res.NewUse = res.KeepRunning
	case res.seedUnknown:
		res.NewUse = Decision{false, CodePolicyViolation, "the list of seeded hashes is not loaded, so a chart- version is not used"}
	case res.State != api.StateApproved:
		res.NewUse = Decision{false, res.StateCode, res.StateMessage}
	case !pinsOK(res):
		for _, p := range res.Pins {
			if !p.OK {
				res.NewUse = Decision{false, p.Code, p.Message}
				break
			}
		}
	default:
		res.NewUse = Decision{true, CodeAccepted, "approved"}
	}
}
