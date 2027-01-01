package registry

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// The names that status and the tools adapter must agree on (ADR 0033 section 4 and Amendment 7, point 2).
func TestCredentialSecretNameIsBoundToTheOrigin(t *testing.T) {
	sum := sha256.Sum256([]byte("https://mcp.vuln.example"))
	want := "toolserver.team-a.vuln." + hex.EncodeToString(sum[:4])
	got, ok := CredentialSecretName("team-a", "vuln", "https://MCP.vuln.example:443/mcp/v1")
	if !ok || got != want {
		t.Fatalf("got %q %v, want %q (the name hashes the origin in normal form, not the URL)", got, ok, want)
	}
	other, _ := CredentialSecretName("team-a", "vuln", "https://mcp.evil.example/mcp")
	if other == got {
		t.Fatal("another origin must give another Secret name: a team cannot move a credential to a new host")
	}
	if _, ok := CredentialSecretName("team-a", "vuln", "not a url"); ok {
		t.Fatal("a URL with no normal form has no Secret name")
	}
}

func TestNormalOriginAndInsideClusterAreExported(t *testing.T) {
	if o, ok := NormalOrigin("HTTP://X.Team.svc.cluster.local:80/mcp"); !ok || o != "http://x.team.svc.cluster.local" {
		t.Fatalf("NormalOrigin: %q %v", o, ok)
	}
	for in, want := range map[string]bool{
		"http://x.team.svc.cluster.local:8080": true, "http://x.team.svc": true, "https://mcp.example": false,
		"http://svc": false, "http://evil.example:80": false,
	} {
		if got := InsideCluster(in); got != want {
			t.Errorf("InsideCluster(%q) = %v, want %v", in, got, want)
		}
	}
}

// A version that could be served if nothing held it back: the input of the gateway controller to decide what to render.
func TestCouldServeIgnoresOnlyTheHold(t *testing.T) {
	r := &VersionResult{State: api.StateApproved, Accepted: true, KeepRunning: Decision{Allowed: true}}
	if !r.CouldServe() || !servable(r) {
		t.Fatal("an approved, accepted version is servable")
	}
	r.Held = "waits"
	if !r.CouldServe() || servable(r) {
		t.Fatal("a held version could be served but is not served")
	}
	for name, mod := range map[string]func(*VersionResult){
		"draft":   func(x *VersionResult) { x.State = api.StateDraft },
		"lapsed":  func(x *VersionResult) { x.State = api.StateLapsed },
		"retired": func(x *VersionResult) { x.State = api.StateRetired },
		"blocked": func(x *VersionResult) { x.Blocked = true },
		"stop":    func(x *VersionResult) { x.KeepRunning = Decision{} },
		"pin":     func(x *VersionResult) { x.Pins = []PinResult{{OK: false}} },
		"cap":     func(x *VersionResult) { x.BeyondCap = true },
	} {
		x := &VersionResult{State: api.StateApproved, Accepted: true, KeepRunning: Decision{Allowed: true}}
		mod(x)
		if x.CouldServe() {
			t.Errorf("%s: must not be servable", name)
		}
	}
}
