package api

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func obj(kind string, name string, spec map[string]any) map[string]any {
	return map[string]any{"apiVersion": APIVersion, "kind": kind, "metadata": map[string]any{"name": name, "namespace": "security-tools", "generation": float64(2)}, "spec": spec}
}

// The shapes of ADR 0033, section 2, decode into the Go types and encode back to the same JSON (no field is lost, none is invented).
func TestRegistrySpecsRoundTrip(t *testing.T) {
	remote := map[string]any{"toolServer": "vulndb", "version": "1.4.0", "publishedBy": "user:example-publisher",
		"source": map[string]any{"remote": map[string]any{"url": "https://mcp.vulndb.example/mcp", "transport": "streamable-http", "credential": map[string]any{"header": "Authorization", "key": "value"}}},
		"tools":  []any{map[string]any{"name": "query_vulnerability", "effect": "read"}}}
	tsv, err := ToolServerVersionFromObject(obj(ToolServerVersionKind, "vulndb.1.4.0", remote))
	if err != nil || tsv.Spec.Source.Remote == nil || tsv.Spec.Source.Image != nil || tsv.Spec.Tools[0].Effect != "read" || tsv.Metadata.Generation != 2 {
		t.Fatalf("%+v %v", tsv, err)
	}
	if got := roundTrip(t, tsv.Spec); !reflect.DeepEqual(got, remote) {
		t.Fatalf("round trip:\n got %v\nwant %v", got, remote)
	}
	image := map[string]any{"toolServer": "osv", "version": "chart-1a2b3c4d", "publishedBy": "system:serviceaccount:openagentix-system:applier",
		"source": map[string]any{"image": map[string]any{"reference": "ghcr.io/example/osv-mcp@sha256:" + strings.Repeat("a", 64), "port": float64(8080)}},
		"tools":  []any{map[string]any{"name": "q", "effect": "unknown"}}}
	tsv, err = ToolServerVersionFromObject(obj(ToolServerVersionKind, "osv.chart-1a2b3c4d", image))
	if err != nil || tsv.Spec.Source.Image == nil || tsv.Spec.Source.Image.Port != 8080 {
		t.Fatalf("%+v %v", tsv, err)
	}
	if got := roundTrip(t, tsv.Spec); !reflect.DeepEqual(got, image) {
		t.Fatalf("round trip:\n got %v\nwant %v", got, image)
	}
	prof := map[string]any{"toolProfile": "lookup", "version": "3", "publishedBy": "user:example-publisher", "codeMode": false,
		"servers": []any{map[string]any{"toolServerVersion": map[string]any{"namespace": "security-tools", "name": "vulndb.1.4.0", "hash": "sha256:" + strings.Repeat("b", 64)}, "tools": []any{"query_vulnerability"}}}}
	tpv, err := ToolProfileVersionFromObject(obj(ToolProfileVersionKind, "lookup.3", prof))
	if err != nil || tpv.Spec.CodeMode || tpv.Spec.Servers[0].ToolServerVersion.Name != "vulndb.1.4.0" {
		t.Fatalf("%+v %v", tpv, err)
	}
	if got := roundTrip(t, tpv.Spec); !reflect.DeepEqual(got, prof) {
		t.Fatalf("round trip:\n got %v\nwant %v", got, prof)
	}
	appr := map[string]any{"subject": map[string]any{"kind": "ToolServerVersion", "name": "vulndb.1.4.0", "hash": "sha256:" + strings.Repeat("b", 64)}, "state": "Approved",
		"approver": map[string]any{"platform": map[string]any{}}, "reason": "reviewed"}
	ra, err := RegistryApprovalFromObject(obj(RegistryApprovalKind, "vulndb-1-4-0-ok", appr))
	if err != nil || ra.Spec.Approver.Platform == nil || ra.Spec.Approver.User != "" {
		t.Fatalf("%+v %v", ra, err)
	}
	if got := roundTrip(t, ra.Spec); !reflect.DeepEqual(got, appr) {
		t.Fatalf("round trip:\n got %v\nwant %v", got, appr)
	}
	item := map[string]any{"description": "Looks up known vulnerabilities", "owner": map[string]any{"team": "security-tools"}}
	ts, err := ToolServerFromObject(obj(ToolServerKind, "vulndb", item))
	if err != nil || ts.Spec.Owner.Team != "security-tools" || ts.Spec.Sharing != nil {
		t.Fatalf("%+v %v", ts, err)
	}
	if got := roundTrip(t, ts.Spec); !reflect.DeepEqual(got, item) {
		t.Fatalf("round trip: %v", got)
	}
	if _, err := ToolProfileFromObject(obj(ToolProfileKind, "lookup", item)); err != nil {
		t.Fatal(err)
	}
}

