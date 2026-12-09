package config

import (
	"strings"
	"testing"
	"time"
)

func playRealEnv() map[string]string {
	return map[string]string{"CONSOLE_TOKEN_FILE": "/t", "CONSOLE_CATALOG_FILE": "/c", "CONSOLE_POLICY_FILE": "/p", "KUBERNETES_SERVICE_HOST": "10.0.0.1"}
}

func TestPlaygroundIsOffByDefault(t *testing.T) {
	c, err := Load(env(playRealEnv()))
	if err != nil || c.A2AURL != "" || c.A2ATokenFile != "" || c.PlaygroundTimeout != 2*time.Minute {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestPlaygroundSettings(t *testing.T) {
	m := playRealEnv()
	m["CONSOLE_A2A_URL"], m["CONSOLE_A2A_TOKEN_FILE"], m["CONSOLE_PLAYGROUND_TIMEOUT"] = "http://a2a-gate.openagentix-gateway.svc.cluster.local:8080", "/var/run/a2a/token", "90s"
	c, err := Load(env(m))
	if err != nil || c.A2AURL != m["CONSOLE_A2A_URL"] || c.A2ATokenFile != "/var/run/a2a/token" || c.PlaygroundTimeout != 90*time.Second {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestPlaygroundSettingsAreChecked(t *testing.T) {
	bad := []struct {
		name string
		set  map[string]string
		want string
	}{
		{"url without token file", map[string]string{"CONSOLE_A2A_URL": "http://gate:8080"}, "CONSOLE_A2A_TOKEN_FILE"},
		{"token file without url", map[string]string{"CONSOLE_A2A_TOKEN_FILE": "/x"}, "CONSOLE_A2A_URL"},
		{"url with credentials", map[string]string{"CONSOLE_A2A_URL": "http://u:p@gate:8080", "CONSOLE_A2A_TOKEN_FILE": "/x"}, "CONSOLE_A2A_URL"},
		{"url with a path", map[string]string{"CONSOLE_A2A_URL": "http://gate:8080/agents", "CONSOLE_A2A_TOKEN_FILE": "/x"}, "CONSOLE_A2A_URL"},
		{"not http", map[string]string{"CONSOLE_A2A_URL": "ftp://gate", "CONSOLE_A2A_TOKEN_FILE": "/x"}, "CONSOLE_A2A_URL"},
		{"timeout too short", map[string]string{"CONSOLE_A2A_URL": "http://gate", "CONSOLE_A2A_TOKEN_FILE": "/x", "CONSOLE_PLAYGROUND_TIMEOUT": "1s"}, "CONSOLE_PLAYGROUND_TIMEOUT"},
		{"timeout too long", map[string]string{"CONSOLE_A2A_URL": "http://gate", "CONSOLE_A2A_TOKEN_FILE": "/x", "CONSOLE_PLAYGROUND_TIMEOUT": "1h"}, "CONSOLE_PLAYGROUND_TIMEOUT"},
	}
	for _, b := range bad {
		m := playRealEnv()
		for k, v := range b.set {
			m[k] = v
		}
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), b.want) {
			t.Errorf("%s: %v", b.name, err)
		}
	}
}

func TestDemoModeRefusesRealGateSettings(t *testing.T) {
	_, err := Load(env(map[string]string{"CONSOLE_DEV_FAKE": "1", "CONSOLE_A2A_URL": "http://gate:8080", "CONSOLE_A2A_TOKEN_FILE": "/x"}))
	if err == nil || !strings.Contains(err.Error(), "CONSOLE_A2A_URL") {
		t.Fatalf("err = %v", err)
	}
}

func TestPlaygroundAgentsList(t *testing.T) {
	c, err := Load(env(playRealEnv()))
	if err != nil || c.PlaygroundAgents != nil {
		t.Fatalf("not set means unknown (nil), got %+v %v", c.PlaygroundAgents, err)
	}
	m := playRealEnv()
	m["CONSOLE_PLAYGROUND_AGENTS"] = " kagent/assistant, kagent/researcher ,,kagent/assistant"
	c, err = Load(env(m))
	if err != nil || strings.Join(c.PlaygroundAgents, ",") != "kagent/assistant,kagent/researcher" {
		t.Fatalf("%+v %v", c.PlaygroundAgents, err)
	}
	for _, bad := range []string{"assistant", "kagent/Assistant", "kagent/a b", "*", "kagent/*"} {
		m["CONSOLE_PLAYGROUND_AGENTS"] = bad
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "CONSOLE_PLAYGROUND_AGENTS") {
			t.Errorf("%q: want a CONSOLE_PLAYGROUND_AGENTS error, got %v", bad, err)
		}
	}
}

func TestSessionKeyFile(t *testing.T) {
	m := playRealEnv()
	c, err := Load(env(m))
	if err != nil || c.SessionKeyFile != "" {
		t.Fatalf("default: %q %v", c.SessionKeyFile, err)
	}
	m["CONSOLE_SESSION_KEY_FILE"] = " /etc/console/session/key "
	c, err = Load(env(m))
	if err != nil || c.SessionKeyFile != "/etc/console/session/key" {
		t.Fatalf("set: %q %v", c.SessionKeyFile, err)
	}
	m["CONSOLE_SESSION_KEY_FILE"] = "key"
	if _, err = Load(env(m)); err == nil || !strings.Contains(err.Error(), "CONSOLE_SESSION_KEY_FILE") {
		t.Fatalf("relative path: %v", err)
	}
}
