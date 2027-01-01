package catalog

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

const registryGood = `{"maxAgents": 1, "registry": {
  "platformNamespace": "openagentix-system",
  "namespaces": ["openagentix-system", "team-a"],
  "approval": {"defaultMode": "self", "namespaces": {"team-a": {"mode": "two-person", "approverContact": "payments platform team", "strictFrom": "2027-01-15"}}},
  "platformApproverIdentities": ["system:serviceaccount:openagentix-system:applier"],
  "breakGlassIdentities": ["root-admin"],
  "gitOpsIdentities": ["system:serviceaccount:argocd:applier"],
  "blocked": {"digests": ["sha256:` + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + `"], "origins": ["https://evil.example", "http://10.0.0.5:8080"]}
}}`

func TestPolicyWithoutRegistryHasNone(t *testing.T) {
	p, err := LoadPolicy(write(t, `{"maxAgents": 1}`))
	if err != nil || p.Registry != nil {
		t.Fatalf("the registry block is absent by default (the registry is off): %+v %v", p.Registry, err)
	}
}

func TestPolicyRegistryLoads(t *testing.T) {
	p, err := LoadPolicy(write(t, registryGood))
	if err != nil {
		t.Fatal(err)
	}
	r := p.Registry
	if r == nil || r.PlatformNamespace != "openagentix-system" || len(r.Namespaces) != 2 || r.Approval.DefaultMode != "self" {
		t.Fatalf("%+v", r)
	}
	if len(r.Blocked.Origins) != 2 || len(r.Blocked.Digests) != 1 || len(r.GitOpsIdentities) != 1 {
		t.Fatalf("%+v", r)
	}
	ns := r.Approval.Namespaces["team-a"]
	got, ok := ns.StrictFromTime()
	if !ok || !got.Equal(time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("the date of the mode entry: %v %v", got, ok)
	}
	pol := r.RegistryPolicy()
	if len(pol.DenyOrigins) != 2 || len(pol.DenyDigests) != 1 || len(pol.GitOps) != 1 || len(pol.BreakGlass) != 1 || len(pol.PlatformApprovers) != 1 {
		t.Fatalf("the decision logic's policy is not filled: %+v", pol)
	}
}

func TestPolicyRegistryDateForms(t *testing.T) {
	for _, d := range []string{"2027-01-15", "2027-01-15T10:30:00Z", "2027-01-15T10:30:00+02:00"} {
		p, err := LoadPolicy(write(t, strings.Replace(registryGood, `"2027-01-15"`, `"`+d+`"`, 1)))
		if err != nil {
			t.Fatalf("%s: %v", d, err)
		}
		if _, ok := p.Registry.Approval.Namespaces["team-a"].StrictFromTime(); !ok {
			t.Fatalf("%s: no time", d)
		}
	}
}

