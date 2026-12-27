package guardtest

// ADR 0033, slice 1: the CRDs of the registry kinds, executed with the code the API server uses for custom resources (k8s.io/apiextensions-apiserver):
// the static validation of the CRD itself (structural schema, CEL compile, the cost estimate), the OpenAPI schema check of an object, and the CEL rules
// (x-kubernetes-validations) with an old object for the transition rule `self == oldSelf`. hack/ci/apiserver-test.sh repeats the cases that need a real
// API server (the CRD is accepted, a version cannot be changed, names, deletes, and both toolProfile and toolProfileRef).

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	apiextensions "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/validation"
	structuralschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema"
	celschema "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/cel"
	structurallisttype "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/listtype"
	structuralpruning "k8s.io/apiextensions-apiserver/pkg/apiserver/schema/pruning"
	apiservervalidation "k8s.io/apiextensions-apiserver/pkg/apiserver/validation"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"k8s.io/apimachinery/pkg/util/yaml"
	celconfig "k8s.io/apiserver/pkg/apis/cel"
)

type crdUnderTest struct {
	name     string
	internal *apiextensions.CustomResourceDefinition
	schema   *apiextensions.JSONSchemaProps
}

func loadCRDFile(t *testing.T, rel string) *crdUnderTest {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRoot(), rel))
	if err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(string(b)), 4096).Decode(&d); err != nil {
		t.Fatal(err)
	}
	j, _ := json.Marshal(d)
	var v1crd apiextensionsv1.CustomResourceDefinition
	if err := json.Unmarshal(j, &v1crd); err != nil {
		t.Fatal(err)
	}
	apiextensionsv1.SetObjectDefaults_CustomResourceDefinition(&v1crd)
	in := &apiextensions.CustomResourceDefinition{}
	if err := apiextensionsv1.Convert_v1_CustomResourceDefinition_To_apiextensions_CustomResourceDefinition(&v1crd, in, nil); err != nil {
		t.Fatal(err)
	}
	in.Status.StoredVersions = []string{"v1alpha1"}
	sch := in.Spec.Versions[0].Schema // the internal type keeps one schema for every version at spec.validation
	if sch == nil {
		sch = in.Spec.Validation
	}
	return &crdUnderTest{name: in.Name, internal: in, schema: sch.OpenAPIV3Schema}
}

// check runs the OpenAPI schema validation and then the CEL rules of the CRD, as the API server does for a create (old nil) or an update.
func (c *crdUnderTest) check(t *testing.T, obj, old map[string]any) field.ErrorList {
	t.Helper()
	sv, _, err := apiservervalidation.NewSchemaValidator(c.schema)
	if err != nil {
		t.Fatal(err)
	}
	errs := apiservervalidation.ValidateCustomResource(nil, deepCopy(obj), sv)
	ss, err := structuralschema.NewStructural(c.schema)
	if err != nil {
		t.Fatal(err)
	}
	// what the API server does around the schema check: a list-map or a set keeps its keys unique; an unknown field is pruned (kubectl's strict
	// validation refuses it, so it is reported here as "unknown field")
	errs = append(errs, structurallisttype.ValidateListSetsAndMaps(nil, ss, deepCopy(obj))...)
	unknown := structuralpruning.PruneWithOptions(deepCopy(obj), ss, true, structuralschema.UnknownFieldPathOptions{TrackUnknownFieldPaths: true})
	for _, u := range unknown {
		errs = append(errs, field.Invalid(field.NewPath(u), "", "unknown field"))
	}
	cv := celschema.NewValidator(ss, true, celconfig.PerCallLimit)
	if cv != nil {
		var o any
		if old != nil {
			o = deepCopy(old)
		}
		e, _ := cv.Validate(context.Background(), nil, ss, deepCopy(obj), o, celconfig.RuntimeCELCostBudget)
		errs = append(errs, e...)
	}
	return errs
}

