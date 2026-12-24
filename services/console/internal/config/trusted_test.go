package config

import (
	"strings"
	"testing"
)

func TestTrustedProxies(t *testing.T) {
	c, err := Load(env(playRealEnv()))
	if err != nil || len(c.TrustedProxies) != 0 {
		t.Fatalf("none by default: %+v %v", c.TrustedProxies, err)
	}
	m := playRealEnv()
	m["CONSOLE_TRUSTED_PROXIES"] = "10.244.0.0/16, 192.0.2.7 ,fd00::/16, 10.244.0.0/16"
	c, err = Load(env(m))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range c.TrustedProxies {
		got = append(got, p.String())
	}
	if strings.Join(got, ",") != "10.244.0.0/16,192.0.2.7/32,fd00::/16" {
		t.Fatalf("got %v (a bare address is a single-host range, and a repeat is dropped)", got)
	}
	for _, v := range []string{"10.0.0.0/33", "not-a-cidr", "10.0.0.0/8 extra", "0.0.0.0/0", "::/0", "10.0.0.0/8;", "1.2.3.4/8/9", "::ffff:10.0.0.0/104", "::ffff:10.0.0.0/120", "0.0.0.0/1", "128.0.0.0/7", "8000::/1", "fe00::/8"} {
		m["CONSOLE_TRUSTED_PROXIES"] = v
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "CONSOLE_TRUSTED_PROXIES") {
			t.Fatalf("%q: err = %v", v, err)
		}
	}
	m["CONSOLE_TRUSTED_PROXIES"] = strings.Repeat("10.0.0.1,", 65) + "10.0.0.2"
	if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), "CONSOLE_TRUSTED_PROXIES") {
		t.Fatalf("too many entries: %v", err)
	}
}
