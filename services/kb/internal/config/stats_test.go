package config

import (
	"strings"
	"testing"
)

func TestStatsReaderSettings(t *testing.T) {
	c, err := Load(env(nil))
	if err != nil || c.StatsReaderFile != "" || c.StatsAddr != "" {
		t.Fatalf("default is off: %+v %v", c, err)
	}
	c, err = Load(env(map[string]string{"KB_STATS_READER_FILE": "/var/run/secrets/openagentix/kb-stats/token"}))
	if err != nil || c.StatsReaderFile != "/var/run/secrets/openagentix/kb-stats/token" || c.StatsAddr != DefaultStatsAddr {
		t.Fatalf("%+v %v", c, err)
	}
	c, err = Load(env(map[string]string{"KB_STATS_READER_FILE": "/x/token", "KB_STATS_ADDR": "127.0.0.1:9001"}))
	if err != nil || c.StatsAddr != "127.0.0.1:9001" {
		t.Fatalf("%+v %v", c, err)
	}
	bad := map[string]map[string]string{
		"a relative path":         {"KB_STATS_READER_FILE": "relative/token"},
		"an address with no file": {"KB_STATS_ADDR": ":8081"},
		"the main address":        {"KB_STATS_READER_FILE": "/x/token", "KB_ADDR": ":9000", "KB_STATS_ADDR": ":9000"},
		"a bad address":           {"KB_STATS_READER_FILE": "/x/token", "KB_STATS_ADDR": "nonsense"},
	}
	for name, m := range bad {
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "KB_STATS") {
			t.Errorf("%s must be refused: %v", name, err)
		}
	}
	// the metrics listener may not share the stats port either
	if _, err := Load(env(map[string]string{"KB_STATS_READER_FILE": "/x/token", "KB_METRICS_ADDR": ":8081"})); err == nil {
		t.Errorf("metrics on the default stats port must be refused")
	}
}