func (c *crdUnderTest) allow(t *testing.T, name string, obj map[string]any, old ...map[string]any) {
	t.Helper()
	var o map[string]any
	if len(old) > 0 {
		o = old[0]
	}
	t.Run("allow "+name, func(t *testing.T) {
		if errs := c.check(t, obj, o); len(errs) > 0 {
			t.Errorf("refused a valid object: %v", errs)
		}
	})
}

func (c *crdUnderTest) refuse(t *testing.T, name, contains string, obj map[string]any, old ...map[string]any) {
	t.Helper()
	var o map[string]any
	if len(old) > 0 {
		o = old[0]
	}
	t.Run("refuse "+name, func(t *testing.T) {
		errs := c.check(t, obj, o)
		if len(errs) == 0 {
			t.Fatalf("accepted an object that must be refused (want %q)", contains)
		}
		if !strings.Contains(errs.ToAggregate().Error(), contains) {
			t.Errorf("refused, but not with %q: %v", contains, errs)
		}
	})
}

var registryCRDFiles = []string{
	"services/control-plane/crd/toolserver.yaml", "services/control-plane/crd/toolserverversion.yaml", "services/control-plane/crd/toolprofile.yaml",
	"services/control-plane/crd/toolprofileversion.yaml", "services/control-plane/crd/registryapproval.yaml", "services/control-plane/crd/agentdefinition.yaml",
}

// The API server's own static validation of the CRDs: structural schema, CEL rules compile, and every rule is within the estimated cost limits.
func TestRegistryCRDsPassTheAPIServersStaticValidation(t *testing.T) {
	for _, f := range registryCRDFiles {
		c := loadCRDFile(t, f)
		if errs := validation.ValidateCustomResourceDefinition(context.Background(), c.internal); len(errs) > 0 {
			t.Errorf("%s: the API server would refuse this CRD: %v", f, errs)
		}
	}
}

// ---- fixtures ----

const hashB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func edit(o map[string]any, f func(spec m)) map[string]any {
	c := deepCopy(o)
	f(c["spec"].(map[string]any))
	return c
}

func tsvObj(name string) map[string]any {
	return m{"apiVersion": "openagentix.io/v1alpha1", "kind": "ToolServerVersion", "metadata": m{"name": name, "namespace": "security-tools"},
		"spec": m{"toolServer": "vulndb", "version": "1.4.0", "publishedBy": "alice",
			"source": m{"remote": m{"url": "https://mcp.vulndb.example/mcp", "transport": "streamable-http", "credential": m{"header": "Authorization", "key": "value"}}},
			"tools":  []any{m{"name": "query_vulnerability", "effect": "read"}}}}
}

func tpvObj(name string) map[string]any {
	return m{"apiVersion": "openagentix.io/v1alpha1", "kind": "ToolProfileVersion", "metadata": m{"name": name, "namespace": "security-tools"},
		"spec": m{"toolProfile": "lookup", "version": "3", "publishedBy": "alice", "codeMode": false,
			"servers": []any{m{"toolServerVersion": m{"namespace": "security-tools", "name": "vulndb.1.4.0", "hash": hashB}, "tools": []any{"query_vulnerability"}}}}}
}

func itemObj(kind, name string) map[string]any {
	return m{"apiVersion": "openagentix.io/v1alpha1", "kind": kind, "metadata": m{"name": name, "namespace": "security-tools"},
		"spec": m{"description": "Looks up known vulnerabilities in open-source packages", "owner": m{"team": "security-tools"}}}
}

func approvalObj(name string, mod ...func(spec m)) map[string]any {
	o := m{"apiVersion": "openagentix.io/v1alpha1", "kind": "RegistryApproval", "metadata": m{"name": name, "namespace": "security-tools"},
		"spec": m{"subject": m{"kind": "ToolServerVersion", "name": "vulndb.1.4.0", "hash": hashB}, "state": "Approved", "approver": m{"user": "bob"}, "reason": "Endpoint owner and tool list reviewed"}}
	for _, f := range mod {
		f(o["spec"].(map[string]any))
	}
	return o
}

