package registry

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry/contenthash"
)

const serviceAccountPrefix = "system:serviceaccount:"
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
	known             map[VersionKey]bool
	seeds             map[string]bool
	held              Held
	servers           map[ServerKey]*VersionResult
}

func set(list []string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, s := range list {
		m[s] = true
	}
	return m
}

func newEngine(ns Namespace, platformNS string, p Policy, now time.Time, known map[VersionKey]bool, seeds map[string]bool, held Held) *engine {
	e := &engine{
		ns:                ns,
		platformNS:        platformNS,
		platform:          ns.Name == platformNS,
		mode:              api.ModeTwoPerson,
		now:               now,
		platformApprovers: set(p.PlatformApprovers),
		breakGlass:        set(p.BreakGlass),
		gitOps:            set(p.GitOps),
		denyDigests:       map[string]bool{},
		denyOrigins:       map[string]bool{},
		known:             known,
		seeds:             seeds,
		held:              held,
		servers:           map[ServerKey]*VersionResult{},
	}
	if ns.Mode == api.ModeSelf {
		e.mode = api.ModeSelf
	}
	for _, d := range p.DenyDigests {
		e.denyDigests[normalizeDigest(d)] = true
	}
	for _, o := range p.DenyOrigins {
		e.denyOrigins[normalizeOrigin(o)] = true
	}
	return e
}

// normalizeDigest reads the digest of an image reference or a bare digest, in lower case.
func normalizeDigest(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "@"); i >= 0 {
		s = s[i+1:]
	}
	return strings.ToLower(s)
}

