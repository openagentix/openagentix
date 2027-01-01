package registry

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// ADR 0033 Amendment 9: the decision logic answers the cases of the limits file (adapters/toolhive/testdata/gateway-limits.json) that concern the URL of a
// server version. A URL that the tool gateway guard refuses is not accepted, and the sentence of the status says so; a version that is not accepted cannot be
// pinned by a profile, so it can never reach the write.

func TestAServerVersionWhoseUrlTheGatewayGuardRefusesIsNotAcceptedAndOneThatItAllowsIs(t *testing.T) {
	raw, err := os.ReadFile("../adapters/toolhive/testdata/gateway-limits.json")
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Cases []struct {
			Name  string `json:"name"`
			Field string `json:"field"`
			Value struct {
				Prefix, Pad, Suffix string
				N                   int
			} `json:"value"`
			Want map[string]string `json:"want"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range f.Cases {
		want := c.Want["decision"]
		if c.Field != "url" || want == "" {
			continue
		}
		n++
		url := c.Value.Prefix + strings.Repeat(c.Value.Pad, c.Value.N) + c.Value.Suffix
		t.Run(c.Name, func(t *testing.T) {
			spec := serverSpec("vulndb", "1", author)
			spec.Source.Remote.URL = url
			r := evalServer(ns(api.ModeSelf), Policy{}, []Version{serverVersionSpec(spec, 1)}, nil)
			v := only(t, r)
			switch {
			case want == "accept" && !v.Accepted:
				t.Errorf("a URL inside the limits is not accepted: %s %s", v.AcceptedCode, v.AcceptedMessage)
			case want == "refuse" && v.Accepted:
				t.Errorf("a URL outside the limits is accepted")
			case want == "refuse" && v.AcceptedCode != CodePolicyViolation:
				t.Errorf("the code is %s, want %s", v.AcceptedCode, CodePolicyViolation)
			case want == "refuse" && !strings.Contains(v.AcceptedMessage, "URL"):
				t.Errorf("the sentence does not say that it is the URL: %q", v.AcceptedMessage)
			}
		})
	}
	if n < 15 {
		t.Fatalf("only %d cases of the file were read", n)
	}
}

// The sentence for the host inside the cluster says what to write.
func TestTheSentenceForAHostInsideTheClusterSaysWhatToWrite(t *testing.T) {
	for _, u := range []string{"http://Records.team.svc:8080/mcp", "http://records.team.svc.:8080/mcp"} {
		msg := GatewayURLProblem(u)
		if !strings.Contains(msg, "lower case") || !strings.Contains(msg, "trailing dot") {
			t.Errorf("%s: %q", u, msg)
		}
	}
	if m := GatewayURLProblem("https://docs.example/" + strings.Repeat("a", 1000)); !strings.Contains(m, "1000") {
		t.Errorf("a long URL: %q", m)
	}
	if m := GatewayURLProblem("http://records.team.svc:8080/mcp"); m != "" {
		t.Errorf("a good URL: %q", m)
	}
}
