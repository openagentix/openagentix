package config

import "testing"

// ADR 0016: the console lists AgentAccess resources on the Access page, and may offer what they grant its own caller in the Playground.

func TestAgentAccessSettingsAreOffByDefault(t *testing.T) {
	c, err := Load(env(playRealEnv()))
	if err != nil || c.AccessResources || c.PlaygroundGrantCaller != "" {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestAgentAccessSettings(t *testing.T) {
	m := playRealEnv()
	m["CONSOLE_ACCESS_RESOURCES"] = "true"
	m["CONSOLE_PLAYGROUND_GRANT_CALLER"] = "serviceaccount:openagentix-system/openagentix-console"
	c, err := Load(env(m))
	if err != nil || !c.AccessResources || c.PlaygroundGrantCaller != "serviceaccount:openagentix-system/openagentix-console" {
		t.Fatalf("%+v %v", c, err)
	}
	for _, bad := range []string{"openagentix-system/openagentix-console", "serviceaccount:x", "serviceaccount:A/b", "serviceaccount:a/b c", "user:a/b"} {
		m["CONSOLE_PLAYGROUND_GRANT_CALLER"] = bad
		if _, err := Load(env(m)); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}