// normalizeOrigin reads the origin (scheme, host, port) of a URL or of an origin: lower case, default port dropped, no
// path, no user information. What cannot be parsed is compared as lower-case text, so a bad deny entry still matches itself.
func normalizeOrigin(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Hostname() == "" {
		return strings.TrimRight(strings.ToLower(s), "/")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if port == "" || (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}

func isServiceAccount(user string) bool { return strings.HasPrefix(user, serviceAccountPrefix) }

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
	kind        string
	name        string
	hash        string
	publishedBy string
}

func (e *engine) guidance() string {
	who := "a person who holds the Role " + api.RoleApprover + " in the namespace " + e.ns.Name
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

// evalApproval decides whether one approval counts for its subject.
func (e *engine) evalApproval(vi versionInfo, a Approval) ApprovalResult {
	r := ApprovalResult{Name: a.Name, Decision: a.Spec.State, Mode: e.mode}
	ignore := func(code, format string, args ...any) ApprovalResult {
		r.Code = code
		r.Message = fmt.Sprintf(format, args...)
		return r
	}
	switch a.Spec.State {
	case api.StateApproved, api.StateDeprecated, api.StateRetired:
	default:
		return ignore(CodePolicyViolation, "the decision %q is not Approved, Deprecated or Retired", a.Spec.State)
	}
	user, platform := a.Spec.Approver.User, a.Spec.Approver.Platform != nil
	if (user == "") == !platform { // neither, or both
		return ignore(CodePolicyViolation, "the approver must be exactly one of a user and the platform")
	}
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
		allowed := false
		switch {
		case a.Creator == "":
			// The creator is unknown. The admission guard has already refused approver.platform from an identity that is not
			// listed, so only the namespace is left to check here.
			allowed = e.platform
		default:
			allowed = e.breakGlass[a.Creator] || (e.platform && e.platformApprovers[a.Creator])
		}
		if !allowed {
			return ignore(CodePlatformApprovalNotAllowed, "a platform approval counts only from a listed identity, and only in a platform namespace (a break-glass identity may write it anywhere)")
		}
		r.Accepted, r.Code, r.Message = true, CodeAccepted, "a platform approval of the exact content"
		return r
	}
	if e.mode == api.ModeTwoPerson {
		if user == vi.publishedBy {
			return ignore(CodeSelfApproval, "in mode two-person the approver may not be the publisher of the version")
		}
		if isServiceAccount(user) || isServiceAccount(vi.publishedBy) {
			if !(e.gitOps[user] && e.gitOps[vi.publishedBy]) {
				return ignore(CodeSharedIdentity, "in mode two-person a ServiceAccount cannot stand for a person on either side, unless both identities are listed GitOps identities")
			}
			r.ApprovedVia = "GitOps"
		}
	}
	r.Accepted, r.Code = true, CodeAccepted
	r.Message = "an approval of the exact content, mode " + e.mode
	if r.ApprovedVia != "" {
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
	tools       []string
	pins        []api.ProfileServer
	err         string
}

func parseVersion(v Version) parsed {
	var p parsed
	switch v.Kind {
	case api.ToolServerVersionKind:
		var s api.ToolServerVersionSpec
		if err := json.Unmarshal(v.Spec, &s); err != nil {
			p.err = "the spec cannot be read: " + err.Error()
			return p
		}
		p.item, p.version, p.publishedBy = s.ToolServer, s.Version, s.PublishedBy
		if s.Source.Image != nil {
			p.digest = normalizeDigest(s.Source.Image.Reference)
			if !strings.Contains(s.Source.Image.Reference, "@") {
				p.digest = ""
			}
		}
		if s.Source.Remote != nil {
			p.origin = normalizeOrigin(s.Source.Remote.URL)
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
	default:
		p.err = "the kind " + v.Kind + " is not a version kind"
	}
	return p
}

// evalVersion evaluates one version with the approvals that name it. servers is how a profile version finds the server
// versions it pins. itemExists says whether the item object is in the same namespace.
func (e *engine) evalVersion(v Version, itemExists bool, approvals []Approval) VersionResult {
	p := parseVersion(v)
	res := VersionResult{Kind: v.Kind, Name: v.Name, Created: v.Created, Item: p.item, Version: p.version, State: api.StateDraft, Tools: p.tools}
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
	default:
		res.Accepted, res.AcceptedCode, res.AcceptedMessage = true, CodeAccepted, "the version passes the schema, the policy and its reference checks"
	}

	// The deny list.
	if p.digest != "" && e.denyDigests[p.digest] {
		res.Blocked, res.BlockedBy = true, "digest"
	}
	if p.origin != "" && e.denyOrigins[p.origin] {
		res.Blocked, res.BlockedBy = true, "origin"
	}

	e.decideState(&res, approvals, p)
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

func lessApproval(a, b Approval) bool {
	if !a.Created.Equal(b.Created) {
		return a.Created.Before(b.Created)
	}
	return a.Name < b.Name
}

func (e *engine) decideState(res *VersionResult, approvals []Approval, p parsed) {
	vi := versionInfo{kind: res.Kind, name: res.Name, hash: res.Hash, publishedBy: p.publishedBy}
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
	for i, a := range ordered {
		var ar ApprovalResult
		if i >= MaxApprovalsPerVersion {
			ar = ApprovalResult{Name: a.Name, Decision: a.Spec.State, Mode: e.mode, Code: CodeNotConsidered,
				Message: fmt.Sprintf("only %d approvals of one version are looked at, Retired first, then Deprecated, then Approved, oldest first", MaxApprovalsPerVersion)}
		} else {
			ar = e.evalApproval(vi, a)
		}
		res.Approvals = append(res.Approvals, ar)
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

	key := VersionKey{res.Kind, res.Name}
	seedRetired := e.platform && strings.HasPrefix(res.Version, seedPrefix) && e.seeds != nil && res.Hash != "" && !e.seeds[res.Hash]
	switch {
	case seedRetired:
		res.State, res.StateCode = api.StateRetired, CodeRetired
		res.StateMessage = "a chart-seeded version whose hash is not in the current seed list is retired: it is never served again"
	case retired != nil:
		retired.Decisive = true
		res.State, res.StateCode, res.DecidedBy = api.StateRetired, CodeRetired, retired.Name
		res.StateMessage = "a Retired approval applies; it is final"
	case deprecated != nil && (approved != nil || e.known[key]):
		deprecated.Decisive = true
		res.State, res.StateCode, res.DecidedBy = api.StateDeprecated, CodeDeprecated, deprecated.Name
		res.StateMessage = "a Deprecated approval applies: what runs keeps it, a new reference is refused"
	case approved != nil:
		approved.Decisive = true
		res.State, res.StateCode, res.DecidedBy = api.StateApproved, CodeAccepted, approved.Name
		res.StateMessage = "an Approved approval of the exact content counts"
	case e.known[key] && e.ns.Terminating:
		res.State, res.StateCode = api.StateDraft, CodeNamespaceTerminating
		res.StateMessage = "the namespace is being deleted, so a version without an approval is not reported as lapsed"
	case e.known[key]:
		res.State, res.StateCode = api.StateLapsed, CodeLapsed
		res.StateMessage = "it was approved and no approval counts now: what runs keeps it, a new reference is refused"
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
}

// checkPins judges every server version a profile version pins.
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
		case ref.Namespace != e.ns.Name && ref.Namespace != e.platformNS:
			pr.Stop, pr.Code, pr.Message = true, CodePolicyViolation, "a server version in another team's namespace cannot be named: only the profile's own namespace and the platform namespace"
		case sv == nil:
			pr.Stop, pr.Code, pr.Message = true, CodeReferenceNotFound, "the server version "+ref.Name+" does not exist in "+ref.Namespace
		case sv.Hash == "" || ref.Hash != sv.Hash:
			pr.Stop, pr.Code, pr.Message = true, CodeHashMismatch, "the hash of the reference is not the hash of the server version "+ref.Name
		case !sv.Accepted:
			pr.Stop, pr.Code, pr.Message = true, sv.AcceptedCode, "the server version "+ref.Name+" is not accepted: "+sv.AcceptedMessage
		case sv.Blocked:
			pr.Stop, pr.Code, pr.Message = true, CodeBlocked, "the server version "+ref.Name+" is on the platform deny list"
		case sv.State == api.StateRetired:
			pr.Stop, pr.Code, pr.Message = true, CodeServerRetired, "the server version "+ref.Name+" is retired"
		case sv.State == api.StateDraft:
			pr.Code, pr.Message = CodeAwaitingApproval, "the server version "+ref.Name+" is not approved yet"
		case !subset(s.Tools, sv.Tools):
			pr.Stop, pr.Code, pr.Message = true, CodePolicyViolation, "a tool the profile names is not offered by the server version "+ref.Name
		default:
			pr.OK, pr.Code, pr.Message = true, CodeAccepted, "the server version "+ref.Name+" is "+sv.State
		}
		res.Pins = append(res.Pins, pr)
	}
}

func subset(want, have []string) bool {
	if len(want) == 0 {
		return true
	}
	h := make(map[string]bool, len(have))
	for _, s := range have {
		h[s] = true
	}
	for _, w := range want {
		if !h[w] {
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

// decideUse sets the two decisions: a new reference, and what already runs.
func (e *engine) decideUse(res *VersionResult) {
	stop := pinsStop(res)
	switch {
	case !res.Accepted:
		res.KeepRunning = Decision{false, res.AcceptedCode, res.AcceptedMessage}
	case res.Blocked:
		res.KeepRunning = Decision{false, CodeBlocked, "the platform deny list stops it (" + res.BlockedBy + ")"}
	case res.State == api.StateRetired:
		res.KeepRunning = Decision{false, CodeRetired, res.StateMessage}
	case stop != nil:
		res.KeepRunning = Decision{false, stop.Code, stop.Message}
	default:
		res.KeepRunning = Decision{true, CodeAccepted, "nothing stops what already uses it"}
	}
	switch {
	case !res.KeepRunning.Allowed:
		res.NewUse = res.KeepRunning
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
