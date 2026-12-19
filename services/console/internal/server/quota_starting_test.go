package server_test

import (
	"net/http"
	"strings"
	"testing"
)

// Issue #210: right after an install the quota controller has no status for the definitions quota yet, and the API server refuses
// the create with 403 "status unknown for quota". The console says the platform is still starting, with Retry-After.
func TestCreateWhileQuotaStatusUnknownSaysPlatformStarting(t *testing.T) {
	r := newRig(t)
	r.api.override = func(w http.ResponseWriter, q *http.Request) bool {
		if q.Method == http.MethodPost && strings.HasSuffix(q.URL.Path, "/agentdefinitions") {
			return upstreamStatus(403, "Forbidden", "agentdefinitions.openagentix.io \"fresh\" is forbidden: status unknown for quota: openagentix-agentdefinitions "+canary)(w, q)
		}
		return false
	}
	resp, b := r.do(t, "POST", "/api/v1/agents", map[string]any{"name": "fresh", "spec": spec("claude-haiku")})
	if resp.StatusCode != 503 || errCode(t, b) != "platform_starting" {
		t.Fatalf("%s %s", resp.Status, b)
	}
	if resp.Header.Get("Retry-After") != "60" {
		t.Fatalf("Retry-After = %q", resp.Header.Get("Retry-After"))
	}
	if !strings.Contains(string(b), "The platform is still starting. Try again in a minute.") || strings.Contains(string(b), canary) {
		t.Fatalf("message: %s", b)
	}
}
