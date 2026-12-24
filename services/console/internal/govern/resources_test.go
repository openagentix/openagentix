package govern_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/govern"
)

// AgentAccess resources (ADR 0016) next to the chart's rules on the Access page, and the agents the console's own rules grant to the Playground.

const accessList = `{"items":[
 {"metadata":{"name":"smoke","creationTimestamp":"2026-12-01T10:00:00Z"},
  "spec":{"caller":{"serviceAccount":{"namespace":"ci","name":"smoke"}},"agents":[{"name":"helper"},{"name":"other"}],"userId":{"exact":"ci:PERSONAL-9"},"methods":["SendMessage","GetTask"]},
  "status":{"caller":"serviceaccount:ci/smoke","agents":["kagent/helper","kagent/other"],"methods":["GetTask","SendMessage"],
   "conditions":[{"type":"Accepted","status":"True","reason":"Accepted"},{"type":"Ready","status":"True","reason":"Ready"}]}},
 {"metadata":{"name":"bad"},
  "spec":{"caller":{"serviceAccount":{"namespace":"prod","name":"x"}},"agents":[{"name":"helper"}],"userId":{"prefix":"x:"},"methods":["SendMessage"]},
  "status":{"caller":"serviceaccount:prod/x","agents":[],"conditions":[{"type":"Accepted","status":"False","reason":"PolicyViolation"},{"type":"Ready","status":"False","reason":"NotAccepted"}]}},
 {"metadata":{"name":"fresh"},
  "spec":{"caller":{"serviceAccount":{"namespace":"ci","name":"fresh"}},"agents":[{"name":"helper"}],"userId":{"fixed":"ci:fresh"},"methods":["SendMessage"]}},
 {"metadata":{"name":"play"},
  "spec":{"caller":{"serviceAccount":{"namespace":"openagentix-system","name":"openagentix-console"}},"agents":[{"name":"mine"}],"userId":{"prefix":"console:"},"methods":["SendMessage"]},
  "status":{"caller":"serviceaccount:openagentix-system/openagentix-console","agents":["kagent/mine"],"methods":["SendMessage"],
   "conditions":[{"type":"Accepted","status":"True","reason":"Accepted"},{"type":"Ready","status":"True","reason":"Ready"}]}},
 {"metadata":{"name":"play-wait"},
  "spec":{"caller":{"serviceAccount":{"namespace":"openagentix-system","name":"openagentix-console"}},"agents":[{"name":"waiting"}],"userId":{"prefix":"console:"},"methods":["SendMessage"]},
  "status":{"caller":"serviceaccount:openagentix-system/openagentix-console","agents":["kagent/waiting"],
   "conditions":[{"type":"Accepted","status":"True","reason":"Accepted"},{"type":"Ready","status":"False","reason":"PublishFailed"}]}},
 {"metadata":{"name":"play-bad"},
  "spec":{"caller":{"serviceAccount":{"namespace":"openagentix-system","name":"openagentix-console"}},"agents":[{"name":"nope"}],"userId":{"prefix":"other:"},"methods":["SendMessage"]},
  "status":{"caller":"serviceaccount:openagentix-system/openagentix-console","agents":[],"conditions":[{"type":"Accepted","status":"False","reason":"PolicyViolation"}]}}
]}`

func twoSources(t *testing.T) (govern.KubeAccess, *[]string) {
	c, paths := kubeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/configmaps/a2a-gate-rules"):
			b, _ := json.Marshal(map[string]any{"data": map[string]string{"rules.json": rules}})
			_, _ = w.Write(b)
		case strings.HasSuffix(r.URL.Path, "/agentaccesses"):
			_, _ = w.Write([]byte(accessList))
		default:
			w.WriteHeader(404)
		}
	})
	return govern.KubeAccess{C: c, Namespace: "openagentix-governance", AgentsNamespace: "kagent"}, paths
}

