package config

import (
	"strings"
	"testing"
)

func TestKnowledgeIsOffByDefault(t *testing.T) {
	c, err := Load(env(playRealEnv()))
	if err != nil || c.KBURL != "" || c.KBTokenFile != "" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestKnowledgeSettings(t *testing.T) {
	m := playRealEnv()
	m["CONSOLE_KB_URL"], m["CONSOLE_KB_TOKEN_FILE"] = "http://kb.openagentix-knowledge.svc.cluster.local:8080", "/var/run/secrets/openagentix/kb-stats/token"
	c, err := Load(env(m))
	if err != nil || c.KBURL != m["CONSOLE_KB_URL"] || c.KBTokenFile != m["CONSOLE_KB_TOKEN_FILE"] {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestKnowledgeSettingsAreChecked(t *testing.T) {
	bad := []struct {
		name string
		set  map[string]string
		want string
	}{
		{"url without token file", map[string]string{"CONSOLE_KB_URL": "http://kb:8080"}, "CONSOLE_KB_TOKEN_FILE"},
		{"token file without url", map[string]string{"CONSOLE_KB_TOKEN_FILE": "/x"}, "CONSOLE_KB_URL"},
		{"url with credentials", map[string]string{"CONSOLE_KB_URL": "http://u:p@kb:8080", "CONSOLE_KB_TOKEN_FILE": "/x"}, "CONSOLE_KB_URL"},
		{"url with a path", map[string]string{"CONSOLE_KB_URL": "http://kb:8080/v1", "CONSOLE_KB_TOKEN_FILE": "/x"}, "CONSOLE_KB_URL"},
		{"not http", map[string]string{"CONSOLE_KB_URL": "ftp://kb", "CONSOLE_KB_TOKEN_FILE": "/x"}, "CONSOLE_KB_URL"},
		{"relative token file", map[string]string{"CONSOLE_KB_URL": "http://kb:8080", "CONSOLE_KB_TOKEN_FILE": "token"}, "CONSOLE_KB_TOKEN_FILE"},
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

func TestDemoModeRefusesRealKnowledgeSettings(t *testing.T) {
	_, err := Load(env(map[string]string{"CONSOLE_DEV_FAKE": "1", "CONSOLE_KB_URL": "http://kb:8080", "CONSOLE_KB_TOKEN_FILE": "/x"}))
	if err == nil || !strings.Contains(err.Error(), "CONSOLE_KB_URL") {
		t.Fatalf("err = %v", err)
	}
}
