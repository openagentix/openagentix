package config

import (
	"strings"
	"testing"
	"time"
)

func TestDrainSeconds(t *testing.T) {
	base := map[string]string{"A2A_GATE_UPSTREAM": "http://u:8080", "A2A_GATE_RULES": "/r"}
	get := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	c, err := Load(get(base))
	if err != nil || c.DrainTimeout != 25*time.Second {
		t.Fatalf("the default stays 25 s: %v %v", c.DrainTimeout, err)
	}
	base["A2A_GATE_DRAIN_SECONDS"] = "150"
	if c, err = Load(get(base)); err != nil || c.DrainTimeout != 150*time.Second {
		t.Fatalf("%v %v", c.DrainTimeout, err)
	}
	for _, v := range []string{"0", "-1", "601", "ten", "1.5"} {
		base["A2A_GATE_DRAIN_SECONDS"] = v
		if _, err := Load(get(base)); err == nil || !strings.Contains(err.Error(), "A2A_GATE_DRAIN_SECONDS") {
			t.Fatalf("%q: err = %v", v, err)
		}
	}
}
