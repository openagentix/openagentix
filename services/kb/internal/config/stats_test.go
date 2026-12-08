package config

import (
	"strings"
	"testing"
)

func TestStatsReaderFileSetting(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil || c.StatsReaderFile != "" {
		t.Fatalf("default is off: %+v %v", c, err)
	}
	c, err = Load(env(map[string]string{"KB_STATS_READER_FILE": "/var/run/secrets/openagentix/kb-stats/token"}))
	if err != nil || c.StatsReaderFile != "/var/run/secrets/openagentix/kb-stats/token" {
		t.Fatalf("%+v %v", c, err)
	}
	if _, err := Load(env(map[string]string{"KB_STATS_READER_FILE": "relative/token"})); err == nil || !strings.Contains(err.Error(), "KB_STATS_READER_FILE") {
		t.Fatalf("a relative path must be refused: %v", err)
	}
	for _, a := range c.LogAttrs() {
		if s, ok := a.(string); ok && strings.Contains(s, "token-value") {
			t.Fatal("the log attributes must not hold a value")
		}
	}
}
