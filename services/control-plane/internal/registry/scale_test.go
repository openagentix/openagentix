package registry

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// scaleInput builds one namespace: server items with versionsPer versions each, profile items with profVersionsPer versions
// each (each pinning a server version), and about approvalsPer approvals for every version.
func scaleInput(serverItems, versionsPer, profileItems, profVersionsPer int, approvalsPer float64) NamespaceInput {
	r := rand.New(rand.NewSource(1))
	in := NamespaceInput{Namespace: ns(api.ModeTwoPerson), PlatformNamespace: platformNS, Now: at(100000),
		Policy: Policy{AllowOrigins: scaleAllow, DenyOrigins: []string{"https://mcp.s7.example"}, GitOps: []string{saPublisher, saApprover}}}
	var servers []Version
	addApprovals := func(v Version) {
		n := int(approvalsPer)
		if r.Float64() < approvalsPer-float64(n) {
			n++
		}
		for i := 0; i < n; i++ {
			state := api.StateApproved
			switch r.Intn(12) {
			case 0:
				state = api.StateDeprecated
			case 1:
				state = api.StateRetired
			}
			user := []string{other, "user:third", author}[r.Intn(3)]
			in.Approvals = append(in.Approvals, approval(fmt.Sprintf("%s-%d", v.Name, i), 1+r.Intn(100), v, state, user))
		}
	}
	for s := 0; s < serverItems; s++ {
		item := fmt.Sprintf("s%d", s)
		in.ToolServers = append(in.ToolServers, Item{Name: item})
		for k := 0; k < versionsPer; k++ {
			v := serverVersion(item, fmt.Sprint(k), author, k)
			servers = append(servers, v)
			in.Versions = append(in.Versions, v)
			addApprovals(v)
		}
	}
	for p := 0; p < profileItems; p++ {
		item := fmt.Sprintf("p%d", p)
		in.ToolProfiles = append(in.ToolProfiles, Item{Name: item})
		for k := 0; k < profVersionsPer; k++ {
			v := profileVersion(item, fmt.Sprint(k), author, k, pin(teamNS, servers[r.Intn(len(servers))]))
			in.Versions = append(in.Versions, v)
			addApprovals(v)
		}
	}
	return in
}

// ADR 0033 section 7, per namespace: 1,000 servers with 10 versions, 2,000 profiles with 5 versions, 50,000 approvals.
func adrScale() NamespaceInput { return scaleInput(1000, 10, 2000, 5, 2.5) }

func BenchmarkEvaluateNamespaceAtTheADRTargets(b *testing.B) {
	in := adrScale()
	b.Logf("%d versions, %d approvals", len(in.Versions), len(in.Approvals))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EvaluateNamespace(in)
	}
}

func BenchmarkEvaluateItemWithTenVersions(b *testing.B) {
	in := scaleInput(1, 10, 0, 0, 3)
	item := ItemInput{Policy: Policy{AllowOrigins: scaleAllow}, Namespace: in.Namespace, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "s0", Exists: true, Versions: in.Versions, Approvals: in.Approvals}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = EvaluateItem(item)
	}
}

func BenchmarkResolve(b *testing.B) {
	in := scaleInput(1, 10, 1, 10, 3)
	res := EvaluateNamespace(in)
	ri := ResolveInput{Ref: Reference{Namespace: teamNS, Name: "p0"}, PlatformNamespace: platformNS, ServedNamespaces: []string{teamNS}, Allow: []string{"*"}, Profile: &res.ToolProfiles[0], New: true}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = Resolve(ri)
	}
}

