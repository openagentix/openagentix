package catalog

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

func TestLoadExamples(t *testing.T) {
	c, err := LoadCatalog("../../testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	if c.Adapters.Runtime != "kagent" || c.Namespaces.Tools != "mcp-tools" || c.Tools.Toolhive == nil || len(c.Tools.Toolhive.Profiles) != 1 {
		t.Fatalf("%+v", c)
	}
	p, ok := c.Tools.Toolhive.Profile("lookup")
	if !ok || p.ToolServer != "toolhive-vmcp-lookup" || !p.CodeMode {
		t.Fatalf("profile: %+v %v", p, ok)
	}
	k := c.Runtime.Kagent
	if k == nil || k.WorkerPool != "kagent-default" || k.MemoryModelConfig != "gateway-embed-memory" || k.HarnessEnv == nil {
		t.Fatalf("adapter-owned runtime section: %+v", k)
	}
	if !c.HasModel("claude-haiku") || c.HasModel("gpt") {
		t.Fatal("HasModel")
	}
	pol, err := LoadPolicy("../../testdata/policy.json")
	if err != nil {
		t.Fatal(err)
	}
	if pol.MaxAgents != 5 || !pol.Memory.Allowed || pol.Memory.MaxTTLDays != 30 {
		t.Fatalf("%+v", pol)
	}
}

func write(t *testing.T, s string) string {
	p := filepath.Join(t.TempDir(), "f.json")
	if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadCatalogRefusals(t *testing.T) {
	base, _ := os.ReadFile("../../testdata/catalog.json")
	cases := map[string]struct{ from, to, want string }{
		"unknown field":                     {`"models"`, `"modles": [], "models"`, "unknown field"},
		"skill not digest":                  {"@sha256:0000000000000000000000000000000000000000000000000000000000000000", "@latest", "digest-pinned"},
		"no runtime":                        {`"runtime": "kagent"`, `"runtime": ""`, "adapters.runtime"},
		"no harness image":                  {`"workerPool": "kagent-default"`, `"workerPool": ""`, "runtime.kagent.workerPool"},
		"no runtime section":                {`"runtime": {`, `"runtimeX": {`, "unknown field"},
		"no tools section":                  {`"toolhive": {`, `"toolhiveX": {`, "unknown field"},
		"codeMode and the tool disagree":    {`"codeMode": true`, `"codeMode": false`, "codeMode"},
		"top-level adapter fields are gone": {`"models"`, `"harnessImage": "x", "models"`, "unknown field"},
		"bad gateway url":                   {`"gatewayBaseUrl": "http`, `"gatewayBaseUrl": "ftp`, "gatewayBaseUrl"},
		"profile no server":                 {`"toolServer": "toolhive-vmcp-lookup"`, `"toolServer": ""`, "toolServer"},
		"virtual server without backends": {`"backends": [
            "knowledge",
            "osv"
          ],`, ``, "set together"},
		"backends without virtual server": {`"virtualServer": "tools-lookup",`, ``, "set together"},
		"bad backend name": {`"knowledge",
            "osv"`, `"a/b",
            "osv"`, "not a valid object name"},
		"bad virtual server name": {`"virtualServer": "tools-lookup"`, `"virtualServer": "../x"`, "not a valid object name"},
		"memory no model config":  {`"memoryModelConfig": "gateway-embed-memory"`, `"memoryModelConfig": ""`, "runtime.kagent.memoryModelConfig"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			s := strings.Replace(string(base), c.from, c.to, 1)
			if s == string(base) {
				t.Fatal("test input not changed")
			}
			_, err := LoadCatalog(write(t, s))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want error containing %q, got %v", c.want, err)
			}
		})
	}
	if _, err := LoadCatalog(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing file must fail")
	}
}