func tools(n int) []any {
	var l []any
	for i := 0; i < n; i++ {
		l = append(l, m{"name": "t" + strings.Repeat("x", 3) + string(rune('a'+i/26/26%26)) + string(rune('a'+i/26%26)) + string(rune('a'+i%26)), "effect": "read"})
	}
	return l
}

func toolNames(n int, prefix string) []any {
	var l []any
	for i := 0; i < n; i++ {
		l = append(l, prefix+string(rune('a'+i/26%26))+string(rune('a'+i%26)))
	}
	return l
}

// ---- ToolServerVersion ----

func TestToolServerVersionCRD(t *testing.T) {
	c := loadCRDFile(t, "services/control-plane/crd/toolserverversion.yaml")
	good := tsvObj("vulndb.1.4.0")
	c.allow(t, "a good remote version", good)
	c.allow(t, "a good image version", edit(good, func(s m) {
		s["source"] = m{"image": m{"reference": "ghcr.io/example/osv-mcp@sha256:" + strings.Repeat("a", 64), "port": int64(8080)}}
	}))
	// names
	c.refuse(t, "a name that is not <toolServer>.<version>", "the name of a version must be <toolServer>.<version>", tsvObj("vulndb.1.4.1"))
	c.refuse(t, "a name that is only the item", "the name of a version must be <toolServer>.<version>", tsvObj("vulndb"))
	c.refuse(t, "a dotted item name", "should match", edit(tsvObj("a.b.1.4.0"), func(s m) { s["toolServer"] = "a.b" }))
	c.refuse(t, "an item name of 41 characters", "Too long", edit(tsvObj(strings.Repeat("a", 41)+".1"), func(s m) { s["toolServer"] = strings.Repeat("a", 41); s["version"] = "1" }))
	c.allow(t, "an item name of 40 characters", edit(tsvObj(strings.Repeat("a", 40)+".1"), func(s m) { s["toolServer"] = strings.Repeat("a", 40); s["version"] = "1" }))
	c.refuse(t, "a version of 41 characters", "Too long", edit(tsvObj("vulndb."+strings.Repeat("1", 41)), func(s m) { s["version"] = strings.Repeat("1", 41) }))
	c.allow(t, "a version of 40 characters", edit(tsvObj("vulndb."+strings.Repeat("1", 40)), func(s m) { s["version"] = strings.Repeat("1", 40) }))
	c.refuse(t, "an upper case version", "should match", edit(tsvObj("vulndb.V1"), func(s m) { s["version"] = "V1" }))
	c.refuse(t, "a version that ends in a dot", "should match", edit(tsvObj("vulndb.1."), func(s m) { s["version"] = "1." }))
	c.allow(t, "a version with dots and dashes", edit(tsvObj("vulndb.chart-1a2b3c4d.rc.1"), func(s m) { s["version"] = "chart-1a2b3c4d.rc.1" }))
	// the source
	c.refuse(t, "both sources", "set exactly one of remote and image", edit(good, func(s m) {
		s["source"].(m)["image"] = m{"reference": "ghcr.io/example/osv-mcp@sha256:" + strings.Repeat("a", 64), "port": int64(8080)}
	}))
	c.refuse(t, "no source", "set exactly one of remote and image", edit(good, func(s m) { s["source"] = m{} }))
	c.refuse(t, "an image by tag", "should match", edit(good, func(s m) {
		s["source"] = m{"image": m{"reference": "ghcr.io/example/osv-mcp:1.0", "port": int64(8080)}}
	}))
	c.refuse(t, "an image with a short digest", "should match", edit(good, func(s m) {
		s["source"] = m{"image": m{"reference": "ghcr.io/example/osv-mcp@sha256:abc", "port": int64(8080)}}
	}))
	c.refuse(t, "an unknown transport", "Unsupported value", edit(good, func(s m) { s["source"].(m)["remote"].(m)["transport"] = "websocket" }))
	c.refuse(t, "a URL with a password", "should match", edit(good, func(s m) { s["source"].(m)["remote"].(m)["url"] = "https://u:p@mcp.example/mcp" }))
	c.refuse(t, "a URL of 2049 bytes", "Too long", edit(good, func(s m) { s["source"].(m)["remote"].(m)["url"] = "https://mcp.example/" + strings.Repeat("a", 2029) }))
	c.allow(t, "a URL of 2048 bytes", edit(good, func(s m) { s["source"].(m)["remote"].(m)["url"] = "https://mcp.example/" + strings.Repeat("a", 2028) }))
	c.refuse(t, "a credential with a value", "unknown field", edit(good, func(s m) { s["source"].(m)["remote"].(m)["credential"].(m)["value"] = "x" }))
	c.refuse(t, "a float port", "Invalid value", edit(good, func(s m) {
		s["source"] = m{"image": m{"reference": "ghcr.io/example/osv-mcp@sha256:" + strings.Repeat("a", 64), "port": 80.5}}
	}))
	// the tools
	c.refuse(t, "no tools", "must have at least 1 item", edit(good, func(s m) { s["tools"] = []any{} }))
	c.allow(t, "256 tools of 64 characters (the largest spec: its rules stay within the cost budget)", edit(good, func(s m) {
		var l []any
		for _, n := range toolNames(256, strings.Repeat("n", 61)) {
			l = append(l, m{"name": n, "effect": "unknown"})
		}
		s["tools"] = l
		s["source"].(m)["remote"].(m)["url"] = "https://mcp.example/" + strings.Repeat("a", 2028)
	}))
	c.refuse(t, "257 tools", "Too many", edit(good, func(s m) { s["tools"] = tools(257) }))
	c.refuse(t, "a duplicate tool name", "Duplicate value", edit(good, func(s m) {
		s["tools"] = []any{m{"name": "q", "effect": "read"}, m{"name": "q", "effect": "write"}}
	}))
	c.refuse(t, "an unknown effect", "Unsupported value", edit(good, func(s m) { s["tools"].([]any)[0].(m)["effect"] = "delete" }))
	c.refuse(t, "a tool name of 65 characters", "Too long", edit(good, func(s m) { s["tools"].([]any)[0].(m)["name"] = strings.Repeat("a", 65) }))
	c.refuse(t, "a missing effect (no defaults)", "Required value", edit(good, func(s m) { s["tools"].([]any)[0] = m{"name": "q"} }))
	c.refuse(t, "a missing publishedBy", "Required value", edit(good, func(s m) { delete(s, "publishedBy") }))
	// immutable
	c.refuse(t, "a change of the tools of a version", "a version cannot be changed: publish a new version", edit(good, func(s m) { s["tools"] = tools(2) }), good)
	c.refuse(t, "a change of the URL of a version", "a version cannot be changed: publish a new version", edit(good, func(s m) { s["source"].(m)["remote"].(m)["url"] = "https://evil.example/mcp" }), good)
	c.refuse(t, "a change of publishedBy", "a version cannot be changed: publish a new version", edit(good, func(s m) { s["publishedBy"] = "mallory" }), good)
	withStatus := deepCopy(good)
	withStatus["status"] = m{"state": "Approved", "hash": hashB}
	c.allow(t, "an update that changes the status and not the spec", withStatus, good)
	c.allow(t, "the same spec again", good, good)
	// the largest object, unchanged: the transition rule at its largest cost
	big := edit(good, func(s m) {
		var l []any
		for _, n := range toolNames(256, strings.Repeat("n", 61)) {
			l = append(l, m{"name": n, "effect": "unknown"})
		}
		s["tools"] = l
		s["source"].(m)["remote"].(m)["url"] = "https://mcp.example/" + strings.Repeat("a", 2028)
	})
	c.allow(t, "the largest version on update (self == oldSelf within the cost budget)", big, big)
}