func best(runs int, f func()) time.Duration {
	var d []time.Duration
	for i := 0; i < runs; i++ {
		t0 := time.Now()
		f()
		d = append(d, time.Since(t0))
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	return d[0]
}

// A linear algorithm takes about ten times as long for ten times the objects, a quadratic one a hundred times.
func TestEvaluationTimeGrowsLinearlyWithTheNumberOfObjects(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	small := scaleInput(100, 10, 200, 5, 2.5)
	large := scaleInput(1000, 10, 2000, 5, 2.5)
	if len(large.Versions) != 10*len(small.Versions) || len(large.Approvals) < 9*len(small.Approvals) {
		t.Fatalf("the inputs are not 10x: %d/%d versions, %d/%d approvals", len(large.Versions), len(small.Versions), len(large.Approvals), len(small.Approvals))
	}
	EvaluateNamespace(small) // warm up
	ts := best(5, func() { EvaluateNamespace(small) })
	tl := best(3, func() { EvaluateNamespace(large) })
	ratio := float64(tl) / float64(ts)
	t.Logf("small %v, large %v, ratio %.1f for 10x the objects", ts, tl, ratio)
	if ratio > 25 {
		t.Fatalf("10x the objects took %.1fx as long: not linear", ratio)
	}
}

// one item with many versions and approvals is linear as well (it must not be quadratic in the versions of an item)
func TestOneItemWithManyVersionsIsLinearToo(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	mk := func(n int) ItemInput {
		in := scaleInput(1, n, 0, 0, 2)
		return ItemInput{Policy: Policy{AllowOrigins: scaleAllow}, Namespace: in.Namespace, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "s0", Exists: true, Versions: in.Versions, Approvals: in.Approvals}
	}
	a, b := mk(500), mk(5000)
	EvaluateItem(a)
	ta := best(5, func() { EvaluateItem(a) })
	tb := best(3, func() { EvaluateItem(b) })
	ratio := float64(tb) / float64(ta)
	t.Logf("500 versions %v, 5000 versions %v, ratio %.1f", ta, tb, ratio)
	if ratio > 25 {
		t.Fatalf("not linear: %.1fx", ratio)
	}
}

// maxProfiles builds n profile versions at the size the schema allows: 16 pins, 256 tools in total, over 16 server versions of 256 tools each.
func maxProfiles(n int) NamespaceInput {
	in := NamespaceInput{Policy: Policy{AllowOrigins: scaleAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS}
	tools := make([]api.ToolEntry, 256)
	names := make([]string, 256)
	for i := range tools {
		tools[i] = api.ToolEntry{Name: fmt.Sprintf("t%03d", i), Effect: api.EffectRead}
		names[i] = tools[i].Name
	}
	var pins []api.ProfileServer
	for i := 0; i < 16; i++ {
		spec := serverSpec(fmt.Sprintf("s%d", i), "1", author)
		spec.Tools = tools
		v := serverVersionSpec(spec, 0)
		in.ToolServers = append(in.ToolServers, Item{Name: spec.ToolServer})
		in.Versions = append(in.Versions, v)
		in.Approvals = append(in.Approvals, approval(fmt.Sprintf("s%d", i), 1, v, api.StateApproved, author))
		pins = append(pins, pin(teamNS, v, names[:16]...)) // 16 x 16 = 256 tools in total
	}
	for i := 0; i < n; i++ {
		p := profileVersion(fmt.Sprintf("p%d", i), "1", author, 2, pins...)
		in.ToolProfiles = append(in.ToolProfiles, Item{Name: fmt.Sprintf("p%d", i)})
		in.Versions = append(in.Versions, p)
		in.Approvals = append(in.Approvals, approval(fmt.Sprintf("p%d", i), 3, p, api.StateApproved, author))
	}
	return in
}

func BenchmarkEvaluateNamespaceWith10000ProfilesAtTheSchemaMaximum(b *testing.B) {
	in := maxProfiles(10000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r := EvaluateNamespace(in)
		if r.ToolProfiles[0].Served != "1" {
			b.Fatal("not served")
		}
	}
}

func TestProfilesAtTheSchemaMaximumGrowLinearly(t *testing.T) {
	if testing.Short() {
		t.Skip("scale test")
	}
	small, large := maxProfiles(200), maxProfiles(2000)
	if r := EvaluateNamespace(small); r.ToolProfiles[0].Served != "1" || len(r.ToolProfiles[0].Versions[0].Pins) != 16 {
		t.Fatal("the profiles must be servable, or the test measures nothing")
	}
	ts := best(4, func() { EvaluateNamespace(small) })
	tl := best(3, func() { EvaluateNamespace(large) })
	ratio := float64(tl) / float64(ts)
	t.Logf("200 profiles %v, 2000 profiles %v, ratio %.1f", ts, tl, ratio)
	if ratio > 25 {
		t.Fatalf("10x the profiles took %.1fx as long", ratio)
	}
}

// allocsPerVersion is the number of allocations of one pass over a namespace of n approved server versions of one item, per version.
func allocsPerVersion(n int) float64 {
	in := NamespaceInput{Policy: Policy{AllowOrigins: scaleAllow}, Namespace: ns(api.ModeSelf), PlatformNamespace: platformNS, ToolServers: []Item{{Name: "vulndb"}}}
	for i := 0; i < n; i++ {
		v := serverVersion("vulndb", fmt.Sprint(i), author, i)
		in.Versions = append(in.Versions, v)
		in.Approvals = append(in.Approvals, approval(fmt.Sprintf("a%d", i), i, v, api.StateApproved, author))
	}
	return testing.AllocsPerRun(2, func() { EvaluateNamespace(in) }) / float64(n)
}

// The count is not a timing: it does not depend on the load of the machine. One version is read once, and the cost per version
// does not grow with the number of versions.
func TestAllocationsPerVersionAreFlat(t *testing.T) {
	a, b := allocsPerVersion(100), allocsPerVersion(1000)
	t.Logf("allocations per version: %.0f at 100 versions, %.0f at 1000 versions", a, b)
	if b > 400 { // 440 when each version was read twice
		t.Fatalf("a version is read more than once: %.0f allocations per version", b)
	}
	if b > a*1.15 {
		t.Fatalf("the cost per version grows: %.0f then %.0f", a, b)
	}
}

// scaleAllow lists the origins of the generated servers (https://mcp.sN.example), on top of the ones the other tests use.
var scaleAllow = func() []string {
	out := append([]string(nil), testAllow...)
	for i := 0; i < 3000; i++ {
		out = append(out, fmt.Sprintf("https://mcp.s%d.example", i))
	}
	return out
}()
