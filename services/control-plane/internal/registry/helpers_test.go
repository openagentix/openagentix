package registry

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry/contenthash"
)

var base = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)

func at(minutes int) time.Time { return base.Add(time.Duration(minutes) * time.Minute) }

const (
	teamNS     = "team-a"
	platformNS = "platform"
	author     = "user:author"
	other      = "user:other"
)

// testAllow is the origin allow-list the tests give to the logic: the origins of the servers they publish (ADR 0033 Amendment 6, point 3).
var testAllow = []string{"https://mcp.vulndb.example", "https://mcp.vuln.example", "https://mcp.shared.example", "https://mcp.oldsrv.example", "https://mcp.other.example",
	"https://mcp.badsrv.example", "https://good.example", "https://other.example", "https://ok.example"}

func ns(mode string) Namespace {
	return Namespace{Name: teamNS, Mode: mode, ApproverContact: "payments platform team"}
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func serverSpec(item, ver, by string) api.ToolServerVersionSpec {
	return api.ToolServerVersionSpec{ToolServer: item, Version: ver, PublishedBy: by,
		Source: api.ServerSource{Remote: &api.RemoteSource{URL: "https://mcp." + item + ".example/mcp", Transport: api.TransportStreamableHTTP}},
		Tools:  []api.ToolEntry{{Name: "query", Effect: api.EffectRead}, {Name: "list", Effect: api.EffectRead}}}
}

func serverVersion(item, ver, by string, created int) Version {
	return Version{Kind: api.ToolServerVersionKind, Name: item + "." + ver, Created: at(created), Spec: mustJSON(serverSpec(item, ver, by))}
}

func serverVersionSpec(spec api.ToolServerVersionSpec, created int) Version {
	return Version{Kind: api.ToolServerVersionKind, Name: spec.ToolServer + "." + spec.Version, Created: at(created), Spec: mustJSON(spec)}
}

func pin(namespace string, sv Version, tools ...string) api.ProfileServer {
	h, err := contenthash.JSON(sv.Spec)
	if err != nil {
		panic(err)
	}
	if len(tools) == 0 {
		tools = []string{"query"}
	}
	return api.ProfileServer{ToolServerVersion: api.ServerVersionRef{Namespace: namespace, Name: sv.Name, Hash: h}, Tools: tools}
}

func profileVersion(item, ver, by string, created int, pins ...api.ProfileServer) Version {
	spec := api.ToolProfileVersionSpec{ToolProfile: item, Version: ver, PublishedBy: by, Servers: pins}
	return Version{Kind: api.ToolProfileVersionKind, Name: item + "." + ver, Created: at(created), Spec: mustJSON(spec)}
}

func hashOf(v Version) string {
	h, err := contenthash.JSON(v.Spec)
	if err != nil {
		panic(err)
	}
	return h
}

func approval(name string, created int, v Version, state, user string) Approval {
	a := Approval{Name: name, Created: at(created)}
	a.Spec.Subject = api.ApprovalSubject{Kind: v.Kind, Name: v.Name}
	a.Spec.State = state
	a.Spec.Approver = api.Approver{User: user}
	a.Spec.Reason = "reviewed"
	if state == api.StateApproved {
		a.Spec.Subject.Hash = hashOf(v)
	}
	return a
}

func platformApproval(name string, created int, v Version, creator string) Approval {
	a := approval(name, created, v, api.StateApproved, "")
	a.Spec.Approver = api.Approver{Platform: &api.PlatformApprover{}}
	a.Creator = creator
	return a
}

// one server item with the given versions and approvals, evaluated in namespace team-a
func evalServer(n Namespace, pol Policy, versions []Version, aps []Approval) ItemResult {
	return EvaluateItem(ItemInput{Namespace: n, PlatformNamespace: platformNS, Policy: pol, Now: at(1000), Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: versions, Approvals: aps})
}

func evalWithKnown(n Namespace, pol Policy, versions []Version, aps []Approval, known ...Version) ItemResult {
	k := map[KnownKey]bool{}
	for _, v := range known {
		k[KnownKey{v.Kind, v.Name, hashOf(v)}] = true
	}
	return EvaluateItem(ItemInput{Namespace: n, PlatformNamespace: platformNS, Policy: pol, Now: at(1000), Kind: api.ToolServerKind, Name: "vulndb", Exists: true, Versions: versions, Approvals: aps, Known: k})
}

func only(t *testing.T, r ItemResult) *VersionResult {
	t.Helper()
	if len(r.Versions) != 1 {
		t.Fatalf("want 1 version, got %d", len(r.Versions))
	}
	checkCodes(t, r)
	return &r.Versions[0]
}

func approvalByName(v *VersionResult, name string) ApprovalResult {
	for _, a := range v.Approvals {
		if a.Name == name {
			return a
		}
	}
	panic("no approval " + name)
}

// every code a result carries is in the table of codes
func checkCodes(t *testing.T, r ItemResult) {
	t.Helper()
	bad := func(where, code string) {
		if code != "" && !codeKnown(code) {
			t.Errorf("%s: code %q is not in Codes", where, code)
		}
	}
	bad("item", r.Code)
	for _, v := range r.Versions {
		bad(v.Name+" state", v.StateCode)
		bad(v.Name+" accepted", v.AcceptedCode)
		bad(v.Name+" newuse", v.NewUse.Code)
		bad(v.Name+" keep", v.KeepRunning.Code)
		for _, a := range v.Approvals {
			bad(a.Name, a.Code)
		}
		for _, p := range v.Pins {
			bad(v.Name+" pin", p.Code)
		}
	}
}

func wantApproval(t *testing.T, v *VersionResult, name string, accepted bool, code string) {
	t.Helper()
	a := approvalByName(v, name)
	if a.Accepted != accepted || a.Code != code {
		t.Fatalf("approval %s: accepted=%v code=%s (%s), want accepted=%v code=%s", name, a.Accepted, a.Code, a.Message, accepted, code)
	}
}

func wantState(t *testing.T, v *VersionResult, state, code string) {
	t.Helper()
	if v.State != state || (code != "" && v.StateCode != code) {
		t.Fatalf("state %s/%s (%s), want %s/%s", v.State, v.StateCode, v.StateMessage, state, code)
	}
}

func names(n int, f func(i int) string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = f(i)
	}
	return out
}

var _ = fmt.Sprintf

func zeroTime() (t time.Time) { return }
