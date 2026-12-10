package config

import (
	"strings"
	"testing"
)

func TestPlaygroundStreamAndMaxTurns(t *testing.T) {
	c, err := Load(env(playRealEnv()))
	if err != nil || c.PlaygroundStream || c.PlaygroundMaxTurns != 0 {
		t.Fatalf("off by default: %+v %v", c, err)
	}
	m := playRealEnv()
	m["CONSOLE_PLAYGROUND_STREAM"], m["CONSOLE_PLAYGROUND_MAX_TURNS"] = "1", "32"
	c, err = Load(env(m))
	if err != nil || !c.PlaygroundStream || c.PlaygroundMaxTurns != 32 {
		t.Fatalf("%+v %v", c, err)
	}
	for _, v := range []string{"0", "-1", "1001", "many", "1.5"} {
		m["CONSOLE_PLAYGROUND_MAX_TURNS"] = v
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "CONSOLE_PLAYGROUND_MAX_TURNS") {
			t.Fatalf("%q: err = %v", v, err)
		}
	}
}
