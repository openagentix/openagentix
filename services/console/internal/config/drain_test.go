package config

import (
	"strings"
	"testing"
	"time"
)

func TestDrainSeconds(t *testing.T) {
	c, err := Load(env(playRealEnv()))
	if err != nil || c.DrainTimeout != 10*time.Second {
		t.Fatalf("the default stays 10 s: %v %v", c.DrainTimeout, err)
	}
	m := playRealEnv()
	m["CONSOLE_DRAIN_SECONDS"] = "120"
	if c, err = Load(env(m)); err != nil || c.DrainTimeout != 120*time.Second {
		t.Fatalf("%v %v", c.DrainTimeout, err)
	}
	for _, v := range []string{"0", "-1", "601", "ten", "1.5"} {
		m["CONSOLE_DRAIN_SECONDS"] = v
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "CONSOLE_DRAIN_SECONDS") {
			t.Fatalf("%q: err = %v", v, err)
		}
	}
}