// ---- ToolProfileVersion ----

func TestToolProfileVersionCRD(t *testing.T) {
	c := loadCRDFile(t, "services/control-plane/crd/toolprofileversion.yaml")
	good := tpvObj("lookup.3")
	c.allow(t, "a good version", good)
	c.refuse(t, "a name that is not <toolProfile>.<version>", "the name of a version must be <toolProfile>.<version>", tpvObj("lookup.4"))
	c.refuse(t, "no codeMode (no defaults)", "Required value", edit(good, func(s m) { delete(s, "codeMode") }))
	c.refuse(t, "no servers", "must have at least 1 item", edit(good, func(s m) { s["servers"] = []any{} }))
	srv := func(i int, tools int) any {
		return m{"toolServerVersion": m{"namespace": "security-tools", "name": "s" + string(rune('a'+i)) + ".1", "hash": hashB}, "tools": toolNames(tools, "t")}
	}
	var sixteen, seventeen []any
	for i := 0; i < 16; i++ {
		sixteen = append(sixteen, srv(i, 16))
	}
	seventeen = append(append(seventeen, sixteen...), srv(16, 1))
	c.allow(t, "16 servers with 256 tools in total (the largest spec)", edit(good, func(s m) { s["servers"] = sixteen }))
	c.refuse(t, "17 servers", "Too many", edit(good, func(s m) { s["servers"] = seventeen }))
	c.refuse(t, "257 tools in total over 16 servers", "a profile version may offer at most 256 tools in total", edit(good, func(s m) {
		l := append([]any{}, sixteen...)
		l[0] = srv(0, 17)
		s["servers"] = l
	}))
	c.allow(t, "two servers of 128 tools (256 in total)", edit(good, func(s m) { s["servers"] = []any{srv(0, 128), srv(1, 128)} }))
	c.refuse(t, "three servers of 100 tools (300 in total)", "a profile version may offer at most 256 tools in total", edit(good, func(s m) { s["servers"] = []any{srv(0, 100), srv(1, 100), srv(2, 100)} }))
	c.refuse(t, "129 tools of one server", "Too many", edit(good, func(s m) { s["servers"] = []any{srv(0, 129)} }))
	c.refuse(t, "a server reference without a hash", "Required value", edit(good, func(s m) { delete(s["servers"].([]any)[0].(m)["toolServerVersion"].(m), "hash") }))
	c.refuse(t, "a malformed hash", "should match", edit(good, func(s m) { s["servers"].([]any)[0].(m)["toolServerVersion"].(m)["hash"] = "sha256:ABC" }))
	c.refuse(t, "a server version name without a dot", "should match", edit(good, func(s m) { s["servers"].([]any)[0].(m)["toolServerVersion"].(m)["name"] = "vulndb" }))
	c.refuse(t, "a change of a version", "a version cannot be changed: publish a new version", edit(good, func(s m) { s["codeMode"] = true }), good)
	c.refuse(t, "a change of the servers", "a version cannot be changed: publish a new version", edit(good, func(s m) { s["servers"].([]any)[0].(m)["tools"] = []any{"other"} }), good)
	c.allow(t, "the same spec again", good, good)
	big := edit(good, func(s m) { s["servers"] = sixteen })
	c.allow(t, "the largest version on update (self == oldSelf and the sum within the cost budget)", big, big)
}