func roundTrip(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestRegistryDecodeRefusesAnotherKindAndAnotherVersion(t *testing.T) {
	if _, err := ToolServerFromObject(obj(ToolProfileKind, "x", map[string]any{})); err == nil {
		t.Fatal("a ToolProfile is not a ToolServer")
	}
	o := obj(ToolServerKind, "x", map[string]any{})
	o["apiVersion"] = "openagentix.io/v1"
	if _, err := ToolServerFromObject(o); err == nil {
		t.Fatal("another API version is refused")
	}
}

func TestNameHelpers(t *testing.T) {
	for _, s := range []string{"vulndb", "a", "a-b", "1abc", strings.Repeat("a", 40)} {
		if !ValidItemName(s) {
			t.Errorf("%q is an item name", s)
		}
	}
	for _, s := range []string{"a.b", "-a", "a-", "A", "", strings.Repeat("a", 41), "a_b"} {
		if ValidItemName(s) {
			t.Errorf("%q is not an item name", s)
		}
	}
	for _, s := range []string{"1.4.0", "3", "chart-1a2b3c4d", strings.Repeat("1", 40)} {
		if !ValidVersion(s) {
			t.Errorf("%q is a version", s)
		}
	}
	for _, s := range []string{".1", "1.", "-1", "V1", "", strings.Repeat("1", 41)} {
		if ValidVersion(s) {
			t.Errorf("%q is not a version", s)
		}
	}
	if VersionObjectName("vulndb", "1.4.0") != "vulndb.1.4.0" {
		t.Fatal("<item>.<version>")
	}
	// a version string may hold dots, an item name may not: the first dot always splits the name
	item, v, ok := SplitVersionObjectName("vulndb.1.4.0")
	if !ok || item != "vulndb" || v != "1.4.0" {
		t.Fatalf("%q %q %v", item, v, ok)
	}
	if _, _, ok := SplitVersionObjectName("nodot"); ok {
		t.Fatal("no dot, no version")
	}
	if _, _, ok := SplitVersionObjectName("a.-b"); ok {
		t.Fatal("a bad version string")
	}
}

func TestHashAndStateShapes(t *testing.T) {
	if !ValidHash("sha256:"+strings.Repeat("0", 64)) || ValidHash("sha256:"+strings.Repeat("A", 64)) || ValidHash("sha256:abc") || ValidHash("") {
		t.Fatal("sha256: and 64 lower case hex characters")
	}
	if !reflect.DeepEqual(VersionStates, []string{"Draft", "Approved", "Deprecated", "Lapsed", "Retired"}) {
		t.Fatal(VersionStates)
	}
	// the most restrictive decision wins: Retired, then Deprecated, then Approved
	if !(StateRank(StateRetired) > StateRank(StateDeprecated) && StateRank(StateDeprecated) > StateRank(StateApproved)) {
		t.Fatal("rank")
	}
}

func TestRegistryStatusSetConditionKeepsTheTransitionTimeAndPatchHasEveryList(t *testing.T) {
	var s ToolServerStatus
	s.SetCondition(Condition{Type: CondReady, Status: "False", Reason: "AwaitingApproval"}, "2026-12-28T10:00:00Z", 1)
	s.SetCondition(Condition{Type: CondReady, Status: "False", Reason: "AwaitingApproval", Message: "x"}, "2026-12-28T11:00:00Z", 2)
	if c := s.Condition(CondReady); c.LastTransitionTime != "2026-12-28T10:00:00Z" || c.ObservedGeneration != 2 {
		t.Fatalf("%+v", c)
	}
	st := s.Patch()["status"].(map[string]any)
	if _, ok := st["conditions"].([]any); !ok {
		t.Fatalf("conditions is an empty list, never null: %v", st)
	}
	var v ToolServerVersionStatus
	p := v.Patch()["status"].(map[string]any)
	if a, ok := p["approvals"].([]any); !ok || a == nil {
		t.Fatalf("approvals is an empty list, never null: %v", p)
	}
}

// The reasons of the ADR (section 2, "Conditions"): the promise of each kind and the table, one condition at a time.
func TestRegistryReasonTables(t *testing.T) {
	cases := map[string]map[string][]string{
		ToolServerKind:         {CondReady: {"Ready", "AwaitingApproval", "AllRetired", "NamespaceTerminating", "Blocked", "NotReachable", "ReachabilityUnknown", "Unknown"}, CondSynced: {"Synced", "TransientError"}},
		ToolServerVersionKind:  {CondAccepted: {"Accepted", "PolicyViolation", "OriginNotAllowed", "ReferenceNotFound", "HashMismatch", "Blocked", "Unknown"}},
		ToolProfileVersionKind: {CondAccepted: {"Accepted", "PolicyViolation", "ReferenceNotFound", "HashMismatch", "Blocked", "Unknown"}},
		ToolProfileKind:        {CondReady: {"Ready", "AwaitingApproval", "AllRetired", "ServerRetired", "NamespaceTerminating", "Blocked", "ReferenceNotFound", "HashMismatch", "PolicyViolation", "Lapsed", "Unknown", "NotRendered", "RenderRefused", "GatewayNotReady", "GatewayUnknown"}, CondSynced: {"Synced", "TransientError"}},
		RegistryApprovalKind:   {CondAccepted: {"Accepted", "SubjectNotFound", "HashMismatch", "SelfApproval", "SharedIdentity", "PlatformApprovalNotAllowed", "PolicyViolation", "NotConsidered", "Unknown"}},
	}
	for kind, byCond := range cases {
		for cond, want := range byCond {
			var got []string
			for _, r := range RegistryReasonsFor(kind, cond) {
				got = append(got, r.Reason)
				if r.Meaning == "" || (r.Status != "True" && r.Status != "False" && r.Status != "Unknown") {
					t.Errorf("%s %s %s: %+v", kind, cond, r.Reason, r)
				}
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s %s: got %v, want %v", kind, cond, got, want)
			}
		}
	}
	if !ValidRegistryReason(ToolServerKind, CondReady, "NotReachable") || ValidRegistryReason(ToolServerKind, CondReady, "SelfApproval") || ValidRegistryReason("Nope", CondReady, "Ready") {
		t.Fatal("a reason belongs to one kind and one condition")
	}
	// ReachabilityUnknown, GatewayUnknown are the only Unknown reasons: "unknown, never a guess"
	for _, r := range append(RegistryReasonsFor(ToolServerKind, CondReady), RegistryReasonsFor(ToolProfileKind, CondReady)...) {
		if strings.HasSuffix(r.Reason, "Unknown") && r.Status != "Unknown" {
			t.Errorf("%s must be Unknown", r.Reason)
		}
	}
}

// The kinds say how many bytes the largest object holds (ADR 0033, "Size limits"): the arithmetic is a test so a change of a limit shows.
func TestSizeArithmeticOfTheADR(t *testing.T) {
	spec := MaxServerTools*(MaxToolNameLength+36) + MaxURLLength
	if spec > 32<<10 {
		t.Fatalf("a ToolServerVersion spec of %d bytes is over 32 KiB", spec)
	}
	prof := MaxProfileTools*(MaxToolNameLength+36) + MaxProfileServers*200
	if prof > 32<<10 {
		t.Fatalf("a ToolProfileVersion spec of %d bytes is over 32 KiB", prof)
	}
	if MaxProfileTools != MaxServerTools || MaxProfileServers != 16 || MaxToolsPerReference != 128 {
		t.Fatal("limits of the ADR")
	}
}

func TestRegistryPublicStatusFieldsAreTheContractWithoutController(t *testing.T) {
	for kind, fields := range RegistryPublicStatusFields {
		for _, f := range fields {
			if f == "controller" {
				t.Errorf("%s: controller is not public", kind)
			}
		}
		if !contains(fields, "conditions") || !contains(fields, "observedGeneration") {
			t.Errorf("%s: conditions and observedGeneration are in every status", kind)
		}
	}
	if len(RegistryPublicStatusFields) != 5 {
		t.Fatal("five kinds")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
