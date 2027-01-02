package registrygw

import (
	"testing"
	"time"
)

func TestTheWaitDoublesFromTheFirstWaitToTheCapAndStays(t *testing.T) {
	first, max := 10*time.Second, 10*time.Minute
	want := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 80 * time.Second, 160 * time.Second, 320 * time.Second, 600 * time.Second, 600 * time.Second}
	for i, w := range want {
		if got := waitAfter(i+1, first, max); got != w {
			t.Errorf("after failure %d: %v, want %v", i+1, got, w)
		}
	}
	if got := waitAfter(1_000_000, first, max); got != max {
		t.Errorf("after a million failures: %v", got)
	}
}

// The count goes on while the inputs of the render are the same and starts again when they change: a version that was edited, or a server version that changed,
// gets its check at once, at the first wait.
func TestTheWaitStartsAgainWhenTheInputsOfTheRenderChange(t *testing.T) {
	now := time.Now()
	first, max := 10*time.Second, 10*time.Minute
	var g gate
	had := false
	for i, w := range []time.Duration{10, 20, 40, 80} {
		g = nextGate(g, had, "render-A", "m", now, first, max)
		had = true
		if g.until.Sub(now) != w*time.Second || g.fails != i+1 {
			t.Fatalf("failure %d of the same render: wait %v, count %d", i+1, g.until.Sub(now), g.fails)
		}
	}
	g = nextGate(g, had, "render-B", "m", now, first, max)
	if g.fails != 1 || g.until.Sub(now) != first {
		t.Errorf("a render with other inputs: wait %v, count %d (want the first wait, count 1)", g.until.Sub(now), g.fails)
	}
}

func TestTheKeyOfARenderCoversTheFingerprintTheProfileHashAndTheServerHashes(t *testing.T) {
	g := Gateway{Hash: "h1", Servers: []GatewayServer{{Hash: "s1"}, {Hash: "s2"}}}
	out := Rendered{Fingerprint: "f1"}
	base := renderKey(g, out)
	for name, f := range map[string]func(*Gateway, *Rendered){
		"fingerprint":  func(_ *Gateway, o *Rendered) { o.Fingerprint = "f2" },
		"profile hash": func(g *Gateway, _ *Rendered) { g.Hash = "h2" },
		"server hash":  func(g *Gateway, _ *Rendered) { g.Servers = []GatewayServer{{Hash: "s1"}, {Hash: "s3"}} },
	} {
		g2, o2 := g, out
		g2.Servers = append([]GatewayServer(nil), g.Servers...)
		f(&g2, &o2)
		if renderKey(g2, o2) == base {
			t.Errorf("a change of the %s does not change the key", name)
		}
	}
}
