package config

import (
	"strings"
	"testing"
	"time"
)

func TestAccessConfig(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{"A2A_GATE_UPSTREAM": "http://x:1", "A2A_GATE_RULES": "/r.json"}
	}
	c, err := Load(env(base()))
	if err != nil || c.AccessDir != "" {
		t.Fatalf("off by default: %+v %v", c, err)
	}
	m := base()
	m["A2A_GATE_ACCESS_DIR"], m["A2A_GATE_ACCESS_AGENTS_NAMESPACE"] = "/access", "kagent"
	m["A2A_GATE_ACCESS_CALLER_NAMESPACES"], m["A2A_GATE_ACCESS_CHART_GRANTEES"] = "ci, teams", "console"
	c, err = Load(env(m))
	if err != nil || c.AccessDir != "/access" || c.AccessAgentsNamespace != "kagent" || strings.Join(c.AccessCallerNamespaces, ",") != "ci,teams" || strings.Join(c.AccessGrantees, ",") != "console" {
		t.Fatalf("%+v %v", c, err)
	}
	if len(c.AccessAllowedMethods) != 0 {
		t.Fatalf("no allowed method unless the operator lists some: %v", c.AccessAllowedMethods)
	}
	m["A2A_GATE_ACCESS_ALLOWED_METHODS"] = "SendMessage, GetTask"
	if c, err = Load(env(m)); err != nil || strings.Join(c.AccessAllowedMethods, ",") != "SendMessage,GetTask" {
		t.Fatalf("%v %v", c.AccessAllowedMethods, err)
	}
	for _, bad := range []string{"SendMessage,SendMessage", "Send Message", "a/b"} {
		m["A2A_GATE_ACCESS_ALLOWED_METHODS"] = bad
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
	// the other access variables change nothing while the directory is unset
	m = base()
	m["A2A_GATE_ACCESS_AGENTS_NAMESPACE"] = "Bad Value"
	if c, err = Load(env(m)); err != nil || c.AccessDir != "" {
		t.Fatalf("%+v %v", c, err)
	}
	bad := map[string]func(map[string]string){
		"no agents namespace":  func(m map[string]string) { delete(m, "A2A_GATE_ACCESS_AGENTS_NAMESPACE") },
		"bad agents namespace": func(m map[string]string) { m["A2A_GATE_ACCESS_AGENTS_NAMESPACE"] = "A.b" },
		"bad caller namespace": func(m map[string]string) { m["A2A_GATE_ACCESS_CALLER_NAMESPACES"] = "ci,Bad_One" },
		"duplicate namespace":  func(m map[string]string) { m["A2A_GATE_ACCESS_CALLER_NAMESPACES"] = "ci,ci" },
		"relative dir":         func(m map[string]string) { m["A2A_GATE_ACCESS_DIR"] = "access" },
	}
	for name, mut := range bad {
		m := base()
		m["A2A_GATE_ACCESS_DIR"], m["A2A_GATE_ACCESS_AGENTS_NAMESPACE"], m["A2A_GATE_ACCESS_CALLER_NAMESPACES"] = "/access", "kagent", "ci"
		mut(m)
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAccessPollConfig(t *testing.T) {
	m := map[string]string{"A2A_GATE_UPSTREAM": "http://x:1", "A2A_GATE_RULES": "/r.json", "A2A_GATE_ACCESS_DIR": "/access",
		"A2A_GATE_ACCESS_AGENTS_NAMESPACE": "kagent", "A2A_GATE_ACCESS_CALLER_NAMESPACES": "ci"}
	c, err := Load(env(m))
	if err != nil || c.AccessPoll != 2*time.Second {
		t.Fatalf("default poll is 2s: %v %v", c.AccessPoll, err)
	}
	m["A2A_GATE_ACCESS_POLL"] = "500ms"
	if c, err = Load(env(m)); err != nil || c.AccessPoll != 500*time.Millisecond {
		t.Fatalf("%v %v", c.AccessPoll, err)
	}
	for _, bad := range []string{"fast", "10ms", "5m", "-1s"} {
		m["A2A_GATE_ACCESS_POLL"] = bad
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%q must be refused (allowed: 200ms to 60s)", bad)
		}
	}
}
