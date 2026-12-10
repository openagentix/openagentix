package gate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/a2a-gate/internal/access"
	"github.com/openagentix/openagentix/services/a2a-gate/internal/auth"
	"github.com/openagentix/openagentix/services/a2a-gate/internal/rules"
)

// ADR 0016: grants of AgentAccess resources reach the gate as files. These tests use the real access source on a directory.

const accessRulesJSON = `{"callers":[
 {"name":"bridge","serviceAccount":{"namespace":"gw","name":"bridge"},"agents":["kagent/assistant"],"userId":{"prefix":"telegram:"},"methods":["SendMessage"]},
 {"name":"console","serviceAccount":{"namespace":"oa","name":"openagentix-console"},"agents":["kagent/assistant"],"userId":{"prefix":"console:"},"methods":["SendMessage"]}
]}`

var (
	tokSmoke   = jwt("smoke", time.Now().Add(time.Hour), "aud")
	tokOther   = jwt("nobody", time.Now().Add(time.Hour), "aud")
	tokConsole = jwt("console", time.Now().Add(time.Hour), "aud")
	tokBridge2 = jwt("bridge", time.Now().Add(time.Hour), "aud")
)

type accessReviewer struct{}

func (accessReviewer) Review(_ context.Context, token, _ string) (string, error) {
	switch token {
	case tokSmoke:
		return "system:serviceaccount:ci:smoke", nil
	case tokOther:
		return "system:serviceaccount:ci:nobody", nil
	case tokConsole:
		return "system:serviceaccount:oa:openagentix-console", nil
	case tokBridge2:
		return "system:serviceaccount:gw:bridge", nil
	}
	return "", auth.ErrUnauthenticated
}

func accessRig(t *testing.T, dir string) (*rig, *access.Source) {
	t.Helper()
	rl, err := rules.Parse([]byte(accessRulesJSON))
	if err != nil {
		t.Fatal(err)
	}
	src := access.NewSource(dir, access.Config{AgentsNamespace: "kagent", CallerNamespaces: []string{"ci", "gw"}, Grantees: []string{"console"}, Chart: rl}, nil)
	src.Reload()
	r := newRig(t, func(o *Options) {
		o.Auth = auth.New(auth.Options{Rules: rl, Access: src, Audience: "aud", Reviewer: accessReviewer{}})
	})
	return r, src
}

func put(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAccessGrantLetsAResourceCallerReachItsAgentOnly(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "smoke.helper", "caller=ci/smoke user=exact:ci:smoke methods=SendMessage")
	r, _ := accessRig(t, dir)
	h := map[string]string{"Content-Type": "application/json"}

	resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, msg("c1"))
	if resp.StatusCode != 200 {
		t.Fatalf("granted agent: %d", resp.StatusCode)
	}
	if got := r.upstreamCalls()[0].Header.Get("X-User-Id"); got != "ci:smoke" {
		t.Fatalf("the gate sets the user id of the grant, got %q", got)
	}
	if resp, _ := r.do("POST", "/agents/kagent/assistant", tokSmoke, h, msg("c1")); resp.StatusCode != 403 {
		t.Fatalf("an agent without a grant: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, map[string]string{"Content-Type": "application/json", "X-User-Id": "ci:other"}, msg("c1")); resp.StatusCode != 403 {
		t.Fatalf("another user id: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokOther, h, msg("c1")); resp.StatusCode != 403 {
		t.Fatalf("an identity with no grant: %d", resp.StatusCode)
	}
	cancelBody := `{"jsonrpc":"2.0","id":"1","method":"CancelTask","params":{"id":"t1"}}`
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, cancelBody); resp.StatusCode != 403 {
		t.Fatalf("a method the grant does not list: %d", resp.StatusCode)
	}
	reasons := map[string]string{}
	for i, l := range r.auditLines() {
		reasons[strings.Join([]string{string(rune('a' + i))}, "")], _ = l["reason"].(string)
	}
	lines := r.auditLines()
	if lines[0]["access"] != "kagent/smoke" || lines[0]["caller"] != "serviceaccount:ci/smoke" {
		t.Fatalf("the audit line names the AgentAccess and the identity: %v", lines[0])
	}
	if lines[1]["reason"] != "agent" || lines[3]["reason"] != "unknown_caller" || lines[2]["reason"] != "user_id" || lines[4]["reason"] != "method" {
		t.Fatalf("reasons: %v", lines)
	}
	if _, has := lines[1]["access"]; has {
		t.Fatalf("a refused request has no access field: %v", lines[1])
	}
	if strings.Contains(r.audit.String(), canary) {
		t.Fatal("the audit never holds message text")
	}
}

