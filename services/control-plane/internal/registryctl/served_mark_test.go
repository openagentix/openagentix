package registryctl

import (
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/kubetest"
)

// ADR 0033 Amendment 8 (issue 467): the status controller tells the gateway controller, for each profile, whether the served version was evaluated in this
// process or rests on the version that the stored status names. A stored served version is a hint: a gateway is never made for it.

func storedServed(e *env, version string) {
	e.t.Helper()
	e.srv.Modify("toolprofiles", team, "lookup", func(o kubetest.Object) {
		o["status"] = map[string]any{"servedVersion": version}
	})
}

func servedMark(e *env) (served string, stored bool) {
	res, pres, stored := e.ctl.ProfileServed(team, "lookup")
	if pres != Present || res == nil {
		e.t.Fatalf("the profile is not present: %v", pres)
	}
	return res.ServedObject, stored
}

// After a restart the stored status names version 1 and the process has no report of its gateway. The version is served on that word and the mark says so.
func TestTheServedVersionThatRestsOnTheStoredStatusIsMarkedStored(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true })
	_, _, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	storedServed(e, "1")
	e.start()
	e.quiet()
	got, stored := servedMark(e)
	if got != v1 {
		t.Fatalf("the served version is %q, want %q (on the stored word)", got, v1)
	}
	if !stored {
		t.Errorf("the served version rests on the stored status and the mark says it was evaluated")
	}
}

// The gateway of the served version reports ready in this process: the version is a fact now, and the mark says so.
func TestTheMarkIsEvaluatedOnceTheGatewayOfTheServedVersionReportedReady(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true })
	_, _, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	storedServed(e, "1")
	e.start()
	e.quiet()
	if _, stored := servedMark(e); !stored {
		t.Fatal("control: the mark is stored before the report")
	}
	k := Key{team, api.ToolProfileKind, "lookup"}
	e.ctl.SetGatewayFacts(k, GatewayFacts{Versions: map[string]VersionGateway{v1: {Name: "tp-lookup-1", Ready: "True"}}})
	e.quiet()
	if got, stored := servedMark(e); got != v1 || stored {
		t.Errorf("after the report: served %q, stored %v, want %q and false", got, stored, v1)
	}
}

// With no stored status a version is served only on a report of its gateway, so what is served was evaluated.
func TestAServedVersionWithNoStoredStatusIsEvaluated(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true })
	_, _, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	e.start()
	e.quiet()
	k := Key{team, api.ToolProfileKind, "lookup"}
	e.ctl.SetGatewayFacts(k, GatewayFacts{Versions: map[string]VersionGateway{v1: {Name: "tp-lookup-1", Ready: "True"}}})
	e.waitStatus("toolprofiles", team, "lookup", func(s map[string]any) bool { return s["servedVersion"] == "1" })
	if got, stored := servedMark(e); got != v1 || stored {
		t.Errorf("served %q, stored %v, want %q and false", got, stored, v1)
	}
}

// The stored version is not the one the logic serves now (the report of another version moved it): the stored word no longer decides anything.
func TestTheMarkIsEvaluatedWhenTheServedVersionIsNotTheStoredOne(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true })
	server, h, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	storedServed(e, "1")
	e.start()
	e.quiet()
	v2 := e.profileVersion(team, "lookup", "2", "alice", [3]string{team, server, h})
	approveProfileVersion(e, team, v2, "ap2")
	k := Key{team, api.ToolProfileKind, "lookup"}
	e.ctl.SetGatewayFacts(k, GatewayFacts{Versions: map[string]VersionGateway{v1: {Name: "tp-lookup-1", Ready: "False"}, v2: {Name: "tp-lookup-2", Ready: "True"}}})
	e.waitStatus("toolprofiles", team, "lookup", func(s map[string]any) bool { return s["servedVersion"] == "2" })
	if got, stored := servedMark(e); got != v2 || stored {
		t.Errorf("served %q, stored %v, want %q and false", got, stored, v2)
	}
}

// No per-profile memory outlives the profile.
func TestTheMemoryOfAProfileIsGoneWithTheProfile(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true })
	_, _, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	storedServed(e, "1")
	e.start()
	e.quiet()
	k := Key{team, api.ToolProfileKind, "lookup"}
	has := func() (bool, bool, bool) {
		e.ctl.mu.Lock()
		defer e.ctl.mu.Unlock()
		_, a := e.ctl.lastServed[k]
		_, b := e.ctl.storedServed[k]
		_, c := e.ctl.profHash[k]
		return a, b, c
	}
	if a, b, c := has(); !a || !b || !c {
		t.Fatalf("control: the memory of the profile is there (lastServed %v, storedServed %v, profHash %v)", a, b, c)
	}
	if err := e.cl.Delete(t.Context(), resourceFor(api.ToolProfileKind), team, "lookup"); err != nil {
		t.Fatal(err)
	}
	until(t, "the memory of the profile is gone", func() bool { a, b, c := has(); return !a && !b && !c })
}

// The gateway controller may ask before the status controller has evaluated the profile in this process (a restart, a busy machine). The mark must not depend
// on which of the two comes first: a served version that rests on the stored status alone is marked stored in both orders, or a gateway is made for a retired
// version.
func TestTheMarkDoesNotDependOnTheStatusControllerHavingEvaluatedTheProfileFirst(t *testing.T) {
	e := newEnv(t, policy(), func(c *Config) { c.GatewayGate = true })
	_, _, v1 := profileScene(e)
	approveProfileVersion(e, team, v1, "ap1")
	storedServed(e, "1")
	e.start()
	e.quiet()
	k := Key{team, api.ToolProfileKind, "lookup"}
	// the state of a process in which the status controller has not come to this profile yet
	e.ctl.mu.Lock()
	delete(e.ctl.lastServed, k)
	delete(e.ctl.storedServed, k)
	e.ctl.gen++
	e.ctl.mu.Unlock()
	got, stored := servedMark(e)
	if got != v1 || !stored {
		t.Errorf("asked before the status controller evaluated the profile: served %q, stored %v, want %q and true", got, stored, v1)
	}
}
