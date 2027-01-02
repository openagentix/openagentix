// Package catalog loads the two files the controller is configured with: the platform catalog (what exists) and the
// policy (what a definition may use). Both are JSON, rendered by the chart, and hold no secret. Every field is
// documented in the README.
package catalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
)

// OriginRE is the shape of an egress origin, copied from the chart (oa.agentEgress): scheme, lower case DNS name (a wildcard
// replaces exactly one leftmost label), optional port, no path.
var OriginRE = regexp.MustCompile(`^https?://(\*\.([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)+|([a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?\.)*)[a-z]([-a-z0-9]{0,61}[a-z0-9])?(:([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5]))?$`)

// MaxOriginLen is the longest origin the chart accepts.
const MaxOriginLen = 270

var digestRE = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)

// ImageRE is the shape of a container agent's image (ADR 0015): a registry host (optional port), at least one path segment,
// and a sha256 digest. A tag next to the digest is refused, so an image has one meaning.
var ImageRE = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+@sha256:[0-9a-f]{64}$`)

// imagePrefixRE is the shape of an operator's registry prefix: the host, at least one path segment, a trailing slash.
var imagePrefixRE = regexp.MustCompile(`^[a-z0-9.-]+(:[0-9]+)?(/[a-z0-9._-]+)+/$`)

type Adapters struct {
	// Runtime is the adapter of the builtin runtime type (kept so that an older catalog still loads).
	Runtime string `json:"runtime"`
	// Runtimes names the adapter per runtime type (builtin, container). Absent means {builtin: Runtime}.
	Runtimes     map[string]string `json:"runtimes"`
	ModelGateway string            `json:"modelGateway"`
	Tools        string            `json:"tools"`
}

type Namespaces struct {
	Agents  string `json:"agents"`  // where definitions live and objects are written
	Gateway string `json:"gateway"` // where the controller's key ConfigMap lives
	Tools   string `json:"tools"`   // the tool servers' namespace: egress into it is refused
	// Endpoints are the namespaces of the endpoints of mcp.endpoints (ADR 0026): egress into them is refused in every form, so that the guard does not depend on the shape of the name
	Endpoints []string `json:"endpoints,omitempty"`
	// Servers is the namespace of the MCP servers of mcp.servers (mcp.serversNamespace, ADR 0031 Amendment 1), empty when they stay in the tools namespace: egress into it is refused
	Servers string `json:"servers,omitempty"`
}

// Feature is knowledge or notify: an optional service that adds tools and a prompt to an agent.
type Feature struct {
	Available bool     `json:"available"`
	Tools     []string `json:"tools"`  // agent-side names, in the order the chart adds them
	Prompt    string   `json:"prompt"` // addition to the system prompt, tool names already substituted
}

// Memory is the platform-level fact about long-term memory. The runtime adapter's own settings (for example the shared
// embedding model object) are in the adapter's section.
type Memory struct {
	Available      bool   `json:"available"`      // the memory stack is installed
	ExpiryEnabled  bool   `json:"expiryEnabled"`  // the job that enforces the time limit runs
	DefaultTTLDays int    `json:"defaultTtlDays"` // the runtime's default when a definition sets none
	Prompt         string `json:"prompt"`
}

type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// KagentSettings is the runtime adapter's own section of the catalog (runtime.kagent). Nothing outside the adapter reads it.
type KagentSettings struct {
	HarnessImage      string   `json:"harnessImage"`
	WorkerPool        string   `json:"workerPool"`
	SnapshotLocation  string   `json:"snapshotLocation"`
	HarnessEnv        []EnvVar `json:"harnessEnv"`        // OTEL_PROPAGATORS when observability and baggage are on, else []
	MemoryModelConfig string   `json:"memoryModelConfig"` // name of the shared embedding model config
}

// RuntimeSections holds one section per runtime adapter; the one named in adapters.runtime must be present.
type RuntimeSections struct {
	Kagent    *KagentSettings    `json:"kagent"`
	Container *ContainerSettings `json:"container"`
}

// ContainerSettings is the container runtime adapter's own section (runtime.container): where the user's image runs and
// which pods the per-agent NetworkPolicy lets it talk to. All of it is operator-owned; a definition cannot reach any of it.
type ContainerSettings struct {
	Namespace          string            `json:"namespace"`          // the workload namespace
	RuntimeClassName   string            `json:"runtimeClassName"`   // optional (for example gVisor's runsc)
	GatewayPodSelector map[string]string `json:"gatewayPodSelector"` // the model gateway's pods
	GatewayNamespace   string            `json:"gatewayNamespace"`
	GatewayPort        int               `json:"gatewayPort"`     // the gateway pods' port (default 8080)
	GateNamespace      string            `json:"gateNamespace"`   // the A2A gate's namespace: the only caller allowed in
	GatePodSelector    map[string]string `json:"gatePodSelector"` // the A2A gate's pods
	DNSNamespace       string            `json:"dnsNamespace"`    // default kube-system
	// DNSExtraCIDRs are more peers of the DNS rule, for a cluster whose pods ask a node-local address (NodeLocal DNSCache). Port 53 only. Empty by default; never /0.
	DNSExtraCIDRs   []string `json:"dnsExtraCIDRs,omitempty"`
	ImagePullPolicy string   `json:"imagePullPolicy"` // Always (default) or IfNotPresent; the quick start image exists only on the node
	WorkloadPort    int      `json:"-"`               // the Service port, fixed: the gate builds http://<name>.<ns>:8080
}

// WorkloadServicePort is the port every container agent's Service listens on; the gate builds its upstream from it.
const WorkloadServicePort = 8080

// ToolhiveProfile is one tool profile in the tools adapter's own section.
type ToolhiveProfile struct {
	Name       string   `json:"name"`
	ToolServer string   `json:"toolServer"` // name of the tool-server object an agent with this profile uses
	CodeMode   bool     `json:"codeMode"`
	Tools      []string `json:"tools"` // agent-side names the profile offers, the code-mode tool included when codeMode
	// VirtualServer is the name of the profile's own tool server object, in namespaces.tools, and Backends the names of the backends the
	// profile draws its tools from (issue 389). Together they let the adapter say whether the profile's tool server is ready without the
	// runtime's list of discovered tools. Both are absent in an older catalog (the adapter then has no source of its own).
	VirtualServer string   `json:"virtualServer,omitempty"`
	Backends      []string `json:"backends,omitempty"`
	// Workload is set only for a profile the operator opened to container agents (ADR 0019): the second tool server of the
	// profile, which accepts a Kubernetes ServiceAccount token of the workload namespace.
	Workload *WorkloadAccess `json:"workload,omitempty"`
}

var objectName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

// validateVirtual checks virtualServer and backends: both or neither, valid object names, and a tools namespace to read in.
func (p ToolhiveProfile) validateVirtual(at, toolsNS string) []error {
	if p.VirtualServer == "" && len(p.Backends) == 0 {
		return nil
	}
	var errs []error
	if p.VirtualServer == "" || len(p.Backends) == 0 {
		return []error{fmt.Errorf("%s: virtualServer and backends are set together", at)}
	}
	if !objectName.MatchString(p.VirtualServer) {
		errs = append(errs, fmt.Errorf("%s: virtualServer %q is not a valid object name", at, p.VirtualServer))
	}
	for _, b := range p.Backends {
		if !objectName.MatchString(b) {
			errs = append(errs, fmt.Errorf("%s: backend %q is not a valid object name", at, b))
		}
	}
	if toolsNS == "" {
		errs = append(errs, fmt.Errorf("%s: virtualServer needs namespaces.tools", at))
	}
	return errs
}

// WorkloadAccess is how a container agent reaches the tools of a profile (ADR 0019): the URL it calls, the audience of the
// token the kubelet projects into its pod, and the pods and port its NetworkPolicy may reach.
type WorkloadAccess struct {
	URL         string            `json:"url"`
	Audience    string            `json:"audience"`
	Namespace   string            `json:"namespace"`
	PodSelector map[string]string `json:"podSelector"`
	Port        int               `json:"port"`
}

var audienceRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)

// validate checks one workload entry. It must point into the tools namespace: anything else would let the catalog open a path
// from foreign code to some other service.
func (w *WorkloadAccess) validate(prefix, toolsNS string) []error {
	var errs []error
	if u, err := url.Parse(w.URL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		errs = append(errs, fmt.Errorf("%s.url must be an http or https URL with a host and no user", prefix))
	} else if h := u.Hostname(); toolsNS == "" || !(strings.HasSuffix(h, "."+toolsNS+".svc.cluster.local") || strings.HasSuffix(h, "."+toolsNS+".svc")) {
		errs = append(errs, fmt.Errorf("%s.url must name a Service of the tools namespace (<name>.%s.svc[.cluster.local])", prefix, toolsNS))
	}
	if !audienceRE.MatchString(w.Audience) {
		errs = append(errs, fmt.Errorf("%s.audience must be lower case letters, digits, dots and dashes", prefix))
	}
	if w.Namespace == "" || w.Namespace != toolsNS {
		errs = append(errs, fmt.Errorf("%s.namespace must be the tools namespace %q", prefix, toolsNS))
	}
	if len(w.PodSelector) == 0 {
		errs = append(errs, fmt.Errorf("%s.podSelector must name at least one label", prefix))
	}
	for k, v := range w.PodSelector {
		if k == "" || v == "" {
			errs = append(errs, fmt.Errorf("%s.podSelector must not have an empty key or value", prefix))
		}
	}
	if w.Port < 1 || w.Port > 65535 {
		errs = append(errs, fmt.Errorf("%s.port must be 1..65535", prefix))
	}
	return errs
}

// ToolhiveSettings is the tools adapter's own section of the catalog (tools.toolhive).
type ToolhiveSettings struct {
	CodeModeTool string            `json:"codeModeTool"` // the name of the code-mode tool a profile with codeMode offers
	Profiles     []ToolhiveProfile `json:"profiles"`
	// ChartProfiles are tool profiles that only chart agents (agents[] in the chart values) use: a profile with an endpoint tool
	// of a tool group of its own (ADR 0026 A6) and a diagnostics profile (ADR 0025), unless definitions may use them. They are
	// listed so the console can show them. They are never resolved (Profile does not look here), so a definition that names one
	// is refused as an unknown profile and nothing a built agent may select changes. Absent when there is none.
	ChartProfiles []ToolhiveProfile `json:"chartProfiles,omitempty"`
	// RegistryGateways is what the adapter needs to render the tool gateways of the governed registry (ADR 0033 Amendment 7). Absent unless the registry is on.
	RegistryGateways *RegistryGateways `json:"registryGateways,omitempty"`
}

// RegistryGateways holds the chart's facts that the tools adapter writes into the tool gateways of the registry: the one Role they are bound to, the shared
// identity settings their callers' tokens are checked with, the port, the tool name prefix and the only peers that may call them.
type RegistryGateways struct {
	Role           string `json:"role"`           // the one Role of every registry gateway (no right on Secrets)
	IdentityConfig string `json:"identityConfig"` // the chart's shared identity settings in the tools namespace
	Port           int    `json:"port"`
	PrefixFormat   string `json:"prefixFormat"` // must be "{workload}_": the tool names an agent sees are <entry>_<tool>
	// LinkTimeout and LinkTokenSeconds are the settings of the link (the runtime's tool server object, one for each gateway, in the agents namespace): how long a
	// call may take, and the lifetime of the token its callers present (ADR 0033 Amendment 10, point 6). They are the values the chart's own links use.
	LinkTimeout      string `json:"linkTimeout"`
	LinkTokenSeconds int    `json:"linkTokenSeconds"`
	// Peers are the callers a gateway admits (its network policy): the egress proxy of the agent sandboxes and the runtime's controller. At most two.
	Peers []GatewayPeer `json:"peers"`
}

// GatewayPeer is a namespace and the labels of the pods in it that may call a registry gateway.
type GatewayPeer struct {
	Namespace string            `json:"namespace"`
	PodLabels map[string]string `json:"podLabels"`
}

var linkTimeoutRE = regexp.MustCompile(`^[1-9][0-9]{0,3}[sm]$`)

var nsLabelNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

func (g *RegistryGateways) validate() []error {
	var errs []error
	if !nsLabelNameRE.MatchString(g.Role) {
		errs = append(errs, errors.New("tools.toolhive.registryGateways.role must be an object name"))
	}
	if !nsLabelNameRE.MatchString(g.IdentityConfig) {
		errs = append(errs, errors.New("tools.toolhive.registryGateways.identityConfig must be an object name"))
	}
	if g.Port < 1 || g.Port > 65535 {
		errs = append(errs, errors.New("tools.toolhive.registryGateways.port must be between 1 and 65535"))
	}
	if !linkTimeoutRE.MatchString(g.LinkTimeout) {
		errs = append(errs, errors.New("tools.toolhive.registryGateways.linkTimeout must be a duration such as 60s"))
	}
	if g.LinkTokenSeconds < 300 || g.LinkTokenSeconds > 3600 {
		errs = append(errs, errors.New("tools.toolhive.registryGateways.linkTokenSeconds must be between 300 and 3600"))
	}
	if g.PrefixFormat != "{workload}_" {
		errs = append(errs, errors.New(`tools.toolhive.registryGateways.prefixFormat must be "{workload}_"`))
	}
	if len(g.Peers) < 1 || len(g.Peers) > 2 {
		errs = append(errs, errors.New("tools.toolhive.registryGateways.peers must list one or two peers (the egress proxy of the sandboxes, and the runtime's controller)"))
	}
	for i, p := range g.Peers {
		if !nsLabelNameRE.MatchString(p.Namespace) {
			errs = append(errs, fmt.Errorf("tools.toolhive.registryGateways.peers[%d].namespace must be a namespace name", i))
		}
		if len(p.PodLabels) == 0 {
			errs = append(errs, fmt.Errorf("tools.toolhive.registryGateways.peers[%d].podLabels must not be empty: a peer with no labels would admit every pod of its namespace", i))
		}
	}
	return errs
}

// Profile returns the profile called name.
func (t *ToolhiveSettings) Profile(name string) (ToolhiveProfile, bool) {
	for _, p := range t.Profiles {
		if p.Name == name {
			return p, true
		}
	}
	return ToolhiveProfile{}, false
}

// ToolSections holds one section per tools adapter.
type ToolSections struct {
	Toolhive *ToolhiveSettings `json:"toolhive"`
}

// Catalog is everything that exists on the platform. The top level is platform-level; what only one adapter needs is in
// that adapter's section under runtime or tools.
type Catalog struct {
	Adapters       Adapters          `json:"adapters"`
	Namespaces     Namespaces        `json:"namespaces"`
	GatewayBaseURL string            `json:"gatewayBaseUrl"`
	Models         []string          `json:"models"`
	Runtime        RuntimeSections   `json:"runtime"`
	Tools          ToolSections      `json:"tools"`
	Knowledge      Feature           `json:"knowledge"`
	Notify         Feature           `json:"notify"`
	Memory         Memory            `json:"memory"`
	Skills         map[string]string `json:"skills"`  // name -> OCI ref pinned by digest
	GateURL        string            `json:"gateUrl"` // empty when the A2A gate is off
	// ReservedNames are the names taken in the agents namespace (namespaces.agents) by chart agents and platform services.
	ReservedNames []string `json:"reservedNames"`
	// Registry is the chart's fact about the seeded registry items (ADR 0033 section 6, Amendment 11). Absent unless the registry is on.
	Registry *CatalogRegistry `json:"registry,omitempty"`
}

// CatalogRegistry holds the list of the seeded versions in force. The chart renders it with the seeded objects, from the same values, so a list and the
// objects of one install run agree. It is not a file people edit: a hash that is not in it retires the chart- version that has it.
type CatalogRegistry struct {
	// SeedHashes are the full content hashes (sha256:<64 hex>) of the chart-seeded versions. An empty list is valid and fails closed: no chart- version is served.
	SeedHashes []string `json:"seedHashes"`
	// SeedOrigins are the origins of the seeded endpoints (scheme://host[:port], normal form). They are not the operator's allowedRemoteOrigins: they admit a seeded
	// version (a chart- version of the platform namespace whose hash is in SeedHashes) and no other, and they never reach the tool gateway controller.
	SeedOrigins []string `json:"seedOrigins,omitempty"`
	// SeedProfiles are the names of the tool profiles that the chart seeded (ADR 0033 Amendment 12): a string spec.toolProfile of one of these names goes
	// through the registry, any other name stays on the catalog path. A list that is there and empty says that nothing is seeded; a missing list (nil) is
	// unknown, and then no string toolProfile is answered from the catalog (fail closed).
	SeedProfiles []string `json:"seedProfiles,omitempty"`
}

// MaxSeedHashes bounds the list: the chart seeds one version per tool server, endpoint and profile, and the quota of the platform namespace is the limit behind it.
const MaxSeedHashes = 2000

var seedProfileRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

var seedHashRE = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (r *CatalogRegistry) validate() []error {
	var errs []error
	if len(r.SeedHashes) > MaxSeedHashes {
		errs = append(errs, fmt.Errorf("registry.seedHashes lists %d hashes, at most %d", len(r.SeedHashes), MaxSeedHashes))
	}
	seen := map[string]bool{}
	for i, h := range r.SeedHashes {
		if !seedHashRE.MatchString(h) {
			errs = append(errs, fmt.Errorf("registry.seedHashes[%d] is not a hash (sha256: and 64 lower case hex digits)", i))
		}
		if seen[h] {
			errs = append(errs, fmt.Errorf("registry.seedHashes[%d] is listed twice", i))
		}
		seen[h] = true
	}
	if len(r.SeedOrigins) > MaxSeedHashes {
		errs = append(errs, fmt.Errorf("registry.seedOrigins lists %d origins, at most %d", len(r.SeedOrigins), MaxSeedHashes))
	}
	if len(r.SeedProfiles) > MaxSeedHashes {
		errs = append(errs, fmt.Errorf("registry.seedProfiles lists %d names, at most %d", len(r.SeedProfiles), MaxSeedHashes))
	}
	seenP := map[string]bool{}
	for i, n := range r.SeedProfiles {
		if !seedProfileRE.MatchString(n) || len(n) > 40 {
			errs = append(errs, fmt.Errorf("registry.seedProfiles[%d] is not an item name (a DNS label of at most 40 characters)", i))
		}
		if seenP[n] {
			errs = append(errs, fmt.Errorf("registry.seedProfiles[%d] is listed twice", i))
		}
		seenP[n] = true
	}
	seenO := map[string]bool{}
	for i, o := range r.SeedOrigins {
		if n, ok := registry.NormalOrigin(o); !ok || n != o {
			errs = append(errs, fmt.Errorf("registry.seedOrigins[%d] is not an origin in normal form (scheme://host[:port], lower case, no path, no wildcard)", i))
		}
		if seenO[o] {
			errs = append(errs, fmt.Errorf("registry.seedOrigins[%d] is listed twice", i))
		}
		seenO[o] = true
	}
	return errs
}

func (c *Catalog) HasModel(m string) bool { return slices.Contains(c.Models, m) }

// ToolProfile is a tool profile as the platform sees it: a name, what it offers, and an opaque reference to whatever
// serves it (only the runtime adapter reads Backend).
type ToolProfile struct {
	Name    string
	Backend string
	Tools   []string
	// Workload is how a container agent reaches this profile; nil when the operator has not opened it to container agents.
	Workload *WorkloadAccess
}

// ToolResolver turns a profile name into what it offers. It is what the Tools adapter provides.
type ToolResolver interface {
	Profile(name string) (ToolProfile, bool)
	Profiles() []string
	// Missing explains, in one sentence, why the profile does not offer the tool.
	Missing(p ToolProfile, tool string) string
}

func loadJSON(path string, into any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("parse %s: trailing data after the JSON document", path)
	}
	return nil
}

// LoadCatalog reads and checks the catalog file.
func LoadCatalog(path string) (*Catalog, error) {
	var c Catalog
	if err := loadJSON(path, &c); err != nil {
		return nil, err
	}
	if err := c.validate(); err != nil {
		return nil, fmt.Errorf("catalog %s: %w", path, err)
	}
	return &c, nil
}

func (c *Catalog) validate() error {
	var errs []error
	need := func(name, v string) {
		if strings.TrimSpace(v) == "" {
			errs = append(errs, fmt.Errorf("%s is required", name))
		}
	}
	need("adapters.runtime", c.Adapters.Runtime)
	need("adapters.modelGateway", c.Adapters.ModelGateway)
	need("adapters.tools", c.Adapters.Tools)
	need("namespaces.agents", c.Namespaces.Agents)
	need("namespaces.gateway", c.Namespaces.Gateway)
	need("namespaces.tools", c.Namespaces.Tools)
	if c.Adapters.Runtime == "kagent" {
		if k := c.Runtime.Kagent; k == nil {
			errs = append(errs, errors.New("runtime.kagent is required when adapters.runtime is kagent"))
		} else {
			need("runtime.kagent.harnessImage", k.HarnessImage)
			need("runtime.kagent.workerPool", k.WorkerPool)
			need("runtime.kagent.snapshotLocation", k.SnapshotLocation)
			if c.Memory.Available {
				need("runtime.kagent.memoryModelConfig", k.MemoryModelConfig)
			}
		}
	}
	errs = append(errs, c.validateRuntimes()...)
	if c.Registry != nil {
		errs = append(errs, c.Registry.validate()...)
	}
	if c.Adapters.Tools == "toolhive" {
		t := c.Tools.Toolhive
		if t == nil {
			errs = append(errs, errors.New("tools.toolhive is required when adapters.tools is toolhive"))
		} else {
			need("tools.toolhive.codeModeTool", t.CodeModeTool)
			if t.RegistryGateways != nil {
				errs = append(errs, t.RegistryGateways.validate()...)
			}
			seen := map[string]bool{}
			for i, p := range t.Profiles {
				if p.Name == "" || seen[p.Name] {
					errs = append(errs, fmt.Errorf("tools.toolhive.profiles[%d]: name is empty or used twice", i))
				}
				seen[p.Name] = true
				if p.ToolServer == "" {
					errs = append(errs, fmt.Errorf("tools.toolhive.profiles[%d] (%s): toolServer is required", i, p.Name))
				}
				if len(p.Tools) == 0 {
					errs = append(errs, fmt.Errorf("tools.toolhive.profiles[%d] (%s): tools must not be empty", i, p.Name))
				}
				if p.CodeMode != slices.Contains(p.Tools, t.CodeModeTool) {
					errs = append(errs, fmt.Errorf("tools.toolhive.profiles[%d] (%s): %s must be in tools exactly when codeMode is true", i, p.Name, t.CodeModeTool))
				}
				if p.Workload != nil {
					errs = append(errs, p.Workload.validate(fmt.Sprintf("tools.toolhive.profiles[%d] (%s): workload", i, p.Name), c.Namespaces.Tools)...)
				}
				errs = append(errs, p.validateVirtual(fmt.Sprintf("tools.toolhive.profiles[%d] (%s)", i, p.Name), c.Namespaces.Tools)...)
			}
			for i, p := range t.ChartProfiles {
				if p.Name == "" || seen[p.Name] {
					errs = append(errs, fmt.Errorf("tools.toolhive.chartProfiles[%d]: name is empty or used twice or is also in profiles", i))
				}
				seen[p.Name] = true
				if p.ToolServer == "" {
					errs = append(errs, fmt.Errorf("tools.toolhive.chartProfiles[%d] (%s): toolServer is required", i, p.Name))
				}
				if len(p.Tools) == 0 {
					errs = append(errs, fmt.Errorf("tools.toolhive.chartProfiles[%d] (%s): tools must not be empty", i, p.Name))
				}
				if p.Workload != nil {
					errs = append(errs, fmt.Errorf("tools.toolhive.chartProfiles[%d] (%s): a chart-only profile is not open to container agents (no workload)", i, p.Name))
				}
			}
		}
	}
	if u, err := url.Parse(c.GatewayBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("gatewayBaseUrl must be an http or https URL"))
	}
	if c.GateURL != "" {
		if u, err := url.Parse(c.GateURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, errors.New("gateUrl must be empty or an http or https URL"))
		}
	}
	if len(c.Models) == 0 {
		errs = append(errs, errors.New("models must list at least one gateway model"))
	}
	for _, f := range []struct {
		n string
		f Feature
	}{{"knowledge", c.Knowledge}, {"notify", c.Notify}} {
		if f.f.Available && (len(f.f.Tools) == 0 || strings.TrimSpace(f.f.Prompt) == "") {
			errs = append(errs, fmt.Errorf("%s: available needs tools and prompt", f.n))
		}
	}
	if c.Memory.Available {
		need("memory.prompt", c.Memory.Prompt)
		if c.Memory.DefaultTTLDays < 1 {
			errs = append(errs, errors.New("memory.defaultTtlDays must be at least 1"))
		}
	}
	for n, ref := range c.Skills {
		if !digestRE.MatchString(ref) {
			errs = append(errs, fmt.Errorf("skill %q must be a digest-pinned OCI ref (...@sha256:<64 hex>)", n))
		}
	}
	return errors.Join(errs...)
}

// Policy is what the operator allows. A list that is empty allows nothing; the single entry "*" allows everything the
// catalog has.
type PolicyMemory struct {
	Allowed       bool `json:"allowed"`
	MaxTTLDays    int  `json:"maxTtlDays"`
	RequireExpiry bool `json:"requireExpiry"`
}

type PolicyEgress struct {
	AllowedOrigins []string `json:"allowedOrigins"`
	// InClusterDestinations are the only in-cluster destinations (exact host:port) a definition's egress may name; the rule
	// that refuses every in-cluster destination has exactly this exception. Default none. Never the tools, agents or gateway namespace, kube-system or the Kubernetes API (CheckPolicy).
	InClusterDestinations []string `json:"inClusterDestinations"`
}

type Policy struct {
	// AllowedRuntimes lists the runtime types a definition may use. Absent or empty means only builtin.
	AllowedRuntimes    []string       `json:"allowedRuntimes"`
	Runtimes           PolicyRuntimes `json:"runtimes"`
	MaxAgents          int            `json:"maxAgents"`
	AllowedModels      []string       `json:"allowedModels"`
	RequireToolProfile bool           `json:"requireToolProfile"`
	AllowedProfiles    []string       `json:"allowedProfiles"`
	AllowKnowledge     bool           `json:"allowKnowledge"`
	AllowNotify        bool           `json:"allowNotify"`
	AllowedSkills      []string       `json:"allowedSkills"`
	Memory             PolicyMemory   `json:"memory"`
	Egress             PolicyEgress   `json:"egress"`
	// ReservedNames are more names a definition may not use: "name" in every namespace, "namespace/name" in that one.
	ReservedNames []string `json:"reservedNames"`
	// SuspendAll is the operator's stop switch: every definition is treated as suspended.
	SuspendAll bool `json:"suspendAll"`
	// BudgetClass is the one budget class of every definition (ADR 0029): the name written into the gateway key entry of each agent made from a
	// definition. Empty is the default budget. The operator sets it; a definition has no field for it.
	BudgetClass string `json:"budgetClass,omitempty"`
	// Access is the policy of AgentAccess resources (ADR 0016). nil: the feature is off.
	Access *PolicyAccess `json:"access,omitempty"`
	// Registry is the policy of the governed registry (ADR 0033). nil: the registry is off and the controller starts no registry watch.
	Registry *PolicyRegistry `json:"registry,omitempty"`
}

// BudgetClassRE is a DNS label of at most 40 characters; "default" is reserved (ADR 0029).
var BudgetClassRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$`)

