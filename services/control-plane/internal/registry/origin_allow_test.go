package registry

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// The origin allow-list (ADR 0033 Amendment 6, point 3). The oracle never calls the normaliser: every URL and every list entry is built from
// a tuple (scheme, host, port), written in a randomly chosen shape, and the expected answer is a comparison of tuples.

type otuple struct {
	scheme, host string
	port         int // the effective port
}

func (o otuple) key() string { return fmt.Sprintf("%s|%s|%d", o.scheme, o.host, o.port) }

func defaultPort(scheme string) int {
	if scheme == "http" {
		return 80
	}
	return 443
}

// write renders a tuple as a URL in one of many equivalent or near shapes. exact is true when the shape is the same origin as the tuple.
func (o otuple) write(rnd *rand.Rand) string {
	scheme, host := o.scheme, o.host
	switch rnd.Intn(4) {
	case 0:
		scheme = strings.ToUpper(scheme)
	case 1:
		scheme = strings.ToUpper(scheme[:1]) + scheme[1:]
	}
	switch rnd.Intn(5) {
	case 0:
		host = strings.ToUpper(host)
	case 1:
		host += "." // a trailing dot names the same host
	}
	s := scheme + "://"
	if rnd.Intn(8) == 0 {
		s += "someone@" // user information is not part of the origin
	}
	s += host
	if o.port != defaultPort(o.scheme) || rnd.Intn(3) == 0 {
		s += fmt.Sprintf(":%d", o.port)
	}
	switch rnd.Intn(5) {
	case 0:
		s += "/mcp"
	case 1:
		s += "/a/b?x=1#f"
	}
	return s
}

func inCluster(host string) bool {
	return strings.HasSuffix(host, ".svc") && len(host) > len(".svc") || strings.HasSuffix(host, ".svc.cluster.local") && len(host) > len(".svc.cluster.local")
}

func remoteVersion(item, ver, url string, created int) Version {
	s := serverSpec(item, ver, author)
	s.Source.Remote.URL = url
	return serverVersionSpec(s, created)
}

func TestOriginAllowListProperty(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261228))
	hosts := []string{"mcp.vulndb.example", "mcp.other.example", "records.team-a.svc", "records.team-a.svc.cluster.local", "svc", "x.svc.evil.example", "mcp.vulndb.example.evil.test", "evil-mcp.vulndb.example", "10.0.0.5", "api.example"}
	ports := []int{0, 443, 80, 8080, 8443, 9000}
	classes := map[string]int{}
	for i := 0; i < 4000; i++ {
		mk := func() otuple {
			sc := []string{"https", "http"}[rnd.Intn(2)]
			p := ports[rnd.Intn(len(ports))]
			if p == 0 {
				p = defaultPort(sc)
			}
			return otuple{sc, hosts[rnd.Intn(len(hosts))], p}
		}
		src := mk()
		var allowT, denyT []otuple
		for n := rnd.Intn(5); n > 0; n-- {
			allowT = append(allowT, mk())
		}
		if rnd.Intn(3) == 0 {
			allowT = append(allowT, src) // the source itself is listed
		}
		if rnd.Intn(5) == 0 {
			denyT = append(denyT, src)
		}
		var allow, deny []string
		listed, denied := map[string]bool{}, map[string]bool{}
		for _, a := range allowT {
			allow = append(allow, a.write(rnd))
			listed[a.key()] = true
		}
		for _, d := range denyT {
			deny = append(deny, d.write(rnd))
			denied[d.key()] = true
		}
		// the oracle
		var wantState, wantCode string
		switch {
		case denied[src.key()]:
			wantState, wantCode = "blocked", CodeBlocked
		case listed[src.key()] && (src.scheme == "https" || inCluster(src.host)):
			wantState, wantCode = "approved", CodeAccepted
		default:
			wantState, wantCode = "blocked", CodeOriginNotAllowed
		}
		items := []string{"vulndb", "shared", "x"}
		versions := []string{"1", "2.0", "9", "rc-1"}
		item, ver := items[rnd.Intn(len(items))], versions[rnd.Intn(len(versions))]
		url := src.write(rnd)
		// A URL that the tool gateway guard would refuse (an upper case scheme or host inside the cluster, a trailing dot, user information: ADR 0033
		// Amendment 9) is not accepted, so it never counts, whatever its origin. That is a rule about the URL and not about the origin: it is checked by
		// the limits file test. Here the oracle says which URLs it is, so that the origin rules are still checked on every one of the others.
		refusedURL := GatewayURLProblem(url) != ""
		v := remoteVersion(item, ver, url, 1)
		a := approval("a", 2, v, api.StateApproved, other)
		r := EvaluateItem(ItemInput{Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Policy: Policy{AllowOrigins: allow, DenyOrigins: deny}, Now: at(1000),
			Kind: api.ToolServerKind, Name: item, Exists: true, Versions: []Version{v}, Approvals: []Approval{a}})
		checkCodes(t, r)
		got := r.Versions[0]
		desc := fmt.Sprintf("case %d: source=%v allow=%v deny=%v -> state=%s blocked=%v by=%s accepted=%v/%s newuse=%+v served=%q", i, src, allow, deny, got.State, got.Blocked, got.BlockedBy, got.Accepted, got.AcceptedCode, got.NewUse, r.Served)
		if refusedURL && wantState == "approved" {
			wantState, wantCode = "unaccepted", CodePolicyViolation
		}
		classes[wantState+"/"+wantCode]++
		switch wantState {
		case "unaccepted":
			if got.Accepted || got.NewUse.Allowed || r.Served != "" || got.AcceptedCode != CodePolicyViolation {
				t.Fatalf("%s\na URL that the tool gateway guard refuses is not accepted and never counts", desc)
			}
		case "approved":
			if got.Blocked || got.State != api.StateApproved || !got.NewUse.Allowed || r.Served != ver {
				t.Fatalf("%s\nan origin that is listed counts", desc)
			}
		default:
			// never counts as approved, whatever its approvals: not served, no new use, not kept
			if !got.Blocked || got.NewUse.Allowed || got.KeepRunning.Allowed || r.Served != "" {
				t.Fatalf("%s\nan origin that is not listed, or is denied, must never count as approved", desc)
			}
			if got.KeepRunning.Code != wantCode {
				t.Fatalf("%s\nthe code is %s", desc, wantCode)
			}
			if wantCode == CodeOriginNotAllowed && (!strings.Contains(got.KeepRunning.Message, "allowedRemoteOrigins") || !strings.Contains(got.KeepRunning.Message, src.scheme+"://"+src.host)) {
				t.Fatalf("%s\nthe message names the origin and the value to set: %q", desc, got.KeepRunning.Message)
			}
		}
	}
	for _, c := range []string{"approved/Accepted", "blocked/Blocked", "blocked/OriginNotAllowed", "unaccepted/PolicyViolation"} {
		if classes[c] < 50 {
			t.Errorf("the class %s occurred %d times", c, classes[c])
		}
	}
}