func TestLoadPolicyRefusals(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"negative max":                       {`{"maxAgents": -1}`, "maxAgents"},
		"unknown field":                      {`{"maxAgents": 1, "allowAll": true}`, "unknown field"},
		"bad origin":                         {`{"maxAgents": 1, "egress": {"allowedOrigins": ["api.osv.dev"]}}`, "allowedOrigins"},
		"ttl negative":                       {`{"maxAgents": 1, "memory": {"allowed": true, "maxTtlDays": -3}}`, "maxTtlDays"},
		"memory allowed without a cap":       {`{"maxAgents": 1, "memory": {"allowed": true}}`, "maxTtlDays"},
		"trailing json":                      {`{"maxAgents": 1} {}`, "trailing"},
		"in-cluster entry without a port":    {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["registry.ci.svc"]}}`, "inClusterDestinations"},
		"in-cluster entry with a scheme":     {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["http://registry.ci.svc:5000"]}}`, "inClusterDestinations"},
		"in-cluster entry with a wildcard":   {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["*.ci.svc:5000"]}}`, "inClusterDestinations"},
		"in-cluster entry that is an IP":     {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["10.0.0.4:5000"]}}`, "inClusterDestinations"},
		"in-cluster entry, port 0":           {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["registry.ci.svc:0"]}}`, "inClusterDestinations"},
		"in-cluster entry, port too big":     {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["registry.ci.svc:65536"]}}`, "inClusterDestinations"},
		"in-cluster entry, not namespaced":   {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["registry:5000"]}}`, "inClusterDestinations"},
		"in-cluster entry listed twice":      {`{"maxAgents": 1, "egress": {"inClusterDestinations": ["registry.ci.svc:5000", "registry.ci.svc:5000"]}}`, "twice"},
		"reserved name with a bad namespace": {`{"maxAgents": 1, "reservedNames": ["Bad/x"]}`, "reservedNames"},
		"class in upper case":                {`{"maxAgents": 1, "budgetClass": "Bank"}`, "budgetClass"},
		"class with a quote":                 {`{"maxAgents": 1, "budgetClass": "a\"b"}`, "budgetClass"},
		"class default is reserved":          {`{"maxAgents": 1, "budgetClass": "default"}`, "budgetClass"},
		"class of 41 characters":             {`{"maxAgents": 1, "budgetClass": "a2345678901234567890123456789012345678901"}`, "budgetClass"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := LoadPolicy(write(t, c.in))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
}

const containerCatalogPatch = `"adapters": {"runtimes": {"builtin": "kagent", "container": "container"}, "runtime"`

const containerSection = `"runtime": {"container": {"namespace": "openagentix-agents", "gatewayNamespace": "agentgateway-system", "gatewayPodSelector": {"app": "gw"}, "gatewayPort": 8080, "gateNamespace": "openagentix-gateway", "gatePodSelector": {"app": "a2a-gate"}}, `

func containerCatalog(t *testing.T, edit func(string) string) (*Catalog, error) {
	t.Helper()
	base, _ := os.ReadFile("../../testdata/catalog.json")
	s := strings.Replace(string(base), `"adapters": {
    "runtime"`, containerCatalogPatch, 1)
	s = strings.Replace(s, `"runtime": {
    "kagent"`, containerSection+`"kagent"`, 1)
	if edit != nil {
		s = edit(s)
	}
	return LoadCatalog(write(t, s))
}

func TestContainerRuntimeInTheCatalog(t *testing.T) {
	c, err := containerCatalog(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !c.RuntimeAvailable("builtin") || !c.RuntimeAvailable("container") || c.RuntimeAvailable("sandbox") {
		t.Fatal("RuntimeAvailable")
	}
	k := c.Runtime.Container
	if k == nil || k.Namespace != "openagentix-agents" || k.DNSNamespace != "kube-system" || k.GatewayPort != 8080 || k.WorkloadPort != 8080 || k.ImagePullPolicy != "Always" {
		t.Fatalf("defaults: %+v", k)
	}
	if c.RuntimeAdapter("container") != "container" || c.RuntimeAdapter("builtin") != "kagent" || c.RuntimeAdapter("x") != "" {
		t.Fatal("RuntimeAdapter")
	}
	// an old catalog (no adapters.runtimes) offers builtin only
	old, err := LoadCatalog("../../testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	if !old.RuntimeAvailable("builtin") || old.RuntimeAvailable("container") {
		t.Fatal("absent adapters.runtimes means {builtin: adapters.runtime}")
	}
}

func TestContainerRuntimeCatalogRefusals(t *testing.T) {
	for name, c := range map[string]struct{ from, to, want string }{
		"no section":            {`"container": {"namespace"`, `"containerX": {"namespace"`, "unknown field"},
		"no namespace":          {`"namespace": "openagentix-agents"`, `"namespace": ""`, "runtime.container.namespace"},
		"no gateway selector":   {`"gatewayPodSelector": {"app": "gw"}`, `"gatewayPodSelector": {}`, "runtime.container.gatewayPodSelector"},
		"no gateway namespace":  {`"gatewayNamespace": "agentgateway-system"`, `"gatewayNamespace": ""`, "runtime.container.gatewayNamespace"},
		"no gate namespace":     {`"gateNamespace": "openagentix-gateway"`, `"gateNamespace": ""`, "runtime.container.gateNamespace"},
		"no gate selector":      {`"gatePodSelector": {"app": "a2a-gate"}`, `"gatePodSelector": {}`, "runtime.container.gatePodSelector"},
		"bad pull policy":       {`"namespace": "openagentix-agents"`, `"namespace": "openagentix-agents", "imagePullPolicy": "Never"`, "imagePullPolicy"},
		"bad port":              {`"gatewayPort": 8080`, `"gatewayPort": 70000`, "gatewayPort"},
		"dns cidr not a cidr":   {`"namespace": "openagentix-agents"`, `"namespace": "openagentix-agents", "dnsExtraCIDRs": ["not-a-cidr"]`, "runtime.container.dnsExtraCIDRs"},
		"dns cidr no prefix":    {`"namespace": "openagentix-agents"`, `"namespace": "openagentix-agents", "dnsExtraCIDRs": ["169.254.20.10"]`, "runtime.container.dnsExtraCIDRs"},
		"dns cidr open v4":      {`"namespace": "openagentix-agents"`, `"namespace": "openagentix-agents", "dnsExtraCIDRs": ["0.0.0.0/0"]`, "runtime.container.dnsExtraCIDRs"},
		"dns cidr open v6":      {`"namespace": "openagentix-agents"`, `"namespace": "openagentix-agents", "dnsExtraCIDRs": ["::/0"]`, "runtime.container.dnsExtraCIDRs"},
		"unknown runtime type":  {`"container": "container"}`, `"container": "container", "sandbox": "x"}`, "adapters.runtimes"},
		"builtin must agree":    {`"builtin": "kagent"`, `"builtin": "other"`, "adapters.runtimes.builtin"},
		"workload ns is agents": {`"namespace": "openagentix-agents"`, `"namespace": "kagent"`, "must not be the agents namespace"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := containerCatalog(t, func(s string) string { return strings.Replace(s, c.from, c.to, 1) })
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
	// the section without the listing is harmless; the listing without the section is not
	_, err := containerCatalog(t, func(s string) string { return strings.Replace(s, `"container": {"namespace"`, `"x": {"namespace"`, 1) })
	if err == nil {
		t.Fatal("listing container without its section must fail")
	}
}

func TestContainerRuntimeDNSExtraCIDRs(t *testing.T) {
	c, err := containerCatalog(t, func(s string) string {
		return strings.Replace(s, `"namespace": "openagentix-agents"`, `"namespace": "openagentix-agents", "dnsExtraCIDRs": ["169.254.20.10/32", "fd00:10::a/128"]`, 1)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Runtime.Container.DNSExtraCIDRs; len(got) != 2 || got[0] != "169.254.20.10/32" || got[1] != "fd00:10::a/128" {
		t.Fatalf("%v", got)
	}
	d, err := containerCatalog(t, nil)
	if err != nil || len(d.Runtime.Container.DNSExtraCIDRs) != 0 {
		t.Fatalf("empty by default: %v %v", d.Runtime.Container.DNSExtraCIDRs, err)
	}
}

// workloadProfile adds a workload entry (ADR 0019) to the profile of testdata/catalog.json.
const workloadEntry = `"toolServer": "toolhive-vmcp-lookup", "workload": {"url": "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp", "audience": "openagentix-vmcp-lookup-workload", "namespace": "mcp-tools", "podSelector": {"app": "virtualmcpserver", "toolhive-name": "tools-lookup-workload"}, "port": 4483}`

func withWorkload(t *testing.T, edit func(string) string) (*Catalog, error) {
	t.Helper()
	base, err := os.ReadFile("../../testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(base), `"toolServer": "toolhive-vmcp-lookup"`, workloadEntry, 1)
	if s == string(base) {
		t.Fatal("test input not changed")
	}
	if edit != nil {
		s = edit(s)
	}
	return LoadCatalog(write(t, s))
}

func TestWorkloadToolAccessInTheCatalog(t *testing.T) {
	c, err := withWorkload(t, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, _ := c.Tools.Toolhive.Profile("lookup")
	w := p.Workload
	if w == nil || w.URL != "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp" || w.Audience != "openagentix-vmcp-lookup-workload" ||
		w.Namespace != "mcp-tools" || w.Port != 4483 || w.PodSelector["toolhive-name"] != "tools-lookup-workload" {
		t.Fatalf("%+v", w)
	}
	// without the entry a profile is not open to container agents
	old, err := LoadCatalog("../../testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	if p, _ := old.Tools.Toolhive.Profile("lookup"); p.Workload != nil {
		t.Fatal("no workload entry, no workload access")
	}
	for name, c := range map[string]struct{ from, to, want string }{
		"no url":                          {`"url": "http://vmcp`, `"url": "", "x": "http://vmcp`, "unknown field"},
		"empty url":                       {`"url": "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp"`, `"url": ""`, "workload.url"},
		"ftp url":                         {`"url": "http://`, `"url": "ftp://`, "workload.url"},
		"url with user":                   {`"url": "http://`, `"url": "http://u:p@`, "workload.url"},
		"url outside the tools namespace": {`"url": "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp"`, `"url": "http://kagent-controller.kagent.svc.cluster.local:8083/mcp"`, "workload.url"},
		"url on another host":             {`"url": "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp"`, `"url": "http://example.org/mcp"`, "workload.url"},
		"url that only contains the name": {`"url": "http://vmcp-tools-lookup-workload.mcp-tools.svc.cluster.local:4483/mcp"`, `"url": "http://x.mcp-tools.svc.cluster.local.evil.example/mcp"`, "workload.url"},
		"no audience":                     {`"audience": "openagentix-vmcp-lookup-workload"`, `"audience": ""`, "workload.audience"},
		"audience with a space":           {`"audience": "openagentix-vmcp-lookup-workload"`, `"audience": "a b"`, "workload.audience"},
		"other namespace":                 {`"namespace": "mcp-tools", "podSelector"`, `"namespace": "kube-system", "podSelector"`, "workload.namespace"},
		"empty selector":                  {`"podSelector": {"app": "virtualmcpserver", "toolhive-name": "tools-lookup-workload"}`, `"podSelector": {}`, "workload.podSelector"},
		"empty label value":               {`"toolhive-name": "tools-lookup-workload"`, `"toolhive-name": ""`, "workload.podSelector"},
		"bad port":                        {`"port": 4483`, `"port": 0`, "workload.port"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := withWorkload(t, func(s string) string {
				n := strings.Replace(s, c.from, c.to, 1)
				if n == s {
					t.Fatal("test input not changed")
				}
				return n
			})
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
}

func TestImageRE(t *testing.T) {
	d := "@sha256:" + strings.Repeat("a", 64)
	for in, ok := range map[string]bool{
		"ghcr.io/acme/echo" + d:           true,
		"ghcr.io/acme/agents/echo-go" + d: true,
		"registry.ci:5000/a/b" + d:        true,
		"ghcr.io/acme/echo:v1" + d:        false, // a tag next to the digest
		"ghcr.io/acme/echo":               false,
		"ghcr.io/acme/echo:latest":        false,
		"echo" + d:                        false, // no repository path
		"GHCR.io/acme/echo" + d:           false,
		"ghcr.io/acme/echo@sha256:abc":    false,
		"ghcr.io/acme/echo" + d + "x":     false,
		"ghcr.io/acme/echo" + d + "\n":    false,
		"https://ghcr.io/acme/echo" + d:   false,
	} {
		if ImageRE.MatchString(in) != ok {
			t.Errorf("%q: want %v", in, ok)
		}
	}
}

func TestQuantities(t *testing.T) {
	for in, want := range map[string]int64{"100m": 100, "1": 1000, "2": 2000, "1500m": 1500, "0": 0} {
		got, err := ParseCPU(in)
		if err != nil || got != want {
			t.Errorf("cpu %q: %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "-1", "1.5", "1x", "m", "100M", "1e3"} {
		if _, err := ParseCPU(bad); err == nil {
			t.Errorf("cpu %q must fail", bad)
		}
	}
	for in, want := range map[string]int64{"256Mi": 256 << 20, "1Gi": 1 << 30, "64Ki": 64 << 10, "1M": 1000000, "2G": 2000000000, "5K": 5000, "1000": 1000} {
		got, err := ParseMemory(in)
		if err != nil || got != want {
			t.Errorf("memory %q: %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "-1Mi", "1.5Gi", "Mi", "1Ti", "1mi", "1 Gi"} {
		if _, err := ParseMemory(bad); err == nil {
			t.Errorf("memory %q must fail", bad)
		}
	}
}

func TestPolicyRuntimes(t *testing.T) {
	p, err := LoadPolicy(write(t, `{"maxAgents": 1, "allowedRuntimes": ["builtin", "container"], "runtimes": {"container": {"images": ["ghcr.io/acme/agents/"], "defaultResources": {"requests": {"cpu": "100m", "memory": "256Mi"}, "limits": {"cpu": "500m", "memory": "512Mi"}}, "maxResources": {"cpu": "1", "memory": "1Gi"}, "maxAgents": 3}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !p.RuntimeAllowed("container") || !p.RuntimeAllowed("builtin") || p.RuntimeAllowed("sandbox") {
		t.Fatal("RuntimeAllowed")
	}
	if !p.ImageAllowed("ghcr.io/acme/agents/echo-go@sha256:"+strings.Repeat("0", 64)) || p.ImageAllowed("ghcr.io/acme/agentsx/echo@sha256:"+strings.Repeat("0", 64)) || p.ImageAllowed("ghcr.io/acme/agents/") == false {
		// the last is a prefix check only: shape is ImageRE's job
		t.Fatal("ImageAllowed")
	}
	// absent or empty means builtin only
	for _, in := range []string{`{"maxAgents": 1}`, `{"maxAgents": 1, "allowedRuntimes": []}`} {
		q, err := LoadPolicy(write(t, in))
		if err != nil {
			t.Fatal(err)
		}
		if !q.RuntimeAllowed("builtin") || q.RuntimeAllowed("container") || q.ImageAllowed("ghcr.io/x/y") {
			t.Fatalf("default policy must allow builtin only: %s", in)
		}
	}
	// resolution: user values win per field, requests default to the policy defaults, limits are always set
	r := p.ResolveContainerResources(nil)
	if r.Requests.CPU != "100m" || r.Requests.Memory != "256Mi" || r.Limits.CPU != "500m" || r.Limits.Memory != "512Mi" {
		t.Fatalf("%+v", r)
	}
	r = p.ResolveContainerResources(&api.Resources{Requests: api.ResourceList{CPU: "200m"}, Limits: api.ResourceList{Memory: "1Gi"}})
	if r.Requests.CPU != "200m" || r.Requests.Memory != "256Mi" || r.Limits.CPU != "500m" || r.Limits.Memory != "1Gi" {
		t.Fatalf("%+v", r)
	}
	// without any configuration there are still defaults and a ceiling
	var z Policy
	if r := z.ResolveContainerResources(nil); r.Limits.CPU == "" || r.Limits.Memory == "" || r.Requests.CPU == "" {
		t.Fatalf("%+v", r)
	}
	if m := z.ContainerMax(); m.CPU == "" || m.Memory == "" {
		t.Fatalf("%+v", m)
	}
}

func TestLoadPolicyRuntimeRefusals(t *testing.T) {
	for name, c := range map[string]struct{ in, want string }{
		"prefix without slash":   {`{"maxAgents": 1, "runtimes": {"container": {"images": ["ghcr.io/acme/agents"]}}}`, "runtimes.container.images"},
		"prefix with a tag":      {`{"maxAgents": 1, "runtimes": {"container": {"images": ["ghcr.io/acme/agents:v1/"]}}}`, "runtimes.container.images"},
		"prefix upper case":      {`{"maxAgents": 1, "runtimes": {"container": {"images": ["GHCR.io/acme/"]}}}`, "runtimes.container.images"},
		"prefix a bare host":     {`{"maxAgents": 1, "runtimes": {"container": {"images": ["ghcr.io/"]}}}`, "runtimes.container.images"},
		"prefix a star":          {`{"maxAgents": 1, "runtimes": {"container": {"images": ["*"]}}}`, "runtimes.container.images"},
		"prefix twice":           {`{"maxAgents": 1, "runtimes": {"container": {"images": ["a.io/b/", "a.io/b/"]}}}`, "twice"},
		"bad quantity":           {`{"maxAgents": 1, "runtimes": {"container": {"maxResources": {"cpu": "lots"}}}}`, "maxResources.cpu"},
		"defaults above max":     {`{"maxAgents": 1, "runtimes": {"container": {"defaultResources": {"limits": {"memory": "2Gi"}}, "maxResources": {"memory": "1Gi"}}}}`, "above"},
		"requests above limits":  {`{"maxAgents": 1, "runtimes": {"container": {"defaultResources": {"requests": {"cpu": "2"}, "limits": {"cpu": "1"}}}}}`, "requests"},
		"negative max agents":    {`{"maxAgents": 1, "runtimes": {"container": {"maxAgents": -1}}}`, "runtimes.container.maxAgents"},
		"unknown allowed type":   {`{"maxAgents": 1, "allowedRuntimes": ["vm"]}`, "allowedRuntimes"},
		"unknown runtimes field": {`{"maxAgents": 1, "runtimes": {"container": {"privileged": true}}}`, "unknown field"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := LoadPolicy(write(t, c.in))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("want %q, got %v", c.want, err)
			}
		})
	}
}

func TestPolicyAllows(t *testing.T) {
	p := Policy{AllowedModels: []string{"a"}, AllowedProfiles: []string{"*"}}
	if !p.ModelAllowed("a") || p.ModelAllowed("b") {
		t.Fatal("exact match")
	}
	if !p.ProfileAllowed("anything") {
		t.Fatal("star allows every catalog profile")
	}
	if (&Policy{}).SkillAllowed("x") {
		t.Fatal("empty list allows nothing")
	}
}

func TestPolicyInClusterDestinationsAndSuspendAll(t *testing.T) {
	p, err := LoadPolicy(write(t, `{"maxAgents": 1, "suspendAll": true, "egress": {"inClusterDestinations": ["registry.ci.svc:5000", "db.data.svc.cluster.local:5432", "x.ns:80"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !p.SuspendAll || len(p.Egress.InClusterDestinations) != 3 {
		t.Fatalf("%+v", p)
	}
	if !p.InClusterAllowed("registry.ci.svc:5000") || p.InClusterAllowed("registry.ci.svc:5001") || p.InClusterAllowed("other.ci.svc:5000") {
		t.Fatal("exact host and port only")
	}
	if (&Policy{}).InClusterAllowed("registry.ci.svc:5000") {
		t.Fatal("the default is none")
	}
}

func TestPolicyAgainstCatalogRefusesInClusterDestinationInTheToolsNamespace(t *testing.T) {
	c, err := LoadCatalog("../../testdata/catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	p := &Policy{Egress: PolicyEgress{InClusterDestinations: []string{"vmcp.mcp-tools.svc:4483"}}}
	if err := CheckPolicy(c, p); err == nil || !strings.Contains(err.Error(), "tools namespace") {
		t.Fatalf("got %v", err)
	}
	p.Egress.InClusterDestinations = []string{"registry.ci.svc:5000"}
	if err := CheckPolicy(c, p); err != nil {
		t.Fatal(err)
	}
}

func TestReservedInNamespace(t *testing.T) {
	c := &Catalog{Namespaces: Namespaces{Agents: "kagent"}, ReservedNames: []string{"assistant"}}
	p := &Policy{ReservedNames: []string{"x", "team-a/y"}}
	for _, tc := range []struct {
		ns, name string
		want     bool
	}{
		{"kagent", "assistant", true}, {"team-a", "assistant", false}, // the catalog's names are the chart's, in the agents namespace
		{"kagent", "x", true}, {"team-a", "x", true}, // a bare name is reserved in every namespace
		{"team-a", "y", true}, {"kagent", "y", false}, // ns/name is reserved in that namespace only
	} {
		if got := ReservedIn(c, p, tc.ns, tc.name); got != tc.want {
			t.Errorf("%s/%s: got %v want %v", tc.ns, tc.name, got, tc.want)
		}
	}
}

// An operator can list an in-cluster destination, but never one that reaches a platform service around its own controls: the
// tools namespace, the agents namespace, the gateway namespace, kube-system or the Kubernetes API service (ADR 0012, M5).
func TestPolicyRefusesPlatformNamespacesAndTheKubernetesAPIInClusterDestinations(t *testing.T) {
	c, _ := LoadCatalog("../../testdata/catalog.json")
	var tb struct{ ForbiddenInCluster []string }
	b, err := os.ReadFile("../../testdata/egress-hosts.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &tb); err != nil {
		t.Fatal(err)
	}
	if len(tb.ForbiddenInCluster) < 6 {
		t.Fatalf("the table of forbidden destinations shrank: %v", tb.ForbiddenInCluster)
	}
	for _, d := range tb.ForbiddenInCluster {
		p := &Policy{Egress: PolicyEgress{InClusterDestinations: []string{d}}}
		if err := CheckPolicy(c, p); err == nil || !strings.Contains(err.Error(), "can never be listed") {
			t.Errorf("%s must be refused at start-up with 'can never be listed', got %v", d, err)
		}
	}
	for _, d := range []string{"registry.ci.svc:5000", "db.data.svc.cluster.local:5432", "docs.kagent.dev:443", "x.mcp-tools.dev:443"} {
		if err := CheckPolicy(c, &Policy{Egress: PolicyEgress{InClusterDestinations: []string{d}}}); err != nil {
			t.Errorf("%s is fine to list: %v", d, err)
		}
	}
}

// The namespaces of the endpoints of mcp.endpoints are never listable as an egress host, in every form, whatever the shape of the namespace name: a namespace of
// letters only (billing) has the shape of a top level domain, so the shape rule cannot see it (ADR 0026 review of slice 2).
func TestForbiddenEgressHostRefusesTheNamespacesOfEndpoints(t *testing.T) {
	ns := Namespaces{Agents: "kagent", Gateway: "gw", Tools: "mcp-tools", Endpoints: []string{"billing", "records-ns"}}
	for _, h := range []string{"records.billing", "records.billing.svc", "records.billing.svc.cluster.local", "x.records-ns", "a.records-ns.svc.cluster.local"} {
		if _, bad := ForbiddenEgressHost(h, ns); !bad {
			t.Errorf("%s is inside the namespace of an endpoint and must be forbidden", h)
		}
	}
	for _, h := range []string{"billing.example.com", "docs.billing.dev", "api.osv.dev", "x.records-ns.dev", "billing"} {
		if why, bad := ForbiddenEgressHost(h, ns); bad {
			t.Errorf("%s is not inside an endpoint namespace but was forbidden: %s", h, why)
		}
	}
	if _, bad := ForbiddenEgressHost("records.billing", Namespaces{Agents: "kagent", Gateway: "gw", Tools: "mcp-tools"}); bad {
		t.Errorf("with no endpoint namespace the letters-only short form is not caught (the known limit of the shape rule)")
	}
}

// The short form of a cluster name, <service>.<namespace>, is told from a public name by its last label (ADR 0026, slice 2): a namespace with a dash
// or a digit cannot be a top level domain. All three forms of one in-cluster host are internal, and public names stay public.
func TestInternalEgressHostShortFormOfAClusterName(t *testing.T) {
	for host, want := range map[string]bool{
		"records.fernvale-records":                   true,
		"records.fernvale-records.svc":               true,
		"records.fernvale-records.svc.cluster.local": true,
		"records.team1":                              true,
		"a.b.fernvale-records":                       true,
		"x.a":                                        true,
		"api.osv.dev":                                false,
		"x.mcp-tools.dev":                            false,
		"example.org":                                false,
		"example.xn--p1ai":                           false,
		"shop.example.co":                            false,
		"kagent":                                     true,
		"10.0.0.5":                                   true,
	} {
		if got := InternalEgressHost(host); got != want {
			t.Errorf("InternalEgressHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// The namespace of the MCP servers (mcp.serversNamespace, ADR 0031 Amendment 1) holds unauthenticated proxies: an egress host inside it is never listable, in every form.
func TestForbiddenEgressHostRefusesTheServersNamespace(t *testing.T) {
	ns := Namespaces{Agents: "kagent", Gateway: "gw", Tools: "mcp-tools", Servers: "oa-servers"}
	for _, h := range []string{"mcp-osv-proxy.oa-servers", "mcp-osv-proxy.oa-servers.svc", "mcp-osv-proxy.oa-servers.svc.cluster.local"} {
		if _, bad := ForbiddenEgressHost(h, ns); !bad {
			t.Errorf("%s is inside the servers namespace and must be forbidden", h)
		}
	}
	if _, bad := ForbiddenEgressHost("mcp-osv-proxy.oa-servers", Namespaces{Agents: "kagent", Gateway: "gw", Tools: "mcp-tools"}); bad {
		t.Errorf("with no servers namespace the name is not forbidden by this rule")
	}
}

// chartProfiles are tool profiles only chart agents use (a profile with an endpoint tool, a diagnostics profile). They are
// listed for display and never resolved: a definition naming one is refused as an unknown profile.
func TestChartProfilesAreListedButNeverResolved(t *testing.T) {
	base, _ := os.ReadFile("../../testdata/catalog.json")
	s := strings.Replace(string(base), `"profiles": [`,
		`"chartProfiles": [{"name": "disputes", "toolServer": "toolhive-vmcp-disputes", "codeMode": false, "tools": ["records_get_case"]}], "profiles": [`, 1)
	if s == string(base) {
		t.Fatal("test input not changed")
	}
	c, err := LoadCatalog(write(t, s))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Tools.Toolhive.ChartProfiles) != 1 || c.Tools.Toolhive.ChartProfiles[0].Name != "disputes" {
		t.Fatalf("chartProfiles: %+v", c.Tools.Toolhive.ChartProfiles)
	}
	if _, ok := c.Tools.Toolhive.Profile("disputes"); ok {
		t.Fatal("a chart-only profile must not resolve: that would let a definition use it")
	}
	bad := map[string]string{
		"same name as a profile": strings.Replace(s, `"name": "disputes"`, `"name": "lookup"`, 1),
		"no tool server":         strings.Replace(s, `"toolServer": "toolhive-vmcp-disputes"`, `"toolServer": ""`, 1),
		"no tools":               strings.Replace(s, `"tools": ["records_get_case"]`, `"tools": []`, 1),
	}
	for name, in := range bad {
		if _, err := LoadCatalog(write(t, in)); err == nil || !strings.Contains(err.Error(), "chartProfiles") {
			t.Fatalf("%s: want a chartProfiles error, got %v", name, err)
		}
	}
}

// The tools adapter's settings for the registry's tool gateways (ADR 0033 Amendment 7): present only with the registry on, and checked at load.
func TestRegistryGatewaySettingsLoadAndAreChecked(t *testing.T) {
	base, _ := os.ReadFile("../../testdata/catalog.json")
	good := `"registryGateways": {"role": "openagentix-registry-gateway", "identityConfig": "substrate-actor-jwt", "port": 4483, "prefixFormat": "{workload}_", "linkTimeout": "60s", "linkTokenSeconds": 3600,
      "peers": [{"namespace": "ate-system", "podLabels": {"app": "atenet-egress"}}, {"namespace": "kagent", "podLabels": {"app.kubernetes.io/name": "kagent"}}]}, `
	with := func(rg string) string { return strings.Replace(string(base), `"profiles": [`, rg+`"profiles": [`, 1) }
	c, err := LoadCatalog(write(t, with(good)))
	if err != nil {
		t.Fatal(err)
	}
	g := c.Tools.Toolhive.RegistryGateways
	if g == nil || g.Role != "openagentix-registry-gateway" || g.Port != 4483 || len(g.Peers) != 2 || g.Peers[1].Namespace != "kagent" {
		t.Fatalf("%+v", g)
	}
	if c0, err := LoadCatalog("../../testdata/catalog.json"); err != nil || c0.Tools.Toolhive.RegistryGateways != nil {
		t.Fatalf("absent by default: %v %v", err, c0.Tools.Toolhive.RegistryGateways)
	}
	for name, c := range map[string]struct{ from, to, want string }{
		"no role":            {`"role": "openagentix-registry-gateway"`, `"role": ""`, "role"},
		"bad role":           {`"role": "openagentix-registry-gateway"`, `"role": "a/b"`, "role"},
		"no identity config": {`"identityConfig": "substrate-actor-jwt"`, `"identityConfig": ""`, "identityConfig"},
		"bad port":           {`"port": 4483`, `"port": 0`, "port"},
		"bad link timeout":   {`"linkTimeout": "60s"`, `"linkTimeout": "a b"`, "linkTimeout"},
		"low token lifetime": {`"linkTokenSeconds": 3600`, `"linkTokenSeconds": 10`, "linkTokenSeconds"},
		"prefix":             {`"prefixFormat": "{workload}_"`, `"prefixFormat": "{workload}-"`, "prefixFormat"},
		"no peers":           {`"peers": [{"namespace": "ate-system", "podLabels": {"app": "atenet-egress"}}, {"namespace": "kagent", "podLabels": {"app.kubernetes.io/name": "kagent"}}]`, `"peers": []`, "peers"},
		"three peers":        {`{"namespace": "kagent", "podLabels": {"app.kubernetes.io/name": "kagent"}}]`, `{"namespace": "kagent", "podLabels": {"app.kubernetes.io/name": "kagent"}}, {"namespace": "x", "podLabels": {"a": "b"}}]`, "peers"},
		"empty pod labels":   {`"podLabels": {"app": "atenet-egress"}`, `"podLabels": {}`, "podLabels"},
		"bad peer namespace": {`"namespace": "ate-system"`, `"namespace": "A_B"`, "namespace"},
	} {
		s := strings.Replace(with(good), c.from, c.to, 1)
		if s == with(good) {
			t.Fatalf("%s: input not changed", name)
		}
		if _, err := LoadCatalog(write(t, s)); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: want an error naming %q, got %v", name, c.want, err)
		}
	}
}

// The list of the full hashes of the chart-seeded registry versions (ADR 0033 section 6, Amendment 11): present only with the registry on, checked at load.
func TestRegistrySeedHashesLoadAndAreChecked(t *testing.T) {
	base, _ := os.ReadFile("../../testdata/catalog.json")
	h1 := "sha256:" + strings.Repeat("a", 64)
	h2 := "sha256:" + strings.Repeat("b", 64)
	with := func(list string) string {
		return strings.Replace(string(base), `"skills":`, `"registry": {"seedHashes": `+list+`}, "skills":`, 1)
	}
	c, err := LoadCatalog(write(t, with(`["`+h1+`", "`+h2+`"]`)))
	if err != nil {
		t.Fatal(err)
	}
	if c.Registry == nil || len(c.Registry.SeedHashes) != 2 || c.Registry.SeedHashes[1] != h2 {
		t.Fatalf("%+v", c.Registry)
	}
	if c, err := LoadCatalog(write(t, with(`[]`))); err != nil || c.Registry == nil || len(c.Registry.SeedHashes) != 0 {
		t.Fatalf("an empty list loads (it fails closed in the controller): %v %+v", err, c)
	}
	if c0, err := LoadCatalog("../../testdata/catalog.json"); err != nil || c0.Registry != nil {
		t.Fatalf("absent by default: %v %+v", err, c0.Registry)
	}
	for name, list := range map[string]string{
		"not a hash":   `["sha256:aa"]`,
		"upper case":   `["sha256:` + strings.Repeat("A", 64) + `"]`,
		"no prefix":    `["` + strings.Repeat("a", 64) + `"]`,
		"listed twice": `["` + h1 + `", "` + h1 + `"]`,
		"not a list":   `"` + h1 + `"`,
	} {
		if _, err := LoadCatalog(write(t, with(list))); err == nil {
			t.Errorf("%s: want a refusal", name)
		}
	}
}

// The origins of the seeded endpoints are in the catalog next to the hashes, in a list of their own (ADR 0033 Amendment 11, point 7): checked at load, and never a part
// of the policy's allowedRemoteOrigins that the gateway controller and every team evaluation read. An empty seed list stays a list that is there (non-nil): it says
// that nothing is seeded now (point 9).
func TestRegistrySeedOriginsLoadAreCheckedAndStayOutOfThePolicy(t *testing.T) {
	base, _ := os.ReadFile("../../testdata/catalog.json")
	with := func(body string) string {
		return strings.Replace(string(base), `"skills":`, `"registry": {`+body+`}, "skills":`, 1)
	}
	c, err := LoadCatalog(write(t, with(`"seedHashes": [], "seedOrigins": ["https://mcp.seeded.example", "http://records.svc.cluster.local:8080"]`)))
	if err != nil {
		t.Fatal(err)
	}
	if c.Registry.SeedHashes == nil || len(c.Registry.SeedOrigins) != 2 {
		t.Fatalf("an empty list is there, not nil: %+v", c.Registry)
	}
	pr := (&PolicyRegistry{AllowedRemoteOrigins: []string{"https://operator.example"}}).RegistryPolicy()
	if len(pr.AllowOrigins) != 1 || len(pr.SeedOrigins) != 0 {
		t.Fatalf("the policy's origin lists hold what the operator wrote and no seed origin: %+v", pr)
	}
	for name, list := range map[string]string{"no scheme": `["mcp.seeded.example"]`, "a path": `["https://mcp.seeded.example/mcp"]`, "a wildcard": `["https://*.example"]`,
		"twice": `["https://a.example", "https://a.example"]`} {
		if _, err := LoadCatalog(write(t, with(`"seedHashes": [], "seedOrigins": `+list))); err == nil {
			t.Errorf("%s: want a refusal", name)
		}
	}
}

// The names of the profiles that the chart seeded are in the catalog next to the hashes (ADR 0033 Amendment 12): a string toolProfile of one of them goes through
// the registry, any other name stays on the catalog path. A list that is there and empty says that nothing is seeded; a missing list is unknown (nil).
func TestRegistrySeedProfilesLoadAndAreChecked(t *testing.T) {
	base, _ := os.ReadFile("../../testdata/catalog.json")
	with := func(body string) string {
		return strings.Replace(string(base), `"skills":`, `"registry": {`+body+`}, "skills":`, 1)
	}
	c, err := LoadCatalog(write(t, with(`"seedHashes": [], "seedProfiles": ["lookup", "web"]`)))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Registry.SeedProfiles) != 2 || c.Registry.SeedProfiles[1] != "web" {
		t.Fatalf("%+v", c.Registry)
	}
	if c, err := LoadCatalog(write(t, with(`"seedHashes": [], "seedProfiles": []`))); err != nil || c.Registry.SeedProfiles == nil {
		t.Fatalf("an empty list is there, not nil: %v %+v", err, c)
	}
	if c, err := LoadCatalog(write(t, with(`"seedHashes": []`))); err != nil || c.Registry.SeedProfiles != nil {
		t.Fatalf("a missing list is nil (unknown): %v %+v", err, c)
	}
	for name, list := range map[string]string{"upper case": `["Lookup"]`, "a slash": `["a/b"]`, "empty name": `[""]`, "twice": `["a", "a"]`, "too long": `["` + strings.Repeat("a", 41) + `"]`, "not a list": `"a"`} {
		if _, err := LoadCatalog(write(t, with(`"seedHashes": [], "seedProfiles": `+list))); err == nil {
			t.Errorf("%s: want a refusal", name)
		}
	}
}