func TestAccessPageListsAgentAccessNextToTheChartRules(t *testing.T) {
	k, paths := twoSources(t)
	l, err := k.Access(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]govern.Caller{}
	for _, x := range l.Items {
		by[x.Name] = x
	}
	if len(l.Items) != 5+6 {
		t.Fatalf("%d items", len(l.Items))
	}
	if x := by["smoke"]; x.Source != "resource" || x.Resource != "smoke" || x.State != "ready" || x.ServiceAccount != "ci/smoke" || x.UserIDRule != "exact" ||
		len(x.Agents) != 2 || x.Agents[0] != "kagent/helper" || x.Memory || x.Key || strings.Join(x.Methods, ",") != "SendMessage,GetTask" {
		t.Fatalf("%+v", x)
	}
	if x := by["bad"]; x.State != "refused" || x.Reason != "PolicyViolation" || len(x.Agents) != 1 || x.Agents[0] != "kagent/helper" {
		t.Fatalf("a refused rule shows what was asked, and why it is refused: %+v", x)
	}
	if x := by["fresh"]; x.State != "pending" || x.Reason != "" {
		t.Fatalf("a rule the controller has not seen yet is pending: %+v", x)
	}
	if x := by["play-wait"]; x.State != "pending" || x.Reason != "PublishFailed" {
		t.Fatalf("%+v", x)
	}
	out, _ := json.Marshal(l)
	for _, bad := range []string{"PERSONAL-9", "ci:fresh", "console:", "x:\""} {
		if strings.Contains(string(out), bad) {
			t.Errorf("the answer holds a user id value %q: %s", bad, out)
		}
	}
	if len(*paths) != 2 || !strings.Contains((*paths)[1], "GET /apis/openagentix.io/v1alpha1/namespaces/kagent/agentaccesses") {
		t.Fatalf("requests: %v", *paths)
	}
}

func TestAccessPageWithoutTheCRDStillShowsTheChartRules(t *testing.T) {
	c, _ := kubeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/agentaccesses") {
			w.WriteHeader(404)
			return
		}
		b, _ := json.Marshal(map[string]any{"data": map[string]string{"rules.json": rules}})
		_, _ = w.Write(b)
	})
	l, err := govern.KubeAccess{C: c, Namespace: "g", AgentsNamespace: "kagent"}.Access(context.Background())
	if err != nil || len(l.Items) != 5 {
		t.Fatalf("%d items, %v", len(l.Items), err)
	}
}

func TestAccessPageSaysWhenTheRulesCannotBeRead(t *testing.T) {
	c, _ := kubeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/agentaccesses") {
			w.WriteHeader(403)
			return
		}
		b, _ := json.Marshal(map[string]any{"data": map[string]string{"rules.json": rules}})
		_, _ = w.Write(b)
	})
	_, err := govern.KubeAccess{C: c, Namespace: "g", AgentsNamespace: "kagent"}.Access(context.Background())
	var ge *govern.Error
	if !asErr(err, &ge) || ge.Status != 502 {
		t.Fatalf("a refused read of the rules is an error, not a silent gap: %v", err)
	}
}

func TestGrantedAgentsAreTheReadyRulesOfTheConsoleOnly(t *testing.T) {
	k, _ := twoSources(t)
	got, err := k.GrantedAgents(context.Background(), "serviceaccount:openagentix-system/openagentix-console")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "kagent/mine" {
		t.Fatalf("only an accepted, ready rule of the console's own identity counts: %v", got)
	}
	none, _ := k.GrantedAgents(context.Background(), "")
	if len(none) != 0 {
		t.Fatalf("no identity, no grant: %v", none)
	}
	noCRD := govern.KubeAccess{}
	if got, err := noCRD.GrantedAgents(context.Background(), "serviceaccount:x/y"); err != nil || len(got) != 0 {
		t.Fatalf("%v %v", got, err)
	}
}

func TestGrantsAreCachedForAMoment(t *testing.T) {
	calls := 0
	c, _ := kubeAgainst(t, func(w http.ResponseWriter, r *http.Request) { calls++; _, _ = w.Write([]byte(accessList)) })
	now := time.Unix(1000, 0)
	g := &govern.GrantCache{Src: govern.KubeAccess{C: c, AgentsNamespace: "kagent"}, Caller: "serviceaccount:openagentix-system/openagentix-console", TTL: 10 * time.Second, Now: func() time.Time { return now }}
	for i := 0; i < 5; i++ {
		if got := g.Agents(context.Background()); len(got) != 1 {
			t.Fatalf("%v", got)
		}
	}
	if calls != 1 {
		t.Fatalf("the API server is asked once per TTL, not once per session request: %d", calls)
	}
	now = now.Add(11 * time.Second)
	g.Agents(context.Background())
	if calls != 2 {
		t.Fatalf("%d", calls)
	}
}

func TestGrantCacheGivesNoGrantWhenTheReadFails(t *testing.T) {
	fail := false
	c, _ := kubeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(500)
			return
		}
		_, _ = w.Write([]byte(accessList))
	})
	now := time.Unix(1000, 0)
	g := &govern.GrantCache{Src: govern.KubeAccess{C: c, AgentsNamespace: "kagent"}, Caller: "serviceaccount:openagentix-system/openagentix-console", TTL: time.Second, Now: func() time.Time { return now }}
	if len(g.Agents(context.Background())) != 1 {
		t.Fatal("setup")
	}
	fail = true
	now = now.Add(5 * time.Second)
	if got := g.Agents(context.Background()); len(got) != 0 {
		t.Fatalf("a failed read must not keep offering a grant that may be gone: %v", got)
	}
}
