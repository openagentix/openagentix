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
		Policy: Policy{DenyOrigins: []string{"https://mcp.s7.example"}, GitOps: []string{saPublisher, saApprover}}}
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
	item := ItemInput{Namespace: in.Namespace, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "s0", Exists: true, Versions: in.Versions, Approvals: in.Approvals}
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
		return ItemInput{Namespace: in.Namespace, PlatformNamespace: platformNS, Kind: api.ToolServerKind, Name: "s0", Exists: true, Versions: in.Versions, Approvals: in.Approvals}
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