func TestAccessResourceCallerHasNoMemoryAndTheBodyIsNotRead(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "smoke.helper", "caller=ci/smoke user=exact:ci:smoke methods=SendMessage")
	r, _ := accessRig(t, dir)
	resp, _ := r.do("POST", "/kagent.runtime.v1.MemoryService/List", tokSmoke, map[string]string{"Content-Type": "application/grpc-web+proto"}, "x")
	if resp.StatusCode != 403 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if l := r.auditLines()[0]; l["reason"] != "memory" {
		t.Fatalf("%v", l)
	}
	if len(r.upstreamCalls()) != 0 {
		t.Fatal("nothing may reach the upstream")
	}
}

func TestAccessChartRuleWinsForAServiceAccountItNames(t *testing.T) {
	dir := t.TempDir()
	// the bridge is named by a chart rule: a grant for it (even in an allowed namespace) is never used
	put(t, dir, "sneak.helper", "caller=gw/bridge user=prefix:telegram: methods=SendMessage")
	r, src := accessRig(t, dir)
	if src.Identity("gw", "bridge") != nil {
		t.Fatal("a grant for a chart ServiceAccount must be ignored")
	}
	h := map[string]string{"Content-Type": "application/json", "X-User-Id": "telegram:1"}
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokBridge2, h, msg("c1")); resp.StatusCode != 403 {
		t.Fatalf("the bridge keeps its chart rule only: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/agents/kagent/assistant", tokBridge2, h, msg("c1")); resp.StatusCode != 200 {
		t.Fatalf("chart rule still works: %d", resp.StatusCode)
	}
	if _, has := r.auditLines()[1]["access"]; has {
		t.Fatal("a chart rule leaves the audit line as it was")
	}
}

func TestAccessGranteeConsoleGainsAgentsAndKeepsItsChartRule(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "playground.mine", "caller=oa/openagentix-console user=prefix:console: methods=SendMessage")
	r, _ := accessRig(t, dir)
	h := map[string]string{"Content-Type": "application/json", "X-User-Id": "console:s1"}
	if resp, _ := r.do("POST", "/agents/kagent/mine", tokConsole, h, msg("c1")); resp.StatusCode != 200 {
		t.Fatalf("granted agent: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/agents/kagent/assistant", tokConsole, h, msg("c1")); resp.StatusCode != 200 {
		t.Fatalf("chart agent: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/agents/kagent/other", tokConsole, h, msg("c1")); resp.StatusCode != 403 {
		t.Fatalf("an agent with no grant stays refused: %d", resp.StatusCode)
	}
	if resp, _ := r.do("POST", "/agents/kagent/mine", tokConsole, map[string]string{"Content-Type": "application/json", "X-User-Id": "someone"}, msg("c1")); resp.StatusCode != 403 {
		t.Fatalf("the console cannot assert another user id on a granted agent: %d", resp.StatusCode)
	}
	lines := r.auditLines()
	if lines[0]["caller"] != "console" || lines[0]["access"] != "kagent/playground" {
		t.Fatalf("%v", lines[0])
	}
	if _, has := lines[1]["access"]; has {
		t.Fatal("the chart agent is allowed by the chart rule, no access field")
	}
}

func TestAccessRemovedGrantIsRefusedAfterReload(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "smoke.helper", "caller=ci/smoke user=exact:ci:smoke methods=SendMessage")
	r, src := accessRig(t, dir)
	h := map[string]string{"Content-Type": "application/json"}
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, msg("c1")); resp.StatusCode != 200 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if err := os.Remove(filepath.Join(dir, "smoke.helper")); err != nil {
		t.Fatal(err)
	}
	src.Reload()
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, msg("c1")); resp.StatusCode != 403 {
		t.Fatalf("a removed grant must be refused: %d", resp.StatusCode)
	}
}

func TestAccessUnsetBehavesAsBefore(t *testing.T) {
	r := newRig(t, nil)
	resp, _ := r.do("POST", agentPath, tokBridge, map[string]string{"Content-Type": "application/json", "X-User-Id": "telegram:1"}, msg("c1"))
	if resp.StatusCode != 200 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if _, has := r.auditLines()[0]["access"]; has {
		t.Fatal("no access field without the feature")
	}
}
