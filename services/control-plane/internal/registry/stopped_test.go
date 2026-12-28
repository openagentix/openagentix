package registry

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// While the namespace is terminating, or its phase could not be read, a version the caller saw stopped in this run is never brought back to a
// yes, whatever approvals are left (ADR 0033 Amendment 6, point 6). When the phase is read and the namespace is not terminating, the approvals decide
// (a break-glass deletion of a Retired approval is an authority). The oracle is a table of what the scene contains, not the logic.
func TestAStoppedVersionIsNeverBroughtBackWhileTheNamespaceIsTerminatingOrUnknown(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261228))
	counts := map[string]int{}
	for i := 0; i < 2000; i++ {
		v := serverVersion("vulndb", "1", author, 1)
		var aps []Approval
		has := map[string]bool{}
		// the approvals that are left after the Retired one was deleted
		if rnd.Intn(3) != 0 {
			aps = append(aps, approval("a", 2, v, api.StateApproved, other))
			has["approved"] = true
		}
		if rnd.Intn(3) == 0 {
			aps = append(aps, approval("d", 3, v, api.StateDeprecated, other))
			has["deprecated"] = true
		}
		// what this run saw: nothing, Retired or Deprecated
		mem := []string{"", api.StateRetired, api.StateDeprecated}[rnd.Intn(3)]
		stopped := map[KnownKey]string{}
		if mem != "" {
			stopped[KnownKey{v.Kind, v.Name, hashOf(v)}] = mem
		}
		known := map[KnownKey]bool{}
		if rnd.Intn(2) == 0 {
			known[KnownKey{v.Kind, v.Name, hashOf(v)}] = true
		}
		n := ns(api.ModeSelf)
		phase := []string{"terminating", "unknown", "active"}[rnd.Intn(3)]
		n.Terminating, n.TerminatingUnknown = phase == "terminating", phase == "unknown"
		r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
			Versions: []Version{v}, Approvals: aps, Known: known, Stopped: stopped})
		checkCodes(t, r)
		got := r.Versions[0]
		desc := fmt.Sprintf("case %d: phase=%s memory=%q has=%v known=%v -> %s/%s served=%q", i, phase, mem, has, len(known) > 0, got.State, got.StateCode, r.Served)
		counts[phase]++
		// the approvals decide: the oracle is the table of the scene
		var want string
		switch {
		case has["deprecated"] && has["approved"]:
			want = api.StateDeprecated
		case has["approved"]:
			want = api.StateApproved
		case known[KnownKey{v.Kind, v.Name, hashOf(v)}]:
			want = api.StateLapsed
			if phase == "terminating" {
				want = api.StateDraft // reported as NamespaceTerminating
			}
		default:
			want = api.StateDraft
		}
		rank := map[string]int{api.StateRetired: 2, api.StateDeprecated: 1}
		if phase != "active" && rank[mem] > rank[want] {
			// no state moves to a more permissive one while the namespace is terminating or its phase is unknown
			counts["held-"+mem]++
			want = mem
			if got.NewUse.Allowed {
				t.Fatalf("%s\na held stop gives no new use", desc)
			}
			if mem == api.StateRetired && (got.KeepRunning.Allowed || r.Served != "") {
				t.Fatalf("%s\na held Retired stops what runs and serves nothing", desc)
			}
		}
		if got.State != want {
			t.Fatalf("%s\nwant %s", desc, want)
		}
		if phase == "terminating" && want == api.StateDraft && known[KnownKey{v.Kind, v.Name, hashOf(v)}] && got.StateCode != CodeNamespaceTerminating {
			t.Fatalf("%s\nthe state of a terminating namespace is NamespaceTerminating, not Lapsed", desc)
		}
	}
	for _, c := range []string{"terminating", "unknown", "active", "held-Retired", "held-Deprecated"} {
		if counts[c] < 100 {
			t.Errorf("class %s: %d", c, counts[c])
		}
	}
}

// A real Retired approval still decides, and the memory never makes a stop weaker or a yes.
func TestTheStopMemoryOnlyEverSaysNo(t *testing.T) {
	v := serverVersion("vulndb", "1", author, 1)
	stopped := map[KnownKey]string{{v.Kind, v.Name, hashOf(v)}: api.StateRetired}
	n := ns(api.ModeSelf)
	n.TerminatingUnknown = true
	// another content with the same name is not the stopped one
	v2 := serverVersion("vulndb", "1", author, 1)
	v2.Spec = mustJSON(func() api.ToolServerVersionSpec {
		s := serverSpec("vulndb", "1", author)
		s.Tools = s.Tools[:1]
		return s
	}())
	r := EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{v2}, Approvals: []Approval{approval("a", 2, v2, api.StateApproved, other)}, Stopped: stopped})
	if got := r.Versions[0]; got.State != api.StateApproved {
		t.Fatalf("the memory names a hash: other content is not held: %+v", got)
	}
	// nothing in the memory and no flags: unchanged
	r = EvaluateItem(ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
		Versions: []Version{v}, Approvals: []Approval{approval("a", 2, v, api.StateApproved, other)}})
	if got := r.Versions[0]; got.State != api.StateApproved {
		t.Fatalf("%+v", got)
	}
}