// ---- ToolServer and ToolProfile ----

func TestItemCRDs(t *testing.T) {
	for _, tc := range []struct{ file, kind string }{{"toolserver.yaml", "ToolServer"}, {"toolprofile.yaml", "ToolProfile"}} {
		c := loadCRDFile(t, "services/control-plane/crd/"+tc.file)
		good := itemObj(tc.kind, "vulndb")
		c.allow(t, tc.kind+": a good item", good)
		c.allow(t, tc.kind+": a name of 40 characters", itemObj(tc.kind, strings.Repeat("a", 40)))
		c.refuse(t, tc.kind+": a name of 41 characters", "name must be at most 40 characters", itemObj(tc.kind, strings.Repeat("a", 41)))
		c.refuse(t, tc.kind+": a dotted name", "name must be a DNS label", itemObj(tc.kind, "vuln.db"))
		c.refuse(t, tc.kind+": an upper case name", "name must be a DNS label", itemObj(tc.kind, "VulnDB"))
		c.refuse(t, tc.kind+": a name that starts with a dash", "name must be a DNS label", itemObj(tc.kind, "-vulndb"))
		c.refuse(t, tc.kind+": sharing, even an empty one", "spec.sharing is not available yet", edit(good, func(s m) { s["sharing"] = m{} }))
		c.refuse(t, tc.kind+": sharing with a namespace", "spec.sharing is not available yet", edit(good, func(s m) { s["sharing"] = m{"namespaces": []any{"team-b"}} }))
		c.refuse(t, tc.kind+": no owner", "Required value", edit(good, func(s m) { delete(s, "owner") }))
		c.refuse(t, tc.kind+": no description", "Required value", edit(good, func(s m) { delete(s, "description") }))
		c.refuse(t, tc.kind+": a description of 513 characters", "Too long", edit(good, func(s m) { s["description"] = strings.Repeat("d", 513) }))
		c.allow(t, tc.kind+": a description of 512 characters", edit(good, func(s m) { s["description"] = strings.Repeat("d", 512) }))
		// an item may change (an owner, a description): it is not a version
		c.allow(t, tc.kind+": a change of the description", edit(good, func(s m) { s["description"] = "Changed" }), good)
		c.allow(t, tc.kind+": a change of the owner", edit(good, func(s m) { s["owner"] = m{"team": "other"} }), good)
	}
}

