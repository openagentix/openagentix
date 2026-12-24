package gate

import (
	"context"
	"encoding/json"
	"net/http"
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
	src := access.NewSource(dir, access.Config{AgentsNamespace: "kagent", CallerNamespaces: []string{"ci", "gw"}, Grantees: []string{"console"}, AllowedMethods: access.KnownMethods, Chart: rl}, nil)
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
	put(t, dir, "smoke.helper", "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage")
	r, _ := accessRig(t, dir)
	h := map[string]string{"Content-Type": "application/json"}

	resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, msg("c1"))
	if resp.StatusCode != 200 {
		t.Fatalf("granted agent: %d", resp.StatusCode)
	}
	if got := upstreamUser(t, r.upstreamCalls()[0].Header); got != "access:ci:smoke:ci:smoke" {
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
	put(t, dir, "smoke.helper", "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage")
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
	put(t, dir, "sneak.helper", "caller=gw/bridge user=prefix:access:gw:bridge:telegram: methods=SendMessage")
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
	put(t, dir, "smoke.helper", "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage")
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

// ---- a grant meets the conversation binding and the per-caller cap (ADR 0016 with ADR 0006 Amendment 3 and the per-caller cap) ----

var tokSmoke2 = jwt("smoke2", time.Now().Add(time.Hour), "aud")

type accessReviewer2 struct{ accessReviewer }

func (a accessReviewer2) Review(ctx context.Context, token, aud string) (string, error) {
	if token == tokSmoke2 {
		return "system:serviceaccount:ci:smoke2", nil
	}
	return a.accessReviewer.Review(ctx, token, aud)
}

func accessRig2(t *testing.T, dir string, mut func(*Options)) *rig {
	t.Helper()
	rl, err := rules.Parse([]byte(accessRulesJSON))
	if err != nil {
		t.Fatal(err)
	}
	src := access.NewSource(dir, access.Config{AgentsNamespace: "kagent", CallerNamespaces: []string{"ci", "gw"}, Grantees: []string{"console"}, AllowedMethods: access.KnownMethods, Chart: rl}, nil)
	src.Reload()
	return newRig(t, func(o *Options) {
		o.Auth = auth.New(auth.Options{Rules: rl, Access: src, Audience: "aud", Reviewer: accessReviewer2{}})
		if mut != nil {
			mut(o)
		}
	})
}

func upstreamContext(t *testing.T, r *rig, i int) string {
	t.Helper()
	var b struct {
		Params struct {
			Message struct {
				ContextID string `json:"contextId"`
			} `json:"message"`
		} `json:"params"`
	}
	if err := json.Unmarshal(r.upstreamCalls()[i].Body, &b); err != nil {
		t.Fatal(err)
	}
	return b.Params.Message.ContextID
}

func TestAccessGrantedCallerGetsTheConversationBinding(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "one.helper", "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage")
	put(t, dir, "two.helper", "caller=ci/smoke2 user=exact:access:ci:smoke2:ci:smoke2 methods=SendMessage")
	r := accessRig2(t, dir, nil)
	k := newKagentFake()
	r.handle = func(w http.ResponseWriter, req *http.Request) {
		c := r.upstreamCalls()
		k.handle(w, req, c[len(c)-1].Body)
	}
	h := map[string]string{"Content-Type": "application/json"}
	resp, out := r.do("POST", "/agents/kagent/helper", tokSmoke, h, first(""))
	if resp.StatusCode != 200 {
		t.Fatalf("granted message: %d", resp.StatusCode)
	}
	clientID := answerContext(t, string(out))
	if runtimeID := upstreamContext(t, r, 0); runtimeID != "" {
		t.Fatalf("a message that starts a conversation carries no id upstream: %q", runtimeID)
	}
	// the same identity continues it; the runtime sees its own id, not the client's
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, first(clientID)); resp.StatusCode != 200 {
		t.Fatalf("the owner continues its conversation: %d", resp.StatusCode)
	}
	if got := upstreamContext(t, r, 1); got == "" || got == clientID {
		t.Fatalf("the runtime must see its own id, not the client's: %q", got)
	}
	// another granted identity cannot continue it
	n := len(r.upstreamCalls())
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke2, h, first(clientID)); resp.StatusCode != 403 || resp.Header.Get(ReasonHeader) != "context" {
		t.Fatalf("another identity continued a conversation of a grant: %d %q", resp.StatusCode, resp.Header.Get(ReasonHeader))
	}
	if len(r.upstreamCalls()) != n {
		t.Fatal("a foreign conversation id reached the runtime")
	}
	// task ids are off for a grant, as for a chart rule
	body := `{"jsonrpc":"2.0","id":"1","method":"SendMessage","params":{"message":{"messageId":"m","taskId":"t-1","parts":[]}}}`
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, body); resp.StatusCode != 403 {
		t.Fatalf("a grant must not carry a task id: %d", resp.StatusCode)
	}
	if len(r.upstreamCalls()) != n {
		t.Fatal("a message with a task id reached the runtime")
	}
}

func TestAccessGrantedCallerHasItsOwnInFlightCap(t *testing.T) {
	dir := t.TempDir()
	put(t, dir, "one.helper", "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage")
	put(t, dir, "two.helper", "caller=ci/smoke2 user=exact:access:ci:smoke2:ci:smoke2 methods=SendMessage")
	r := accessRig2(t, dir, func(o *Options) { o.MaxInFlight = 4 }) // a grant has no maxInFlight: three of the four, as a chart caller without one
	release := holdUpstream(r)
	defer release()
	done := make(chan int, 4)
	h := map[string]string{"Content-Type": "application/json"}
	for i := 0; i < 3; i++ {
		go func() {
			resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, msg("c"))
			done <- resp.StatusCode
		}()
	}
	waitUpstream(t, r, 3)
	if resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke, h, msg("c")); resp.StatusCode != 429 {
		t.Fatalf("the fourth request of a granted caller: %d, want 429", resp.StatusCode)
	}
	go func() {
		resp, _ := r.do("POST", "/agents/kagent/helper", tokSmoke2, h, msg("c"))
		done <- resp.StatusCode
	}()
	waitUpstream(t, r, 4) // another granted identity has its own pool and the last shared slot
	release()
	for i := 0; i < 4; i++ {
		if st := <-done; st != 200 {
			t.Errorf("held request ended with %d", st)
		}
	}
}