// An entry that has no normal form blocks nothing. It is a hard refusal of the whole policy, never a warning, and the message names the list and the entry.
func TestPolicyRegistryRefusals(t *testing.T) {
	cases := map[string]struct{ from, to, want string }{
		"origin with a wildcard":            {`"https://evil.example"`, `"https://*.evil.example"`, `registry.blocked.origins entry "https://*.evil.example"`},
		"origin without a scheme":           {`"https://evil.example"`, `"evil.example"`, `registry.blocked.origins entry "evil.example"`},
		"origin with a path":                {`"https://evil.example"`, `"https://evil.example/mcp"`, `registry.blocked.origins entry "https://evil.example/mcp"`},
		"origin with a non ASCII host":      {`"https://evil.example"`, `"https://exämple.test"`, `registry.blocked.origins entry`},
		"origin with the scheme ftp":        {`"https://evil.example"`, `"ftp://evil.example"`, `registry.blocked.origins entry "ftp://evil.example"`},
		"origin with the scheme ws":         {`"https://evil.example"`, `"ws://evil.example"`, `registry.blocked.origins entry "ws://evil.example"`},
		"origin with an odd scheme":         {`"https://evil.example"`, `"custom+x.y://evil.example"`, `registry.blocked.origins entry "custom+x.y://evil.example"`},
		"empty default mode":                {`"defaultMode": "self"`, `"defaultMode": ""`, `registry.approval.defaultMode ""`},
		"empty namespace mode":              {`"mode": "two-person"`, `"mode": ""`, `registry.approval.namespaces.team-a.mode ""`},
		"policy mode has its message":       {`"defaultMode": "self"`, `"defaultMode": "policy"`, "the mode policy follows in release 0.5 and is refused"},
		"policy mode of a namespace":        {`"mode": "two-person"`, `"mode": "policy"`, "the mode policy follows in release 0.5 and is refused"},
		"negative quota":                    {`"blocked":`, `"quota": {"registryApprovals": -1}, "blocked":`, "registry.quota.registryApprovals"},
		"origin with a leading zero":        {`"http://10.0.0.5:8080"`, `"http://010.0.0.5:8080"`, `registry.blocked.origins entry "http://010.0.0.5:8080"`},
		"digest without the prefix":         {`"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, `"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, "registry.blocked.digests entry"},
		"digest too short":                  {`"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, `"sha256:aa"`, `registry.blocked.digests entry "sha256:aa"`},
		"digest upper case":                 {`"sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"`, `"sha256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"`, "registry.blocked.digests entry"},
		"unknown mode":                      {`"defaultMode": "self"`, `"defaultMode": "any"`, "defaultMode"},
		"mode policy is not built":          {`"defaultMode": "self"`, `"defaultMode": "policy"`, "defaultMode"},
		"namespace mode unknown":            {`"mode": "two-person"`, `"mode": "x"`, "approval.namespaces"},
		"bad date":                          {`"2027-01-15"`, `"15/01/2027"`, "strictFrom"},
		"namespace not a name":              {`"team-a"]`, `"Team_A"]`, "registry.namespaces"},
		"namespace twice":                   {`"team-a"]`, `"openagentix-system"]`, "registry.namespaces"},
		"platform namespace not served":     {`"namespaces": ["openagentix-system", "team-a"]`, `"namespaces": ["team-a"]`, "platformNamespace"},
		"no platform namespace":             {`"platformNamespace": "openagentix-system",`, ``, "platformNamespace"},
		"identity with a space":             {`"root-admin"`, `"root admin"`, "breakGlassIdentities"},
		"applier of a served namespace":     {`"system:serviceaccount:argocd:applier"`, `"system:serviceaccount:team-a:ci"`, `registry.gitOpsIdentities entry "system:serviceaccount:team-a:ci" is a ServiceAccount of the served namespace team-a`},
		"applier of the platform namespace": {`"system:serviceaccount:argocd:applier"`, `"system:serviceaccount:openagentix-system:default"`, `registry.gitOpsIdentities entry "system:serviceaccount:openagentix-system:default" is a ServiceAccount of the served namespace openagentix-system`},
		"identity twice":                    {`"root-admin"`, `"root-admin", "root-admin"`, "breakGlassIdentities"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(registryGood, c.from) {
				t.Fatalf("test is broken: %q not in the base policy", c.from)
			}
			_, err := LoadPolicy(write(t, strings.Replace(registryGood, c.from, c.to, 1)))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want an error naming %q, got %v", c.want, err)
			}
		})
	}
}

func TestPolicyRegistryUnknownKeyIsRefused(t *testing.T) {
	_, err := LoadPolicy(write(t, strings.Replace(registryGood, `"blocked":`, `"blokced": {}, "blocked":`, 1)))
	if err == nil {
		t.Fatal("an unknown key of the registry policy must be refused (a typo in a deny list would block nothing)")
	}
}

func TestPolicyRegistryQuotaDefaultsAreTheTargetsOfTheADR(t *testing.T) {
	p, err := LoadPolicy(write(t, strings.Replace(registryGood, `"blocked":`, `"quota": {"registryApprovals": 70000}, "blocked":`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	q := p.Registry.Quota
	got := []int{q.MaxObjects(api.ToolServerKind), q.MaxObjects(api.ToolServerVersionKind), q.MaxObjects(api.ToolProfileKind), q.MaxObjects(api.ToolProfileVersionKind), q.MaxObjects(api.RegistryApprovalKind)}
	if want := []int{1000, 10000, 2000, 10000, 70000}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

// ---- the origin allow-list (ADR 0033 Amendment 6, point 3) ---------------------------------------------------------------

func withAllow(list string) string {
	return strings.Replace(registryGood, `"blocked":`, `"allowedRemoteOrigins": `+list+`, "blocked":`, 1)
}

func TestPolicyRegistryAllowedRemoteOriginsLoadAndReachTheLogic(t *testing.T) {
	p, err := LoadPolicy(write(t, withAllow(`["https://mcp.vulndb.example", "http://records.team-a.svc:8080", "https://other.example:443"]`)))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Registry.RegistryPolicy().AllowOrigins; len(got) != 3 || got[0] != "https://mcp.vulndb.example" {
		t.Fatalf("the list reaches the decision logic's policy: %v", got)
	}
	// the default is the empty list: no remote server counts
	p, err = LoadPolicy(write(t, registryGood))
	if err != nil || len(p.Registry.AllowedRemoteOrigins) != 0 || len(p.Registry.RegistryPolicy().AllowOrigins) != 0 {
		t.Fatalf("%v %+v", err, p.Registry)
	}
}

// The list uses the normal form of the deny list: the same entries are refused, and the message names the list and the entry.
func TestPolicyRegistryAllowedRemoteOriginsRefusals(t *testing.T) {
	cases := map[string][2]string{
		"a wildcard":                         {`["https://*.evil.example"]`, `registry.allowedRemoteOrigins entry "https://*.evil.example"`},
		"no scheme":                          {`["evil.example"]`, `registry.allowedRemoteOrigins entry "evil.example"`},
		"a path":                             {`["https://evil.example/mcp"]`, `registry.allowedRemoteOrigins entry "https://evil.example/mcp"`},
		"user information":                   {`["https://user@evil.example"]`, `registry.allowedRemoteOrigins entry "https://user@evil.example"`},
		"a non ASCII host":                   {`["https://exämple.test"]`, `registry.allowedRemoteOrigins entry`},
		"the scheme ftp":                     {`["ftp://evil.example"]`, `registry.allowedRemoteOrigins entry "ftp://evil.example"`},
		"a leading zero in an address":       {`["https://010.0.0.5"]`, `registry.allowedRemoteOrigins entry "https://010.0.0.5"`},
		"http for a host outside":            {`["http://mcp.vulndb.example"]`, `registry.allowedRemoteOrigins entry "http://mcp.vulndb.example"`},
		"http for an address":                {`["http://10.0.0.5:8080"]`, `registry.allowedRemoteOrigins entry "http://10.0.0.5:8080"`},
		"http for the bare name svc":         {`["http://svc"]`, `registry.allowedRemoteOrigins entry "http://svc"`},
		"http for a name that ends svc.evil": {`["http://x.svc.evil.example"]`, `registry.allowedRemoteOrigins entry "http://x.svc.evil.example"`},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadPolicy(write(t, withAllow(c[0])))
			if err == nil || !strings.Contains(err.Error(), c[1]) {
				t.Fatalf("want an error naming %q, got %v", c[1], err)
			}
		})
	}
	// the three accepted forms of an in-cluster http host, and https anywhere
	for _, ok := range []string{`["http://records.team-a.svc"]`, `["http://records.team-a.svc.cluster.local:8080"]`, `["https://mcp.example", "https://10.0.0.5:8443", "https://[2001:db8::1]"]`} {
		if _, err := LoadPolicy(write(t, withAllow(ok))); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
}

// ---- the caps of the tool gateways (ADR 0033 Amendment 7, point 4) -------------------------------------------------------

func TestPolicyRegistryGatewayCapsDefaultToTheADR(t *testing.T) {
	p, err := LoadPolicy(write(t, registryGood))
	if err != nil {
		t.Fatal(err)
	}
	if n, m := p.Registry.Gateways.PerNamespace(), p.Registry.Gateways.Total(); n != 20 || m != 200 {
		t.Fatalf("defaults: %d per namespace, %d in all; the ADR says 20 and 200", n, m)
	}
	p, err = LoadPolicy(write(t, strings.Replace(registryGood, `"blocked":`, `"gateways": {"maxPerNamespace": 3, "max": 7}, "blocked":`, 1)))
	if err != nil {
		t.Fatal(err)
	}
	if n, m := p.Registry.Gateways.PerNamespace(), p.Registry.Gateways.Total(); n != 3 || m != 7 {
		t.Fatalf("set: %d %d", n, m)
	}
}

func TestPolicyRegistryGatewayCapsRefusals(t *testing.T) {
	for name, g := range map[string]string{
		"negative":        `{"maxPerNamespace": -1}`,
		"too large":       `{"max": 100001}`,
		"per ns over all": `{"maxPerNamespace": 30, "max": 10}`,
		"unknown key":     `{"maxPerNamespaces": 3}`,
	} {
		if _, err := LoadPolicy(write(t, strings.Replace(registryGood, `"blocked":`, `"gateways": `+g+`, "blocked":`, 1))); err == nil {
			t.Errorf("%s: must be refused", name)
		}
	}
}
