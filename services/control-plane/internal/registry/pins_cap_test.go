package registry

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// A profile version never permits more than each server version it pins (ADR 0033 Amendment 6, point 8). The oracle is a table of how each pinned server
// was built, not the result of the code under test:
//
//	kind         keep running   usable for a pin (new use)
//	approved     yes            yes
//	deprecated   yes            yes (a pin accepts a Deprecated server version, section 3b)
//	draft        yes            no  (a wait)
//	lapsed       yes            no  (a wait: what runs keeps running)
//	retired      no             no
//	denied       no             no
//	unlisted     no             no  (the origin allow-list)
//	terminating  no             no  (its namespace is being deleted)
type pinKind struct {
	name      string
	keep, use bool
}

var pinKinds = []pinKind{
	{"approved", true, true}, {"deprecated", true, true}, {"draft", true, false}, {"lapsed", true, false},
	{"retired", false, false}, {"denied", false, false}, {"unlisted", false, false}, {"terminating", false, false},
}

// pinnedServer builds and evaluates one server version of the given kind in the namespace ns (teamNS or platformNS).
func pinnedServer(kind, item, namespace string) (Version, VersionResult) {
	sv := serverVersion(item, "1", author, 1)
	n := ns(api.ModeSelf)
	n.Name = namespace
	pol := Policy{AllowOrigins: testAllow}
	var aps []Approval
	known := map[KnownKey]bool{}
	switch kind {
	case "approved":
		aps = []Approval{approval("a", 2, sv, api.StateApproved, other)}
	case "deprecated":
		aps = []Approval{approval("a", 2, sv, api.StateApproved, other), approval("d", 3, sv, api.StateDeprecated, other)}
	case "lapsed":
		known[KnownKey{sv.Kind, sv.Name, hashOf(sv)}] = true
	case "retired":
		aps = []Approval{approval("a", 2, sv, api.StateApproved, other), approval("r", 3, sv, api.StateRetired, other)}
	case "denied":
		aps = []Approval{approval("a", 2, sv, api.StateApproved, other)}
		pol.DenyOrigins = []string{"https://mcp." + item + ".example"}
	case "unlisted":
		aps = []Approval{approval("a", 2, sv, api.StateApproved, other)}
		pol.AllowOrigins = []string{"https://ok.example"}
	case "terminating":
		aps = []Approval{approval("a", 2, sv, api.StateApproved, other)}
		n.Terminating = true
	}
	r := EvaluateItem(ItemInput{Namespace: n, PlatformNamespace: platformNS, Policy: pol, Now: at(1000), Kind: api.ToolServerKind, Name: item, Exists: true,
		Versions: []Version{sv}, Approvals: aps, Known: known})
	return sv, r.Versions[0]
}

func TestAProfileVersionNeverPermitsMoreThanTheLeastOfItsPinnedServerVersions(t *testing.T) {
	rnd := rand.New(rand.NewSource(20270102))
	seen := map[string]int{}
	for i := 0; i < 1500; i++ {
		var pins []api.ProfileServer
		servers := map[ServerKey]VersionResult{}
		wantKeep, wantUse := true, true
		var desc string
		for _, slot := range []struct{ ns, item string }{{teamNS, "vulndb"}, {platformNS, "shared"}} {
			if rnd.Intn(3) == 0 && !(slot.ns == teamNS && len(desc) == 0 && rnd.Intn(2) == 0) && len(pins) > 0 {
				continue
			}
			k := pinKinds[rnd.Intn(len(pinKinds))]
			sv, res := pinnedServer(k.name, slot.item, slot.ns)
			pins = append(pins, pin(slot.ns, sv))
			servers[ServerKey{slot.ns, sv.Name}] = res
			wantKeep, wantUse = wantKeep && k.keep, wantUse && k.use
			desc += slot.ns + "=" + k.name + " "
			seen[slot.ns+"/"+k.name]++
		}
		pv := profileVersion("lookup", "1", author, 10, pins...)
		item := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolProfileKind,
			Name: "lookup", Exists: true, Versions: []Version{pv}, Approvals: []Approval{approval("p", 11, pv, api.StateApproved, other)}, Servers: servers, LoadedNamespaces: []string{platformNS}})
		v := item.Versions[0]
		d := fmt.Sprintf("case %d: pins %s-> keep=%v(%s) new=%v served=%q; want keep=%v use=%v", i, desc, v.KeepRunning.Allowed, v.KeepRunning.Code, v.NewUse.Allowed, item.Served, wantKeep, wantUse)
		if v.KeepRunning.Allowed != wantKeep {
			t.Fatalf("%s\nkeep running is the least of the pins (a wait is not a stop, a stop is not a wait)", d)
		}
		if (v.NewUse.Allowed || item.Served != "") && !(wantKeep && wantUse) {
			t.Fatalf("%s\nnew use and serving are no more than the least of the pins", d)
		}
		ref := Reference{Namespace: teamNS, Name: "lookup"}
		pinned := Reference{Namespace: teamNS, Name: "lookup", Version: "1"}
		base := ResolveInput{PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS, platformNS}, Allow: []string{"*"}, Profile: &item, RunningProfile: &item}
		for _, c := range []struct {
			name     string
			ref, run Reference
			isNew    bool
		}{{"unchanged", ref, ref, false}, {"pinned", pinned, pinned, false}, {"changed", pinned, ref, false}, {"new", ref, ref, true}, {"new pinned", pinned, pinned, true}} {
			in := base
			in.Ref, in.New = c.ref, c.isNew
			in.Running = &Running{Ref: c.run, Profile: "lookup", Version: "1", Hash: hashOf(pv)}
			got := Resolve(in)
			if !wantKeep && !c.isNew && got.Outcome != OutcomeRefused {
				t.Fatalf("%s\n%s: a running agent whose pinned server must stop gets %s %s", d, c.name, got.Outcome, got.Code)
			}
			if !wantKeep && got.Outcome == OutcomeUse || !c.isNew && wantKeep && !wantUse && got.Outcome == OutcomeUse && c.name == "changed" {
				t.Fatalf("%s\n%s: %s %s", d, c.name, got.Outcome, got.Code)
			}
			if c.isNew && got.Outcome == OutcomeUse && !(wantKeep && wantUse) {
				t.Fatalf("%s\n%s: a new agent gets Use though a pinned server version does not permit it", d, c.name)
			}
		}
	}
	for _, s := range []string{"platform/terminating", "platform/retired", "team-a/denied", "team-a/unlisted", "platform/lapsed", "team-a/draft"} {
		if seen[s] < 30 {
			t.Errorf("class %s: %d", s, seen[s])
		}
	}
}