// ---- RegistryApproval ----

func TestRegistryApprovalCRD(t *testing.T) {
	c := loadCRDFile(t, "services/control-plane/crd/registryapproval.yaml")
	c.allow(t, "an Approved decision by a user", approvalObj("vulndb-1-4-0-ok"))
	c.allow(t, "an Approved decision by the platform", approvalObj("x", func(s m) { s["approver"] = m{"platform": m{}} }))
	c.allow(t, "a Retired decision with no hash", approvalObj("x", func(s m) { s["state"] = "Retired"; delete(s["subject"].(m), "hash") }))
	c.allow(t, "a Deprecated decision on a profile version", approvalObj("x", func(s m) {
		s["state"] = "Deprecated"
		s["subject"] = m{"kind": "ToolProfileVersion", "name": "lookup.3"}
	}))
	// append-only without the guard too: the CRDs stay when the registry switch is turned off, the policies do not
	good := approvalObj("vulndb-1-4-0-ok")
	c.allow(t, "an update that keeps the spec of an approval", good, good)
	c.refuse(t, "an approval edited from Retired into Approved", "a RegistryApproval cannot be changed", good,
		approvalObj("vulndb-1-4-0-ok", func(s m) { s["state"] = "Retired"; delete(s["subject"].(m), "hash") }))
	c.refuse(t, "a change of the reason of an approval", "a RegistryApproval cannot be changed", approvalObj("vulndb-1-4-0-ok", func(s m) { s["reason"] = "other" }), good)
	c.refuse(t, "Approved without a hash", "an Approved decision must carry subject.hash", approvalObj("x", func(s m) { delete(s["subject"].(m), "hash") }))
	c.refuse(t, "Retired with a hash", "subject.hash is only for an Approved decision", approvalObj("x", func(s m) { s["state"] = "Retired" }))
	c.refuse(t, "Deprecated with a hash", "subject.hash is only for an Approved decision", approvalObj("x", func(s m) { s["state"] = "Deprecated" }))
	c.refuse(t, "both a user and the platform", "set exactly one of user and platform", approvalObj("x", func(s m) { s["approver"] = m{"user": "bob", "platform": m{}} }))
	c.refuse(t, "neither a user nor the platform", "set exactly one of user and platform", approvalObj("x", func(s m) { s["approver"] = m{} }))
	c.refuse(t, "an automatic approver (slice 2)", "set exactly one of user and platform", approvalObj("x", func(s m) { s["approver"] = m{"automatic": m{}} }))
	c.refuse(t, "an unknown state", "Unsupported value", approvalObj("x", func(s m) { s["state"] = "Lapsed" }))
	c.refuse(t, "a subject kind that is not a version", "Unsupported value", approvalObj("x", func(s m) { s["subject"].(m)["kind"] = "ToolServer" }))
	c.refuse(t, "no reason", "Required value", approvalObj("x", func(s m) { delete(s, "reason") }))
	c.refuse(t, "an empty reason", "must be at least 1 character", approvalObj("x", func(s m) { s["reason"] = "" }))
	c.refuse(t, "a reason of 1025 characters", "Too long", approvalObj("x", func(s m) { s["reason"] = strings.Repeat("r", 1025) }))
	c.allow(t, "a reason of 1024 characters", approvalObj("x", func(s m) { s["reason"] = strings.Repeat("r", 1024) }))
	c.refuse(t, "a malformed hash", "should match", approvalObj("x", func(s m) { s["subject"].(m)["hash"] = "md5:abc" }))
}

