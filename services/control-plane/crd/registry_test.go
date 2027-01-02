package crd

// Tests of the registry CRDs of ADR 0033, slice 1: ToolServer, ToolServerVersion, ToolProfile, ToolProfileVersion, RegistryApproval, and the one field
// the ADR adds to AgentDefinition (toolProfileRef). Like the other CRD tests they read the YAML through yq and skip when yq is missing. The rules
// themselves (the CEL of the schema) are executed against objects in hack/ci/guardtest (make test-guard) and on a real API server in
// hack/ci/apiserver-test.sh.

import (
	"encoding/json"
	"os/exec"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

type regKind struct {
	file, kind, plural, short string
	version                   bool // a version kind: immutable spec
	item                      bool
}

var regKinds = []regKind{
	{"toolserver.yaml", "ToolServer", "toolservers", "ots", false, true},
	{"toolserverversion.yaml", "ToolServerVersion", "toolserverversions", "otsv", true, false},
	{"toolprofile.yaml", "ToolProfile", "toolprofiles", "otp", false, true},
	{"toolprofileversion.yaml", "ToolProfileVersion", "toolprofileversions", "otpv", true, false},
	{"registryapproval.yaml", "RegistryApproval", "registryapprovals", "ora", false, false},
}

func loadFile(t *testing.T, file string) map[string]any {
	t.Helper()
	if _, err := exec.LookPath("yq"); err != nil {
		t.Skip("yq not installed")
	}
	out, err := exec.Command("yq", "-c", ".", file).Output()
	if err != nil {
		t.Fatalf("yq %s: %v", file, err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func ver0(t *testing.T, c map[string]any) any { return dig(t, c, "spec", "versions").([]any)[0] }

func schemaOf(t *testing.T, c map[string]any) map[string]any {
	return dig(t, ver0(t, c), "schema", "openAPIV3Schema").(map[string]any)
}

func TestRegistryCRDIdentity(t *testing.T) {
	seen := map[string]bool{}
	for _, k := range regKinds {
		c := loadFile(t, k.file)
		spec := dig(t, c, "spec").(map[string]any)
		n := spec["names"].(map[string]any)
		if spec["group"] != "openagentix.io" || spec["scope"] != "Namespaced" || n["kind"] != k.kind || n["plural"] != k.plural || n["shortNames"].([]any)[0] != k.short {
			t.Errorf("%s: %v", k.kind, spec)
		}
		if dig(t, c, "metadata", "name") != k.plural+".openagentix.io" {
			t.Errorf("%s: CRD name %v", k.kind, dig(t, c, "metadata", "name"))
		}
		v := ver0(t, c).(map[string]any)
		if v["name"] != "v1alpha1" || v["served"] != true || v["storage"] != true {
			t.Errorf("%s: %v", k.kind, v)
		}
		if _, ok := dig(t, v, "subresources").(map[string]any)["status"]; !ok {
			t.Errorf("%s: status subresource", k.kind)
		}
		if n := len(spec["versions"].([]any)); n != 1 {
			t.Errorf("%s: %d versions", k.kind, n)
		}
		if seen[k.short] {
			t.Errorf("short name %s twice", k.short)
		}
		seen[k.short] = true
	}
}

// ADR 0033 names these in the Go package too; the CRD and the constants must agree.
func TestRegistryKindNamesAgreeWithTheGoPackage(t *testing.T) {
	got := map[string]string{}
	for _, k := range regKinds {
		got[k.kind] = k.plural
	}
	want := map[string]string{
		api.ToolServerKind: api.ToolServerPlural, api.ToolServerVersionKind: api.ToolServerVersionPlural,
		api.ToolProfileKind: api.ToolProfilePlural, api.ToolProfileVersionKind: api.ToolProfileVersionPlural,
		api.RegistryApprovalKind: api.RegistryApprovalPlural,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("CRDs %v, Go %v", got, want)
	}
}

// The API server refuses a CRD that describes metadata beyond {type: object} (CLAUDE.md, "Pitfalls").
func TestRegistryCRDsDoNotDescribeMetadata(t *testing.T) {
	for _, k := range regKinds {
		md := dig(t, schemaOf(t, loadFile(t, k.file)), "properties", "metadata").(map[string]any)
		if !reflect.DeepEqual(md, map[string]any{"type": "object"}) {
			t.Errorf("%s: metadata must be exactly {type: object}, got %v", k.kind, md)
		}
	}
}

func walk(n any, path string, f func(path string, m map[string]any)) {
	switch x := n.(type) {
	case map[string]any:
		f(path, x)
		for k, v := range x {
			walk(v, path+"/"+k, f)
		}
	case []any:
		for i, v := range x {
			walk(v, path+"/"+string(rune('0'+i%10)), f)
		}
	}
}

// Every enum value is a string (YAML 1.1 reads an unquoted yes, no or true as a boolean, and Helm reads these files).
func TestRegistryEnumsAreStrings(t *testing.T) {
	for _, k := range regKinds {
		walk(loadFile(t, k.file), k.kind, func(p string, m map[string]any) {
			if e, ok := m["enum"].([]any); ok {
				for _, v := range e {
					if _, isStr := v.(string); !isStr {
						t.Errorf("%s: enum value %v (%T) is not a string: quote it", p, v, v)
					}
				}
			}
		})
	}
	// and the one place where it matters: status.reachable is the strings "true", "false", "unknown"
	sv := dig(t, schemaOf(t, loadFile(t, "toolserverversion.yaml")), "properties", "status", "properties", "reachable", "enum")
	if !reflect.DeepEqual(sv, []any{"true", "false", "unknown"}) {
		t.Fatalf("reachable: %v", sv)
	}
}

// The content hash is over the stored spec: no defaults, no float fields ("integers only"), nothing unbounded (the cost budget of the API server).
func TestVersionKindsHaveNoDefaultsNoFloatsAndEveryStringAndListIsBounded(t *testing.T) {
	for _, k := range regKinds {
		if !k.version {
			continue
		}
		spec := dig(t, schemaOf(t, loadFile(t, k.file)), "properties", "spec")
		walk(spec, k.kind+".spec", func(p string, m map[string]any) {
			if _, ok := m["default"]; ok {
				t.Errorf("%s: a version kind has no defaults (the hash is over what was written)", p)
			}
			if m["type"] == "number" {
				t.Errorf("%s: no float fields in a version kind (integers only)", p)
			}
			if m["type"] == "integer" && m["format"] == nil {
				t.Errorf("%s: an integer needs a format (int32)", p)
			}
			if m["type"] == "string" && m["maxLength"] == nil && m["enum"] == nil {
				t.Errorf("%s: a string needs maxLength", p)
			}
			if m["type"] == "array" && m["maxItems"] == nil {
				t.Errorf("%s: a list needs maxItems", p)
			}
			if _, ok := m["x-kubernetes-preserve-unknown-fields"]; ok {
				t.Errorf("%s: a version kind spec has no open objects", p)
			}
		})
	}
}

func TestVersionKindsAreImmutableByASchemaRule(t *testing.T) {
	for _, k := range regKinds {
		rules, _ := dig(t, schemaOf(t, loadFile(t, k.file)), "properties", "spec").(map[string]any)["x-kubernetes-validations"].([]any)
		found := false
		for _, r := range rules {
			m := r.(map[string]any)
			if m["rule"] == "self == oldSelf" {
				found = true
				if k.file != "registryapproval.yaml" && !strings.Contains(m["message"].(string), "publish a new version") {
					t.Errorf("%s: the refusal must say what to do: %v", k.kind, m["message"])
				}
			}
		}
		if found != (k.version || k.file == "registryapproval.yaml") {
			t.Errorf("%s: self == oldSelf on spec: got %v, want %v", k.kind, found, k.version)
		}
	}
}

func rulesOf(t *testing.T, node any) []string {
	var out []string
	l, _ := node.(map[string]any)["x-kubernetes-validations"].([]any)
	for _, r := range l {
		out = append(out, r.(map[string]any)["rule"].(string))
	}
	return out
}

func TestNameRules(t *testing.T) {
	for _, k := range regKinds {
		s := schemaOf(t, loadFile(t, k.file))
		joined := strings.Join(rulesOf(t, s), "\n")
		switch {
		case k.item:
			if !strings.Contains(joined, "self.metadata.name.size() <= 40") {
				t.Errorf("%s: an item name is at most 40 characters", k.kind)
			}
			// a DNS label: no dot
			if !strings.Contains(joined, "matches('^[a-z0-9]([-a-z0-9]*[a-z0-9])?$')") {
				t.Errorf("%s: an item name is a DNS label without dots: %s", k.kind, joined)
			}
		case k.version:
			item := "toolServer"
			if k.kind == "ToolProfileVersion" {
				item = "toolProfile"
			}
			if !strings.Contains(joined, "self.metadata.name == self.spec."+item+" + '.' + self.spec.version") {
				t.Errorf("%s: the name must equal <item>.<version>: %s", k.kind, joined)
			}
			props := dig(t, s, "properties", "spec", "properties").(map[string]any)
			if dig(t, props, item, "maxLength") != float64(api.MaxItemNameLength) || dig(t, props, "version", "maxLength") != float64(api.MaxVersionLength) {
				t.Errorf("%s: item name and version are at most 40 characters", k.kind)
			}
			if dig(t, props, item, "pattern") != api.ItemNamePattern || dig(t, props, "version", "pattern") != api.VersionPattern {
				t.Errorf("%s: patterns differ from the Go ones: %v %v", k.kind, dig(t, props, item, "pattern"), dig(t, props, "version", "pattern"))
			}
		}
	}
	// the Go patterns accept and refuse what the ADR says
	item, ver := regexp.MustCompile(api.ItemNamePattern), regexp.MustCompile(api.VersionPattern)
	for s, ok := range map[string]bool{"vulndb": true, "a": true, "a-b": true, "1abc": true, "a.b": false, "-a": false, "a-": false, "A": false, "": false} {
		if item.MatchString(s) != ok {
			t.Errorf("item name %q: want %v", s, ok)
		}
	}
	for s, ok := range map[string]bool{"1.4.0": true, "3": true, "chart-1a2b3c4d": true, "rc.1-x": true, ".1": false, "1.": false, "-1": false, "V1": false, "": false, "a_b": false} {
		if ver.MatchString(s) != ok {
			t.Errorf("version %q: want %v", s, ok)
		}
	}
}

func TestSizeLimitsOfTheADR(t *testing.T) {
	tsv := dig(t, schemaOf(t, loadFile(t, "toolserverversion.yaml")), "properties", "spec", "properties")
	if dig(t, tsv, "tools", "maxItems") != float64(api.MaxServerTools) || dig(t, tsv, "tools", "minItems") != float64(1) {
		t.Error("tools: 1 to 256")
	}
	if dig(t, tsv, "tools", "items", "properties", "name", "maxLength") != float64(api.MaxToolNameLength) {
		t.Error("a tool name is at most 64 characters")
	}
	if dig(t, tsv, "source", "properties", "remote", "properties", "url", "maxLength") != float64(api.MaxURLLength) {
		t.Error("a URL is at most 1008 bytes (1000 after the scheme, ADR 0033 Amendment 9)")
	}
	tpv := dig(t, schemaOf(t, loadFile(t, "toolprofileversion.yaml")), "properties", "spec", "properties")
	if dig(t, tpv, "servers", "maxItems") != float64(api.MaxProfileServers) || dig(t, tpv, "servers", "items", "properties", "tools", "maxItems") != float64(api.MaxToolsPerReference) {
		t.Error("servers: 1 to 16, tools per reference at most 128")
	}
	if !strings.Contains(strings.Join(rulesOf(t, dig(t, schemaOf(t, loadFile(t, "toolprofileversion.yaml")), "properties", "spec")), "\n"), "sum() <= 256") {
		t.Error("at most 256 tools in total, by a rule on the sum")
	}
	if api.MaxProfileTools != 256 {
		t.Error("the Go limit")
	}
	for _, f := range []string{"toolserver.yaml", "toolprofile.yaml"} {
		if dig(t, schemaOf(t, loadFile(t, f)), "properties", "spec", "properties", "description", "maxLength") != float64(api.MaxDescriptionLength) {
			t.Errorf("%s: description at most 512", f)
		}
	}
	ra := dig(t, schemaOf(t, loadFile(t, "registryapproval.yaml")), "properties", "spec", "properties")
	if dig(t, ra, "reason", "maxLength") != float64(api.MaxReasonLength) {
		t.Error("reason at most 1024")
	}
}

func TestSourceIsExactlyOneAndTheImageIsPinnedByDigest(t *testing.T) {
	src := dig(t, schemaOf(t, loadFile(t, "toolserverversion.yaml")), "properties", "spec", "properties", "source")
	if r := rulesOf(t, src); len(r) != 1 || !strings.Contains(r[0], "== 1") || !strings.Contains(r[0], "self.remote") || !strings.Contains(r[0], "self.image") {
		t.Fatalf("exactly one of remote and image: %v", r)
	}
	ref := dig(t, src, "properties", "image", "properties", "reference", "pattern").(string)
	re := regexp.MustCompile(ref)
	d := "@sha256:" + strings.Repeat("a", 64)
	for s, ok := range map[string]bool{"ghcr.io/example/osv-mcp" + d: true, "registry.local:5000/oa/x" + d: true, "ghcr.io/example/osv-mcp:1.0": false, "ghcr.io/example/osv-mcp": false, "ghcr.io/example/osv-mcp@sha256:abc": false, "osv-mcp" + d: false, "ghcr.io/Example/x" + d: false} {
		if re.MatchString(s) != ok {
			t.Errorf("image %q: want %v", s, ok)
		}
	}
	url := regexp.MustCompile(dig(t, src, "properties", "remote", "properties", "url", "pattern").(string))
	for s, ok := range map[string]bool{"https://mcp.vulndb.example/mcp": true, "http://svc.ns.svc:8080/mcp": true, "https://h/p?a=1&b=<x>": true, "https://user:pw@h/mcp": false, "https://user@h/mcp": false, "ftp://h/mcp": false, "https://": false, "https://h /x": false} {
		if url.MatchString(s) != ok {
			t.Errorf("url %q: want %v", s, ok)
		}
	}
	// the transport and the effect are closed lists
	if !reflect.DeepEqual(dig(t, src, "properties", "remote", "properties", "transport", "enum"), []any{"streamable-http", "sse"}) {
		t.Error("transport")
	}
}

func TestSharingIsReservedAndRefusedOnBothItems(t *testing.T) {
	for _, f := range []string{"toolserver.yaml", "toolprofile.yaml"} {
		sp := dig(t, schemaOf(t, loadFile(t, f)), "properties", "spec")
		if _, ok := dig(t, sp, "properties").(map[string]any)["sharing"]; !ok {
			t.Errorf("%s: spec.sharing is a reserved field: the schema describes it", f)
		}
		r := rulesOf(t, sp)
		if len(r) != 1 || r[0] != "!has(self.sharing)" {
			t.Errorf("%s: spec.sharing must be refused: %v", f, r)
		}
		m := sp.(map[string]any)["x-kubernetes-validations"].([]any)[0].(map[string]any)["message"].(string)
		if !strings.Contains(m, "not available yet") {
			t.Errorf("%s: the refusal says 'not available yet': %q", f, m)
		}
	}
}

func TestApprovalRules(t *testing.T) {
	sp := dig(t, schemaOf(t, loadFile(t, "registryapproval.yaml")), "properties", "spec")
	joined := strings.Join(rulesOf(t, sp), "\n")
	if !strings.Contains(joined, "self.state != 'Approved' || has(self.subject.hash)") || !strings.Contains(joined, "self.state == 'Approved' || !has(self.subject.hash)") {
		t.Errorf("hash is required for Approved and refused otherwise: %s", joined)
	}
	if !strings.Contains(joined, "self == oldSelf") {
		t.Error("an approval is append-only by a schema rule too: the CRDs stay when the registry switch is turned off, the guard does not")
	}
	var msgs []string
	for _, r := range dig(t, sp, "x-kubernetes-validations").([]any) {
		msgs = append(msgs, r.(map[string]any)["message"].(string))
	}
	if !strings.Contains(strings.Join(msgs, "\n"), "a RegistryApproval cannot be changed: create another one") {
		t.Errorf("the refusal sentence of the approval rule: %v", msgs)
	}
	ap := dig(t, sp, "properties", "approver")
	if r := rulesOf(t, ap); len(r) != 1 || !strings.Contains(r[0], "self.user") || !strings.Contains(r[0], "self.platform") {
		t.Errorf("exactly one of user and platform: %v", r)
	}
	props := dig(t, sp, "properties").(map[string]any)
	if !reflect.DeepEqual(dig(t, props, "state", "enum"), []any{"Approved", "Deprecated", "Retired"}) {
		t.Error("state")
	}
	if !reflect.DeepEqual(dig(t, props, "subject", "properties", "kind", "enum"), []any{"ToolServerVersion", "ToolProfileVersion"}) {
		t.Error("subject.kind")
	}
	req := dig(t, sp, "required").([]any)
	if !reflect.DeepEqual(req, []any{"subject", "state", "approver", "reason"}) {
		t.Errorf("required: %v", req)
	}
}

// The status contract of every registry kind: observedGeneration, conditions, the kind's facts, and the private block under controller.
func TestRegistryStatusShape(t *testing.T) {
	want := map[string][]string{
		"ToolServer":         {"conditions", "controller", "observedGeneration", "usedBy", "versions"},
		"ToolServerVersion":  {"approvals", "conditions", "controller", "credentialSecret", "hash", "observedGeneration", "reachable", "state"},
		"ToolProfile":        {"conditions", "controller", "observedGeneration", "servedVersion", "usedBy"},
		"ToolProfileVersion": {"approvals", "conditions", "controller", "gateway", "hash", "observedGeneration", "state", "tools"},
		"RegistryApproval":   {"approvedVia", "conditions", "controller", "evaluatedMode", "observedGeneration"},
	}
	for _, k := range regKinds {
		props := dig(t, schemaOf(t, loadFile(t, k.file)), "properties", "status", "properties").(map[string]any)
		var got []string
		for p := range props {
			got = append(got, p)
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, want[k.kind]) {
			t.Errorf("%s: status fields %v, want %v", k.kind, got, want[k.kind])
		}
		if dig(t, props, "conditions", "x-kubernetes-list-type") != "map" {
			t.Errorf("%s: conditions are a list map keyed by type", k.kind)
		}
		cs := dig(t, props, "conditions", "items", "properties", "status", "enum")
		if !reflect.DeepEqual(cs, []any{"True", "False", "Unknown"}) {
			t.Errorf("%s: condition status %v", k.kind, cs)
		}
	}
	// the status written by the controller (api.RegistryStatusFields) is in every schema
	for kind, fields := range api.RegistryPublicStatusFields {
		for _, k := range regKinds {
			if k.kind != kind {
				continue
			}
			props := dig(t, schemaOf(t, loadFile(t, k.file)), "properties", "status", "properties").(map[string]any)
			for _, f := range fields {
				if _, ok := props[f]; !ok {
					t.Errorf("%s: public status field %s is not in the CRD", kind, f)
				}
			}
		}
	}
}

// ---- AgentDefinition: toolProfileRef (ADR 0033, section 5) ----

func TestToolProfileRefBesideTheStringAndNeverBoth(t *testing.T) {
	c := load(t)
	sp := dig(t, ver0(t, c), "schema", "openAPIV3Schema", "properties", "spec")
	props := dig(t, sp, "properties").(map[string]any)
	if dig(t, props, "toolProfile", "type") != "string" || dig(t, props, "toolProfile", "maxLength") != float64(20) {
		t.Fatal("toolProfile (the string) stays as it was")
	}
	ref := dig(t, props, "toolProfileRef")
	if dig(t, ref, "type") != "object" || !reflect.DeepEqual(dig(t, ref, "required"), []any{"namespace", "name"}) {
		t.Fatalf("toolProfileRef is {namespace, name, version?}: %v", ref)
	}
	rp := dig(t, ref, "properties").(map[string]any)
	if len(rp) != 3 || dig(t, rp, "namespace", "maxLength") != float64(63) || dig(t, rp, "name", "maxLength") != float64(api.MaxItemNameLength) || dig(t, rp, "version", "maxLength") != float64(api.MaxVersionLength) {
		t.Fatalf("toolProfileRef properties: %v", rp)
	}
	if dig(t, rp, "name", "pattern") != api.ItemNamePattern || dig(t, rp, "version", "pattern") != api.VersionPattern {
		t.Fatal("name and version follow the registry's name rules")
	}
	found := false
	for _, r := range dig(t, sp, "x-kubernetes-validations").([]any) {
		m := r.(map[string]any)
		if m["rule"] == "!(has(self.toolProfile) && has(self.toolProfileRef))" {
			found = true
			if !strings.Contains(m["message"].(string), "set only one of toolProfile and toolProfileRef") {
				t.Errorf("message: %v", m["message"])
			}
		}
	}
	if !found {
		t.Fatal("setting both toolProfile and toolProfileRef must be refused by a schema rule")
	}
}

// A schema keyword "description" is always a string. A flow mapping such as {description: Say what, in two words} parses as a map with an odd key, which only
// a real API server refuses ("field not declared in schema"); this test finds it offline.
func TestRegistryCRDDescriptionsAreStrings(t *testing.T) {
	var walk func(path string, v any, inProperties bool)
	walk = func(path string, v any, inProperties bool) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if c == nil || strings.ContainsAny(k, " ,") {
					t.Errorf("%s: odd key %q (value %v): a flow mapping was split by a comma or a colon; quote the text", path, k, c)
				}
				if k == "description" && !inProperties {
					if _, ok := c.(string); !ok {
						t.Errorf("%s: the keyword description is %T, not a string (quote it: a comma or a colon splits a flow mapping)", path, c)
					}
					continue
				}
				walk(path+"."+k, c, k == "properties" && !inProperties)
			}
		case []any:
			for i, c := range x {
				walk(path+"[]", c, false)
				_ = i
			}
		}
	}
	for _, k := range regKinds {
		walk(k.file, loadFile(t, k.file), false)
	}
}