func TestAnEmptyAllowListMeansNoRemoteServerCounts(t *testing.T) {
	v := remoteVersion("vulndb", "1", "https://mcp.vulndb.example/mcp", 1)
	for _, allow := range [][]string{nil, {}} {
		r := evalServer(ns(api.ModeSelf), Policy{AllowOrigins: allow}, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, other)})
		got := only(t, r)
		if !got.Blocked || got.NewUse.Allowed || r.Served != "" || got.KeepRunning.Code != CodeOriginNotAllowed {
			t.Fatalf("%+v", got)
		}
		if r.Code != CodeBlocked || !strings.Contains(r.Message, "allowedRemoteOrigins") {
			t.Fatalf("the item says why: %s %q", r.Code, r.Message)
		}
	}
}

func TestAnImageSourcedVersionIsNotTouchedByTheOriginAllowList(t *testing.T) {
	s := serverSpec("vulndb", "1", author)
	s.Source = api.ServerSource{Image: &api.ImageSource{Reference: "ghcr.io/example/osv-mcp@sha256:" + strings.Repeat("a", 64), Port: 8080}}
	v := serverVersionSpec(s, 1)
	r := evalServer(ns(api.ModeSelf), Policy{}, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, other)})
	if got := only(t, r); got.Blocked || got.State != api.StateApproved || !got.NewUse.Allowed {
		t.Fatalf("%+v", got)
	}
}

// The deny list wins over the allow-list, and an entry may be on both.
func TestTheDenyListWinsOverTheAllowList(t *testing.T) {
	v := remoteVersion("vulndb", "1", "https://mcp.vulndb.example/mcp", 1)
	pol := Policy{AllowOrigins: []string{"https://mcp.vulndb.example"}, DenyOrigins: []string{"https://mcp.vulndb.example"}}
	got := only(t, evalServer(ns(api.ModeSelf), pol, []Version{v}, []Approval{approval("a", 2, v, api.StateApproved, other)}))
	if !got.Blocked || got.BlockedBy != "origin" || got.KeepRunning.Code != CodeBlocked {
		t.Fatalf("%+v", got)
	}
}

// A profile that pins a server version blocked by the allow-list stops, and says why, as for the deny list.
func TestAProfileOverAnOriginThatIsNotListedStops(t *testing.T) {
	srv := remoteVersion("vulndb", "1", "https://mcp.vulndb.example/mcp", 1)
	sr := evalServer(ns(api.ModeSelf), Policy{}, []Version{srv}, []Approval{approval("a", 2, srv, api.StateApproved, other)})
	pv1 := profileVersion("lookup", "1", author, 10, pin(teamNS, srv))
	item := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolProfileKind, Name: "lookup", Exists: true,
		Versions: []Version{pv1}, Approvals: []Approval{approval("p", 11, pv1, api.StateApproved, other)}, Servers: map[ServerKey]VersionResult{{teamNS, srv.Name}: sr.Versions[0]}})
	v := item.Versions[0]
	if v.KeepRunning.Allowed || v.NewUse.Allowed || item.Served != "" {
		t.Fatalf("%+v %+v", v.KeepRunning, v.NewUse)
	}
	checkCodes(t, item)
}

// An entry that has no normal form, or that is http outside the cluster, is reported with a reason: the loaders refuse the policy.
func TestInvalidOriginEntriesAreReported(t *testing.T) {
	p := Policy{AllowOrigins: []string{"https://ok.example", "https://*.evil.example", "http://plain.example", "http://records.team-a.svc:8080", "http://svc", "ftp://x.example"}}
	got := map[string]string{}
	for _, pp := range InvalidDenyEntries(p) {
		got[pp.Entry] = pp.List
	}
	for _, bad := range []string{"https://*.evil.example", "http://plain.example", "http://svc"} {
		if got[bad] != "allowOrigins" {
			t.Errorf("%q is not reported as an allowOrigins problem: %v", bad, got)
		}
	}
	for _, good := range []string{"https://ok.example", "http://records.team-a.svc:8080"} {
		if _, bad := got[good]; bad {
			t.Errorf("%q is fine", good)
		}
	}
}