func allowed(list []string, v string) bool {
	return slices.Contains(list, "*") || slices.Contains(list, v)
}

func (p *Policy) ModelAllowed(m string) bool   { return allowed(p.AllowedModels, m) }
func (p *Policy) ProfileAllowed(n string) bool { return allowed(p.AllowedProfiles, n) }
func (p *Policy) SkillAllowed(n string) bool   { return allowed(p.AllowedSkills, n) }

// InClusterAllowed reports whether hostPort ("host:port", lower case) is one of the operator's listed destinations.
func (p *Policy) InClusterAllowed(hostPort string) bool {
	return slices.Contains(p.Egress.InClusterDestinations, hostPort)
}

// inClusterRE is a destination the operator may list: a service name qualified by its namespace (".svc" and
// ".svc.cluster.local" forms, or just <service>.<namespace>), a numeric port. No scheme, no wildcard, no address.
var inClusterRE = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?(\.[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?)+:([1-9][0-9]{0,3}|[1-5][0-9]{4}|6[0-4][0-9]{3}|65[0-4][0-9]{2}|655[0-2][0-9]|6553[0-5])$`)

var reservedRE = regexp.MustCompile(`^([a-z0-9]([-a-z0-9]*[a-z0-9])?/)?[a-z]([-a-z0-9]*[a-z0-9])?$`)

// ReservedIn reports whether name is reserved in namespace ns. The catalog's names are those of chart agents and platform
// services, which live in the agents namespace; the policy's apply in every namespace ("name") or in one ("namespace/name").
func ReservedIn(c *Catalog, p *Policy, ns, name string) bool {
	if ns == c.Namespaces.Agents && slices.Contains(c.ReservedNames, name) {
		return true
	}
	return slices.Contains(p.ReservedNames, name) || slices.Contains(p.ReservedNames, ns+"/"+name)
}

// InternalSuffixes are the last labels of names that only look public: nothing offline can tell whether `printer.local` or
// `wiki.corp` resolves inside the cluster's network, so a host that ends in one of them is treated as internal. `example` is
// there on purpose and `example.org`, `example.com` and `example.net` are not: those are real names.
var InternalSuffixes = []string{"internal", "local", "localhost", "svc", "cluster", "lan", "home", "corp", "test", "invalid", "example"}

// HostInNamespace reports whether host (lower case, no port) is a name inside the Kubernetes namespace ns, under any cluster
// domain: it ends with ".<ns>", or it has the labels ".<ns>.svc." or ".<ns>.pod." (a service or a pod name, with or without the
// cluster domain). A name that merely contains the namespace as a label (docs.kagent.dev) is not inside it, and the bare
// namespace name is a single label, which InternalEgressHost refuses.
func HostInNamespace(host, ns string) bool {
	if ns == "" {
		return false
	}
	p := "." + host + "."
	return strings.HasSuffix(host, "."+ns) || strings.Contains(p, "."+ns+".svc.") || strings.Contains(p, "."+ns+".pod.")
}

// ControllerPorts are the ports of the runtime controller (A2A and TLS). No egress origin may use one, whatever its host: a name that
// resolves inside the cluster would otherwise reach the controller by a route that has no identity of its own.
const ControllerPorts = "8083, 8444"

// ControllerPortOrigin reports whether the origin (scheme://host[:port]) names a port of the runtime controller.
func ControllerPortOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && (u.Port() == "8083" || u.Port() == "8444")
}

// ClusterNameWildcard reports whether host (lower case, no port, as written in the origin) is a wildcard over service or pod
// names: "*." followed by the label svc or pod. One wildcard label would stand for any service or pod of a namespace.
func ClusterNameWildcard(host string) bool {
	b, ok := strings.CutPrefix(host, "*.")
	if !ok {
		return false
	}
	return slices.ContainsFunc([]string{"svc", "pod"}, func(l string) bool { return b == l || strings.HasPrefix(b, l+".") })
}

// ForbiddenEgressHost reports whether host may never be an egress destination, listed by the operator or not, and says why:
// a name inside the tools, agents or gateway namespace or kube-system (it would reach a platform service around that
// service's own controls), or the Kubernetes API service (kubernetes.default and its .svc forms).
func ForbiddenEgressHost(host string, ns Namespaces) (string, bool) {
	for _, n := range []struct{ what, name string }{{"tools", ns.Tools}, {"agents", ns.Agents}, {"gateway", ns.Gateway}, {"kube-system", "kube-system"}} {
		if HostInNamespace(host, n.name) {
			if n.what == "tools" {
				return fmt.Sprintf("inside the tools namespace %q: that would reach a tool server around its profile", n.name), true
			}
			return fmt.Sprintf("inside the %s namespace %q: that would reach a platform service around its own controls", n.what, n.name), true
		}
	}
	if ns.Servers != "" && HostInNamespace(host, ns.Servers) {
		return fmt.Sprintf("inside the namespace %q of the MCP servers: that would reach an unauthenticated tool server proxy around its profile", ns.Servers), true
	}
	for _, n := range ns.Endpoints {
		if HostInNamespace(host, n) {
			return fmt.Sprintf("inside the namespace %q of an endpoint of mcp.endpoints: that would reach the endpoint around its tool profile", n), true
		}
	}
	if host == "kubernetes" || host == "kubernetes.default" || strings.HasPrefix(host, "kubernetes.default.") {
		return "the Kubernetes API service", true
	}
	return "", false
}

// publicTLDRE is the shape of a public top level domain: two to 63 letters, or a punycode label. A Kubernetes namespace name often has a dash or a digit
// (fernvale-records, team1) and then cannot be a top level domain, so `<service>.<namespace>`, the short form of a cluster name, is told from a public name.
// A namespace of letters only (payments) has the shape of a top level domain, and nothing offline can tell the two apart.
var publicTLDRE = regexp.MustCompile(`^([a-z]{2,63}|xn--[a-z0-9-]{1,59})$`)

// InternalEgressHost reports whether host (lower case, no port, a leading "*." already cut) is not a public name from the
// cluster's point of view: an address, a name without a dot, a name whose last label is an InternalSuffixes entry or has not the shape of
// a top level domain (the short form <service>.<namespace>, ADR 0026), or a name with a ".svc." or ".pod." label, or one that ends in ".pod" (a cluster service or pod name under any cluster
// domain). Such a host is refused unless the operator lists exactly its host:port.
func InternalEgressHost(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	i := strings.LastIndexByte(host, '.')
	if i < 0 {
		return true
	}
	return slices.Contains(InternalSuffixes, host[i+1:]) || !publicTLDRE.MatchString(host[i+1:]) || strings.Contains(host, ".svc.") || strings.Contains(host, ".pod.") || strings.HasSuffix(host, ".pod")
}

// CheckPolicy checks the policy against the catalog: an in-cluster destination may never be one that reaches a platform
// service around its own controls (see ForbiddenEgressHost).
func CheckPolicy(c *Catalog, p *Policy) error {
	var errs []error
	for _, d := range p.Egress.InClusterDestinations {
		h, _, _ := strings.Cut(d, ":")
		if why, bad := ForbiddenEgressHost(h, c.Namespaces); bad {
			errs = append(errs, fmt.Errorf("egress.inClusterDestinations entry %q is %s and can never be listed", d, why))
		}
	}
	return errors.Join(errs...)
}

// LoadPolicy reads and checks the policy file.
func LoadPolicy(path string) (*Policy, error) {
	var p Policy
	if err := loadJSON(path, &p); err != nil {
		return nil, err
	}
	var errs []error
	if p.MaxAgents < 0 {
		errs = append(errs, errors.New("maxAgents must not be negative"))
	}
	if p.Memory.MaxTTLDays < 0 {
		errs = append(errs, errors.New("memory.maxTtlDays must not be negative"))
	}
	if p.Memory.Allowed && p.Memory.MaxTTLDays < 1 {
		errs = append(errs, errors.New("memory.maxTtlDays must be at least 1 when memory.allowed is true"))
	}
	for _, o := range p.Egress.AllowedOrigins {
		if !OriginRE.MatchString(o) || len(o) > MaxOriginLen {
			errs = append(errs, fmt.Errorf("egress.allowedOrigins entry %q is not an origin (https://host[:port], one leading *. wildcard allowed)", o))
		}
	}
	seenDest := map[string]bool{}
	for _, d := range p.Egress.InClusterDestinations {
		if !inClusterRE.MatchString(d) || net.ParseIP(strings.Split(d, ":")[0]) != nil {
			errs = append(errs, fmt.Errorf("egress.inClusterDestinations entry %q must be host:port, with a namespace-qualified service name (service.namespace.svc:5000) and a numeric port", d))
		}
		if seenDest[d] {
			errs = append(errs, fmt.Errorf("egress.inClusterDestinations lists %q twice", d))
		}
		seenDest[d] = true
	}
	for _, n := range p.ReservedNames {
		if !reservedRE.MatchString(n) {
			errs = append(errs, fmt.Errorf("reservedNames entry %q must be a name or namespace/name", n))
		}
	}
	if p.BudgetClass != "" && (p.BudgetClass == "default" || !BudgetClassRE.MatchString(p.BudgetClass)) {
		errs = append(errs, fmt.Errorf("budgetClass %q must be a DNS label of at most 40 characters and not \"default\"", p.BudgetClass))
	}
	errs = append(errs, p.validateRuntimes()...)
	if p.Access != nil {
		errs = append(errs, p.Access.validate()...)
	}
	if p.Registry != nil {
		errs = append(errs, p.Registry.validate()...)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, fmt.Errorf("policy %s: %w", path, err)
	}
	return &p, nil
}