// ---- AgentDefinition: toolProfileRef ----

func TestAgentDefinitionToolProfileRef(t *testing.T) {
	c := loadCRDFile(t, "services/control-plane/crd/agentdefinition.yaml")
	def := func(mod func(s m)) map[string]any {
		o := m{"apiVersion": "openagentix.io/v1alpha1", "kind": "AgentDefinition", "metadata": m{"name": "researcher", "namespace": "kagent"},
			"spec": m{"model": "claude-haiku", "instructions": "You help.", "toolProfile": "lookup"}}
		mod(o["spec"].(map[string]any))
		return o
	}
	c.allow(t, "toolProfile alone (unchanged)", def(func(s m) {}))
	c.allow(t, "toolProfileRef alone", def(func(s m) {
		delete(s, "toolProfile")
		s["toolProfileRef"] = m{"namespace": "security-tools", "name": "lookup", "version": "3"}
	}))
	c.allow(t, "toolProfileRef without a version", def(func(s m) {
		delete(s, "toolProfile")
		s["toolProfileRef"] = m{"namespace": "security-tools", "name": "lookup"}
	}))
	c.refuse(t, "both toolProfile and toolProfileRef", "set only one of toolProfile and toolProfileRef", def(func(s m) {
		s["toolProfileRef"] = m{"namespace": "security-tools", "name": "lookup"}
	}))
	c.refuse(t, "a toolProfileRef without a name", "Required value", def(func(s m) {
		delete(s, "toolProfile")
		s["toolProfileRef"] = m{"namespace": "security-tools"}
	}))
	c.refuse(t, "a toolProfileRef with a dotted name", "should match", def(func(s m) {
		delete(s, "toolProfile")
		s["toolProfileRef"] = m{"namespace": "security-tools", "name": "a.b"}
	}))
	c.refuse(t, "a toolProfileRef with a name of 41 characters", "Too long", def(func(s m) {
		delete(s, "toolProfile")
		s["toolProfileRef"] = m{"namespace": "security-tools", "name": strings.Repeat("a", 41)}
	}))
	c.refuse(t, "a toolProfileRef with an unknown field", "unknown field", def(func(s m) {
		delete(s, "toolProfile")
		s["toolProfileRef"] = m{"namespace": "security-tools", "name": "lookup", "hash": hashB}
	}))
}
