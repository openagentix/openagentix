package toolhive

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

// ADR 0033 Amendment 9. testdata/gateway-limits.json lists the limits of the tool gateway guard that a team can reach, with a value just inside and a value just
// outside each. The renderer, the decision logic, the schema of the server version and the guard (hack/ci/guardtest) each answer every case from that file, so
// a limit cannot differ between them without a red test.

type limitCase struct {
	Limit string `json:"limit"`
	Name  string `json:"name"`
	Field string `json:"field"`
	Value *struct {
		Prefix string `json:"prefix"`
		Pad    string `json:"pad"`
		N      int    `json:"n"`
		Suffix string `json:"suffix"`
	} `json:"value"`
	AllowPrivate bool              `json:"allowPrivate"`
	Servers      int               `json:"servers"`
	Tools        int               `json:"tools"`
	Want         map[string]string `json:"want"`
}

func (c limitCase) text() string {
	v := c.Value
	return v.Prefix + strings.Repeat(v.Pad, v.N) + v.Suffix
}

type limitsFile struct {
	Limits []struct {
		ID    string   `json:"id"`
		Guard []string `json:"guard"`
	} `json:"limits"`
	Ignored []struct {
		Token string `json:"token"`
	} `json:"ignored"`
	Cases []limitCase `json:"cases"`
}

func loadLimits(t *testing.T) limitsFile {
	t.Helper()
	raw, err := os.ReadFile("testdata/gateway-limits.json")
	if err != nil {
		t.Fatal(err)
	}
	var f limitsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < 40 {
		t.Fatalf("%d cases", len(f.Cases))
	}
	return f
}

const secretForCases = "toolserver.team-a.vulndb.0123456789abcdef"

// gatewayFor is the input of the renderer for one case: the smallest gateway that holds the value.
func gatewayFor(a *Adapter, c limitCase) registrygw.Gateway {
	g := sampleGateway(a)
	s := registrygw.GatewayServer{Namespace: "team-a", Item: "vulndb", Object: "vulndb.1.4.0", Hash: "sha256:" + strings.Repeat("b", 64), URL: "https://docs.example/mcp",
		Transport: "streamable-http", Tools: []string{"query"}}
	g.Servers = []registrygw.GatewayServer{s}
	switch c.Field {
	case "url":
		g.Servers[0].URL, g.Servers[0].AllowPrivate = c.text(), c.AllowPrivate
	case "header":
		g.Servers[0].Credential = &registrygw.GatewayCredential{Header: c.text(), Key: "value", SecretName: secretForCases}
	case "key":
		g.Servers[0].Credential = &registrygw.GatewayCredential{Header: "Authorization", Key: c.text(), SecretName: secretForCases}
	case "tool":
		g.Servers[0].Tools = []string{c.text()}
	case "counts":
		g.Servers = nil
		for i := 0; i < c.Servers; i++ {
			var tl []string
			for j := 0; j < c.Tools; j++ {
				tl = append(tl, fmt.Sprintf("t%d", j))
			}
			g.Servers = append(g.Servers, registrygw.GatewayServer{Namespace: "team-a", Item: fmt.Sprintf("s%d", i), Object: fmt.Sprintf("s%d.1", i),
				Hash: "sha256:" + strings.Repeat("b", 64), URL: "https://docs.example/mcp", Transport: "sse", Tools: tl})
		}
	default:
		panic("unknown field " + c.Field)
	}
	return g
}

func TestTheRendererAnswersEveryCaseOfTheLimitsFileAsTheFileSays(t *testing.T) {
	a := gwAdapter()
	for _, c := range loadLimits(t).Cases {
		want := c.Want["render"]
		if want == "" {
			continue
		}
		t.Run(c.Limit+"/"+c.Name, func(t *testing.T) {
			_, err := a.GatewayObjects(gatewayFor(a, c), "")
			switch {
			case want == "accept" && err != nil:
				t.Errorf("the renderer refuses a value inside the limit: %v", err)
			case want == "refuse" && err == nil:
				t.Errorf("the renderer renders a value outside the limit (the guard would refuse it at the write)")
			}
		})
	}
}

// The property that matters, stated on the file: a value that the guard refuses is refused before anything is written (by the renderer) and cannot be
// accepted either: the schema of the server version refuses it when it is made, or the decision logic does not accept it. And the renderer never renders
// what the guard refuses.
func TestEveryValueTheGuardRefusesIsRefusedByTheRendererAndByTheSchemaOrTheDecisionLogic(t *testing.T) {
	for _, c := range loadLimits(t).Cases {
		w := c.Want
		if w["guard"] == "" || w["render"] == "" {
			t.Errorf("%s: a case needs the answers of the guard and the renderer", c.Name)
			continue
		}
		if w["render"] == "accept" && w["guard"] == "refuse" {
			t.Errorf("%s: the renderer renders what the guard refuses", c.Name)
		}
		if w["guard"] == "refuse" && w["render"] != "refuse" {
			t.Errorf("%s: the guard refuses it and the renderer does not", c.Name)
		}
		if w["guard"] == "refuse" && c.Field != "counts" && w["crd"] != "refuse" && w["decision"] != "refuse" {
			t.Errorf("%s: the guard refuses it and neither the schema nor the decision logic does: a version with this value could be approved", c.Name)
		}
		if w["guard"] == "refuse" && c.Field == "counts" && c.Servers <= 1 && w["crd"] != "refuse" {
			t.Errorf("%s: the guard refuses it and the schema does not", c.Name)
		}
		for judge, v := range w {
			if v != "accept" && v != "refuse" {
				t.Errorf("%s: %s says %q", c.Name, judge, v)
			}
		}
	}
}
