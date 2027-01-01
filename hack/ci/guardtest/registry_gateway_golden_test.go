package guardtest

// The guard judges what the renderer really makes. The golden file is written by a test of the control plane (TestTheRenderedGatewayMatchesTheGoldenFileThatTheGuardTestReads),
// so a change of the renderer that the guard refuses, or a change of the guard that refuses the renderer, is a red test here and not a 422 on a cluster.

import (
	"encoding/json"
	"os"
	"testing"
)

func TestTheGuardAllowsEveryObjectTheRendererMakes(t *testing.T) {
	raw, err := os.ReadFile("../../../services/control-plane/internal/adapters/toolhive/testdata/gateway-set.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Draft    m   `json:"draft"`
		Sealed   m   `json:"sealed"`
		Children []m `json:"children"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	e, tns := gwEngine(t)
	plural := map[string]string{"VirtualMCPServer": "virtualmcpservers", "MCPGroup": "mcpgroups", "MCPServerEntry": "mcpserverentries",
		"MCPExternalAuthConfig": "mcpexternalauthconfigs", "ServiceAccount": "serviceaccounts", "RoleBinding": "rolebindings", "NetworkPolicy": "networkpolicies"}
	setNS := func(o m) m {
		o["metadata"].(map[string]any)["namespace"] = tns
		return o
	}
	check := func(what, kind, op string, o, old m) {
		if v := judge(e, tns, plural[kind], op, setNS(o), old); !v.Allowed {
			t.Errorf("%s (%s %s): %v", what, kind, op, v.Why)
		}
	}
	check("draft", "VirtualMCPServer", "CREATE", doc.Draft, nil)
	for _, c := range doc.Children {
		check("child", c["kind"].(string), "CREATE", c, nil)
	}
	check("sealed", "VirtualMCPServer", "UPDATE", doc.Sealed, doc.Draft)
	for _, c := range doc.Children {
		check("child again", c["kind"].(string), "UPDATE", c, c)
	}
}
