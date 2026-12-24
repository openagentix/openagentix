package crd

import (
	"encoding/json"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

func loadAccess(t *testing.T) map[string]any {
	t.Helper()
	if _, err := exec.LookPath("yq"); err != nil {
		t.Skip("yq not installed")
	}
	out, err := exec.Command("yq", "-c", ".", "agentaccess.yaml").Output()
	if err != nil {
		t.Fatalf("yq: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAccessIdentityAndSubresource(t *testing.T) {
	c := loadAccess(t)
	spec := dig(t, c, "spec").(map[string]any)
	n := spec["names"].(map[string]any)
	if spec["group"] != "openagentix.io" || spec["scope"] != "Namespaced" || n["kind"] != "AgentAccess" || n["plural"] != api.AccessPlural || n["shortNames"].([]any)[0] != "oaa" {
		t.Fatalf("%v", spec)
	}
	v := spec["versions"].([]any)[0].(map[string]any)
	if v["name"] != "v1alpha1" || v["served"] != true || v["storage"] != true {
		t.Fatal(v)
	}
	if _, ok := dig(t, v, "subresources").(map[string]any)["status"]; !ok {
		t.Fatal("status subresource")
	}
}

func TestAccessSpecShapeMatchesTheGoLimits(t *testing.T) {
	c := loadAccess(t)
	v := dig(t, c, "spec", "versions").([]any)[0]
	sp := dig(t, v, "schema", "openAPIV3Schema", "properties", "spec").(map[string]any)
	req := []string{}
	for _, r := range sp["required"].([]any) {
		req = append(req, r.(string))
	}
	if !reflect.DeepEqual(req, []string{"caller", "agents", "userId", "methods"}) {
		t.Fatalf("every field is required so that a misspelt one fails the schema: %v", req)
	}
	props := sp["properties"].(map[string]any)
	if got := props["agents"].(map[string]any)["maxItems"]; got != float64(api.MaxAccessAgents) {
		t.Fatalf("agents maxItems %v", got)
	}
	m := props["methods"].(map[string]any)
	if m["maxItems"] != float64(api.MaxAccessMethods) || m["minItems"] != float64(1) {
		t.Fatalf("methods %v", m)
	}
	if _, has := m["default"]; has {
		t.Fatal("methods has no default: a misspelt field must fail, not become the default")
	}
	var enum []string
	for _, e := range m["items"].(map[string]any)["enum"].([]any) {
		enum = append(enum, e.(string))
	}
	if !reflect.DeepEqual(enum, api.AccessMethods) {
		t.Fatalf("method enum %v, Go %v", enum, api.AccessMethods)
	}
	for _, bad := range []string{"ListTasks", "CreateTaskPushNotificationConfig", "memory"} {
		for _, e := range enum {
			if e == bad {
				t.Fatalf("%s must never be in the schema", bad)
			}
		}
	}
	u := props["userId"].(map[string]any)["properties"].(map[string]any)
	for _, k := range []string{"exact", "prefix", "fixed"} {
		x := u[k].(map[string]any)
		if x["maxLength"] != float64(128) || !strings.Contains(x["pattern"].(string), "a-z0-9._:@+-") {
			t.Fatalf("%s: %v", k, x)
		}
	}
	if len(props["caller"].(map[string]any)["properties"].(map[string]any)) != 1 {
		t.Fatal("only serviceAccount is an identity source in this release")
	}
}

func TestAccessStatusFieldsAreTheContract(t *testing.T) {
	c := loadAccess(t)
	v := dig(t, c, "spec", "versions").([]any)[0]
	props := dig(t, v, "schema", "openAPIV3Schema", "properties", "status", "properties").(map[string]any)
	for _, f := range api.AccessPublicStatusFields {
		if _, ok := props[f]; !ok {
			t.Errorf("public status field %q is not in the schema", f)
		}
	}
	if _, ok := props["controller"]; !ok {
		t.Error("status.controller")
	}
	desc := props["conditions"].(map[string]any)["description"].(string)
	for _, cond := range []string{"Accepted", "Ready", "Synced"} {
		for _, r := range api.AccessReasonsFor(cond) {
			if !strings.Contains(desc, r.Reason) {
				t.Errorf("reason %s/%s is not described in the CRD", cond, r.Reason)
			}
		}
	}
}
