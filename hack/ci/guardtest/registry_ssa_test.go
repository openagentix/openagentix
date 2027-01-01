package guardtest

// Why the controller makes every object of a gateway by server-side apply and never by a create (ADR 0033 Amendment 7, point 10). The Kubernetes field manager
// decides which fields a later apply may remove: a field that a create wrote stays for good, a field that an apply wrote goes when a later apply leaves it out.
// The test runs the field manager of the API server libraries (apimachinery), not a cluster.

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/managedfields"
	"k8s.io/apimachinery/pkg/util/managedfields/managedfieldstest"
)

func entryWith(private bool) *unstructured.Unstructured {
	spec := map[string]any{"remoteUrl": "http://x.team-a.svc.cluster.local:8080/mcp", "transport": "streamable-http", "groupRef": map[string]any{"name": "tp-a-0123456789abcdef"}}
	if private {
		spec["allowPrivateEndpoint"] = true
	}
	return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "toolhive.stacklok.dev/v1beta1", "kind": "MCPServerEntry",
		"metadata": map[string]any{"name": "ts-a-0123456789abcdef", "namespace": "mcp-tools"}, "spec": spec}}
}

func TestAFieldThatAnApplyWroteGoesWhenALaterApplyLeavesItOutAndAFieldThatACreateWroteStays(t *testing.T) {
	gvk := schema.GroupVersionKind{Group: "toolhive.stacklok.dev", Version: "v1beta1", Kind: "MCPServerEntry"}
	const manager = "openagentix-control-plane"
	for _, c := range []struct {
		what       string
		viaApply   bool
		stillThere bool
		manager    string
	}{
		{"made by server-side apply", true, false, manager},
		{"made by a create with the same field manager", false, true, manager},
		{"made by a create with no field manager", false, true, "Go-http-client"},
	} {
		f := managedfieldstest.NewTestFieldManager(managedfields.NewDeducedTypeConverter(), gvk)
		var err error
		if c.viaApply {
			err = f.Apply(entryWith(true), c.manager, true)
		} else {
			err = f.Update(entryWith(true), c.manager)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Apply(entryWith(false), manager, true); err != nil {
			t.Fatal(err)
		}
		live := f.Live().(*unstructured.Unstructured)
		_, found, _ := unstructured.NestedBool(live.Object, "spec", "allowPrivateEndpoint")
		if found != c.stillThere {
			t.Errorf("an object %s: the field allowPrivateEndpoint is there after an apply without it: %v, want %v", c.what, found, c.stillThere)
		}
	}
}
