package registry

import (
	"fmt"
	"math/rand"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// The memory of stops only ever says no (ADR 0033 Amendment 6, point 6). The oracle compares what is permitted, not the names of states: for every
// generated input, the result with the memory permits no more than the result without it (served, new use, keep running), a remembered Retired is still
// Retired, and a remembered Deprecated never permits more than a Deprecated version does (no served version, no new use). When the namespace is
// terminating (point 8) no version in it permits anything, and when the phase is read and the namespace is not terminating the memory changes nothing.
func TestTheStopMemoryNeverPermitsMoreThanTheSameInputWithoutIt(t *testing.T) {
	rnd := rand.New(rand.NewSource(20261228))
	counts := map[string]int{}
	for i := 0; i < 3000; i++ {
		v := serverVersion("vulndb", "1", author, 1)
		var aps []Approval
		has := map[string]bool{}
		if rnd.Intn(3) != 0 {
			aps = append(aps, approval("a", 2, v, api.StateApproved, other))
			has["approved"] = true
		}
		if rnd.Intn(3) == 0 {
			aps = append(aps, approval("d", 3, v, api.StateDeprecated, other))
			has["deprecated"] = true
		}
		if rnd.Intn(8) == 0 {
			aps = append(aps, approval("r", 4, v, api.StateRetired, other))
			has["retired"] = true
		}
		key := KnownKey{v.Kind, v.Name, hashOf(v)}
		mem := []string{"", api.StateRetired, api.StateDeprecated}[rnd.Intn(3)]
		stopped := map[KnownKey]string{}
		if mem != "" {
			stopped[key] = mem
		}
		known := map[KnownKey]bool{}
		if rnd.Intn(2) == 0 {
			known[key] = true
		}
		n := ns(api.ModeSelf)
		phase := []string{"terminating", "unknown", "active"}[rnd.Intn(3)]
		n.Terminating, n.TerminatingUnknown = phase == "terminating", phase == "unknown"
		in := ItemInput{Policy: Policy{AllowOrigins: testAllow}, Namespace: n, PlatformNamespace: platformNS, Now: at(1000), Kind: api.ToolServerKind, Name: "vulndb", Exists: true,
			Versions: []Version{v}, Approvals: aps, Known: known}
		without := EvaluateItem(in)
		in.Stopped = stopped
		with := EvaluateItem(in)
		checkCodes(t, with)
		w, wo := with.Versions[0], without.Versions[0]
		desc := fmt.Sprintf("case %d: phase=%s memory=%q has=%v known=%v: with %s/%s served=%q, without %s/%s served=%q", i, phase, mem, has, len(known) > 0, w.State, w.StateCode, with.Served, wo.State, wo.StateCode, without.Served)
		counts[phase]++
		if (with.Served != "" && without.Served == "") || (w.NewUse.Allowed && !wo.NewUse.Allowed) || (w.KeepRunning.Allowed && !wo.KeepRunning.Allowed) {
			t.Fatalf("%s\nthe memory permits more than the same input without it", desc)
		}
		if wo.State == api.StateRetired && w.State != api.StateRetired {
			t.Fatalf("%s\na Retired is never relabelled", desc)
		}
		if phase == "terminating" && w.State != api.StateRetired && (with.Served != "" || w.NewUse.Allowed || w.KeepRunning.Allowed) {
			t.Fatalf("%s\na terminating namespace permits nothing", desc)
		}
		switch {
		case phase == "active" && (w.State != wo.State || with.Served != without.Served):
			t.Fatalf("%s\nwith the phase read and not terminating the memory changes nothing", desc)
		case phase != "active" && mem == api.StateRetired && w.State != api.StateRetired:
			t.Fatalf("%s\na remembered Retired holds", desc)
		}
		if phase == "unknown" && mem == api.StateDeprecated && has["approved"] && !has["retired"] {
			counts["held-Deprecated"]++
			if w.State != api.StateDeprecated || w.NewUse.Allowed {
				t.Fatalf("%s\nan Approved version remembered as Deprecated is held as Deprecated", desc)
			}
		}
		if phase == "unknown" && mem == api.StateRetired && !has["retired"] {
			counts["held-Retired"]++
		}
	}
	for _, c := range []string{"terminating", "unknown", "active", "held-Retired", "held-Deprecated"} {
		if counts[c] < 50 {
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

// One level up: Resolve with a memory never returns Use of a version that Resolve on the same input without the memory would not, and a running agent
// whose version the memory holds is stopped at least as hard.
func TestResolveWithTheMemoryNeverUsesWhatItWouldNotWithout(t *testing.T) {
	rnd := rand.New(rand.NewSource(20270101))
	states := []string{"approved", "draft", "lapsed", "deprecated", "retired"}
	for i := 0; i < 1500; i++ {
		var specs []vspec
		for k, ver := range []string{"1", "2", "3", "4", "5"} {
			if rnd.Intn(4) != 0 {
				pins := []string{"team", "team", "platRetired", "platDenied", "platTerminating", "teamUnlisted", "retiredServer", "deniedServer", "far"}
				specs = append(specs, vspec{ver: ver, created: 10 + k*5, state: states[rnd.Intn(len(states))], pin: pins[rnd.Intn(len(pins))]})
			}
		}
		if len(specs) == 0 {
			continue
		}
		stopped := map[string]string{}
		for _, sp := range specs {
			stopped[sp.ver] = []string{"", api.StateRetired, api.StateDeprecated}[rnd.Intn(3)]
		}
		known := rnd.Intn(2) == 0
		opt := sceneOpt{unknown: rnd.Intn(3) != 0, terminating: rnd.Intn(3) == 0}
		loaded := [][]string{nil, {platformNS}}[rnd.Intn(2)]
		without := buildSceneOpt(t, specs, loaded, api.ModeSelf, known, 0, opt)
		opt.stopped = stopped
		with := buildSceneOpt(t, specs, loaded, api.ModeSelf, known, 0, opt)
		plain := Reference{Namespace: teamNS, Name: "lookup"}
		runVer := specs[rnd.Intn(len(specs))].ver
		mk := func(sc *scene) Resolution {
			return Resolve(ResolveInput{Ref: plain, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &sc.item, RunningProfile: &sc.item,
				Running: &Running{Ref: plain, Profile: "lookup", Version: runVer, Hash: sc.hash(runVer)}})
		}
		a, b := mk(with), mk(without)
		// a stopped agent may move to another version, but only to one that counts without the memory too; what it keeps must be kept without the memory
		switch a.Outcome {
		case OutcomeUse:
			if v := without.item.Version("lookup." + a.Version); v == nil || !counts(v) || !v.KeepRunning.Allowed {
				t.Fatalf("case %d: with the memory Use %s, which does not count without it (%s %s) (specs %+v)", i, a.Version, b.Outcome, b.Version, specs)
			}
		case OutcomeKeep:
			if v := without.item.Version("lookup." + a.Version); v == nil || !v.KeepRunning.Allowed {
				t.Fatalf("case %d: with the memory Keep %s, which must stop without it (%s %s) (specs %+v)", i, a.Version, b.Outcome, b.Version, specs)
			}
		}
		// a new agent: a refusal or a wait, or the exact version that a new use is allowed for without the memory
		na := Resolve(ResolveInput{New: true, Ref: plain, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &with.item})
		if na.Outcome == OutcomeUse {
			if v := without.item.Version("lookup." + na.Version); v == nil || !counts(v) || !v.NewUse.Allowed {
				t.Fatalf("case %d: a new agent gets %s with the memory, and a new use is not allowed for it without it (specs %+v)", i, na.Version, specs)
			}
		}
	}
}
