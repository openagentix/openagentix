// Package config loads the console's settings from environment variables.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

var grantCallerRE = regexp.MustCompile(`^serviceaccount:[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?/[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
var nsRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

const (
	saDir         = "/var/run/secrets/kubernetes.io/serviceaccount"
	DemoToken     = "demo-token"
	defaultKagent = "api.kagent.dev/v1alpha3"
)

// Config holds all settings.
type Config struct {
	Addr           string
	TokenFile      string
	CatalogFile    string
	PolicyFile     string
	Namespace      string // empty: the catalog's agents namespace
	Viewer         bool
	KubeAPI        string
	KubeTokenFile  string
	KubeCAFile     string
	KagentAPI      string
	Context        string
	RequestTimeout time.Duration
	LogLevel       string

	DevFake       bool
	DevFakeSettle time.Duration

	// AllowedHosts are Host names accepted besides localhost, 127.0.0.1 and [::1] (CONSOLE_ALLOWED_HOSTS).
	AllowedHosts []string
	// TrustedProxies are the address ranges of the proxies in front of the console (CONSOLE_TRUSTED_PROXIES, comma-separated CIDRs or single addresses).
	// Empty (the default): X-Forwarded-For is never read.
	TrustedProxies      []netip.Prefix
	AuthFailLimit       int    // failed sign-ins per address per minute before 429 (default 10)
	AuthFailLimitGlobal int    // the same over all addresses (default 100)
	ValidatePerMinute   int    // POST /agents/validate per identity per minute (default 60)
	HSTS                bool   // send Strict-Transport-Security
	MetricsURL          string // CONSOLE_METRICS_URL: base URL of a Prometheus-compatible query API; empty: no metrics
	TracesURL           string // CONSOLE_TRACES_URL: base URL of the Jaeger query API; empty: no traces
	SchedulesNamespace  string // CONSOLE_SCHEDULES_NAMESPACE: where the chart's schedule CronJobs are; empty: the Schedules page says so
	GateNamespace       string // CONSOLE_GATE_NAMESPACE: where the A2A gate's rules ConfigMap is; empty: the Access page says so
	// AccessResources (CONSOLE_ACCESS_RESOURCES) makes the Access page list the AgentAccess resources of the agents namespace next to the gate's rules (ADR 0016).
	// PlaygroundGrantCaller (CONSOLE_PLAYGROUND_GRANT_CALLER, serviceaccount:<namespace>/<name>) is the identity whose accepted, ready rules also add agents to
	// the Playground's list. Both off by default.
	AccessResources       bool
	PlaygroundGrantCaller string
	ListMax               int  // most objects of one kind a list reads (default 500)
	AllowInsecureKube     bool // dev only: accept an http:// Kubernetes API address

	// The Playground (ADR 0007): both empty means off. A2AURL is the A2A gate's base URL; A2ATokenFile is the console's projected
	// ServiceAccount token for the gate, read again on every call.
	A2AURL            string
	A2ATokenFile      string
	PlaygroundTimeout time.Duration // how long one turn may take (default 2 minutes)
	// PlaygroundAgents (CONSOLE_PLAYGROUND_AGENTS, namespace/name entries) are the agents the gate lets the console call. The chart writes
	// the same list into the gate rule, from one template helper. nil: not configured, so the page cannot tell and offers every Ready agent.
	PlaygroundAgents []string
	// PlaygroundStream (CONSOLE_PLAYGROUND_STREAM) turns on the streamed turn: the message route answers text/event-stream to a request that asks for it
	// (ADR 0007 Amendment 3). PlaygroundMaxTurns (CONSOLE_PLAYGROUND_MAX_TURNS, 1 to 1000) is the most open turns of this process; 0: the code's 4.
	PlaygroundStream   bool
	PlaygroundMaxTurns int
	// DrainTimeout is how long the console lets the turns in flight run on after SIGTERM before it ends them (CONSOLE_DRAIN_SECONDS, 1 to 600, default 10).
	// New turns are refused from the first moment of the drain.
	DrainTimeout time.Duration

	// The Knowledge page (ADR 0007, Amendment 2): both empty means off. KBURL is the knowledge base's base URL; KBTokenFile is the console's
	// own reader value for GET /v1/stats, read again on every call. It reads counts and times only.
	KBURL       string
	KBTokenFile string
}

var playAgentRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?/[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

const (
	// MinTokenLen is the shortest console token the real mode starts with.
	MinTokenLen = 32
)

func intEnv(getenv func(string) string, key string, def, min, max int) (int, error) {
	v := getenv(key)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < min || n > max {
		return 0, fmt.Errorf("%s must be a whole number between %d and %d", key, min, max)
	}
	return n, nil
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func or(v, d string) string {
	if v != "" {
		return v
	}
	return d
}

// Load reads configuration using getenv (for example os.Getenv).
func Load(getenv func(string) string) (Config, error) {
	c := Config{
		Addr: getenv("CONSOLE_ADDR"), TokenFile: getenv("CONSOLE_TOKEN_FILE"), CatalogFile: getenv("CONSOLE_CATALOG_FILE"),
		PolicyFile: getenv("CONSOLE_POLICY_FILE"), Namespace: getenv("CONSOLE_NAMESPACE"), Viewer: truthy(getenv("CONSOLE_VIEWER")),
		KubeAPI: getenv("CONSOLE_KUBE_API"), KubeTokenFile: or(getenv("CONSOLE_KUBE_TOKEN_FILE"), saDir+"/token"),
		KubeCAFile: getenv("CONSOLE_KUBE_CA_FILE"), KagentAPI: or(getenv("CONSOLE_KAGENT_API"), defaultKagent),
		Context: getenv("CONSOLE_CONTEXT"), RequestTimeout: 15 * time.Second, LogLevel: or(getenv("CONSOLE_LOG_LEVEL"), "info"),
		DevFake: truthy(getenv("CONSOLE_DEV_FAKE")), DevFakeSettle: 8 * time.Second,
	}
	var err error
	if c.AuthFailLimit, err = intEnv(getenv, "CONSOLE_AUTH_FAIL_LIMIT", 10, 1, 1000); err != nil {
		return c, err
	}
	if c.AuthFailLimitGlobal, err = intEnv(getenv, "CONSOLE_AUTH_FAIL_LIMIT_GLOBAL", 100, 1, 100000); err != nil {
		return c, err
	}
	if c.ValidatePerMinute, err = intEnv(getenv, "CONSOLE_VALIDATE_PER_MINUTE", 60, 1, 10000); err != nil {
		return c, err
	}
	if c.MetricsURL, err = urlEnv(getenv, "CONSOLE_METRICS_URL"); err != nil {
		return Config{}, err
	}
	if c.TracesURL, err = urlEnv(getenv, "CONSOLE_TRACES_URL"); err != nil {
		return Config{}, err
	}
	if c.ListMax, err = intEnv(getenv, "CONSOLE_LIST_MAX", 500, 1, 5000); err != nil {
		return c, err
	}
	for _, e := range []struct {
		dst  *string
		name string
	}{{&c.SchedulesNamespace, "CONSOLE_SCHEDULES_NAMESPACE"}, {&c.GateNamespace, "CONSOLE_GATE_NAMESPACE"}} {
		v := strings.TrimSpace(getenv(e.name))
		if v != "" && !nsRE.MatchString(v) {
			return c, fmt.Errorf("%s must be a namespace name (lower case letters, digits and '-')", e.name)
		}
		*e.dst = v
	}
	if c.A2AURL, err = urlEnv(getenv, "CONSOLE_A2A_URL"); err != nil {
		return Config{}, err
	}
	if u, _ := url.Parse(c.A2AURL); u != nil && strings.Trim(u.Path, "/") != "" {
		return c, errors.New("CONSOLE_A2A_URL must be the gate's base address without a path, for example http://a2a-gate.openagentix-gateway.svc.cluster.local:8080")
	}
	c.A2ATokenFile = strings.TrimSpace(getenv("CONSOLE_A2A_TOKEN_FILE"))
	switch {
	case c.A2AURL != "" && c.A2ATokenFile == "":
		return c, errors.New("CONSOLE_A2A_URL is set without CONSOLE_A2A_TOKEN_FILE: the console calls the gate only with its projected token")
	case c.A2AURL == "" && c.A2ATokenFile != "":
		return c, errors.New("CONSOLE_A2A_TOKEN_FILE is set without CONSOLE_A2A_URL")
	}
	if c.KBURL, err = urlEnv(getenv, "CONSOLE_KB_URL"); err != nil {
		return Config{}, err
	}
	if u, _ := url.Parse(c.KBURL); u != nil && strings.Trim(u.Path, "/") != "" {
		return c, errors.New("CONSOLE_KB_URL must be the knowledge base's base address without a path, for example http://kb.openagentix-knowledge.svc.cluster.local:8080")
	}
	c.KBTokenFile = strings.TrimSpace(getenv("CONSOLE_KB_TOKEN_FILE"))
	switch {
	case c.KBURL != "" && c.KBTokenFile == "":
		return c, errors.New("CONSOLE_KB_URL is set without CONSOLE_KB_TOKEN_FILE: the console reads the knowledge base only with its own value")
	case c.KBURL == "" && c.KBTokenFile != "":
		return c, errors.New("CONSOLE_KB_TOKEN_FILE is set without CONSOLE_KB_URL")
	case c.KBTokenFile != "" && !strings.HasPrefix(c.KBTokenFile, "/"):
		return c, errors.New("CONSOLE_KB_TOKEN_FILE must be an absolute path")
	}
	for _, e := range strings.Split(getenv("CONSOLE_PLAYGROUND_AGENTS"), ",") {
		e = strings.TrimSpace(e)
		if e == "" || slices.Contains(c.PlaygroundAgents, e) {
			continue
		}
		if !playAgentRE.MatchString(e) {
			return c, fmt.Errorf("CONSOLE_PLAYGROUND_AGENTS entry %q must be namespace/name", e)
		}
		c.PlaygroundAgents = append(c.PlaygroundAgents, e)
	}
	c.AccessResources = truthy(getenv("CONSOLE_ACCESS_RESOURCES"))
	if v := strings.TrimSpace(getenv("CONSOLE_PLAYGROUND_GRANT_CALLER")); v != "" {
		if !grantCallerRE.MatchString(v) {
			return c, errors.New("CONSOLE_PLAYGROUND_GRANT_CALLER must be serviceaccount:<namespace>/<name>")
		}
		c.PlaygroundGrantCaller = v
	}
	c.PlaygroundTimeout = 2 * time.Minute
	if v := getenv("CONSOLE_PLAYGROUND_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 5*time.Second || d > 10*time.Minute {
			return c, errors.New("CONSOLE_PLAYGROUND_TIMEOUT must be a duration between 5s and 10m")
		}
		c.PlaygroundTimeout = d
	}
	drain, err := intEnv(getenv, "CONSOLE_DRAIN_SECONDS", 10, 1, 600)
	if err != nil {
		return c, err
	}
	c.DrainTimeout = time.Duration(drain) * time.Second
	c.PlaygroundStream = truthy(getenv("CONSOLE_PLAYGROUND_STREAM"))
	if c.PlaygroundMaxTurns, err = intEnv(getenv, "CONSOLE_PLAYGROUND_MAX_TURNS", 0, 1, 1000); err != nil {
		return c, err
	}
	c.HSTS, c.AllowInsecureKube = truthy(getenv("CONSOLE_HSTS")), truthy(getenv("CONSOLE_ALLOW_INSECURE_KUBE_API"))
	for _, h := range strings.Split(getenv("CONSOLE_ALLOWED_HOSTS"), ",") {
		if h = strings.TrimSpace(h); h == "" {
			continue
		}
		if strings.ContainsAny(h, "/ \t@?#") {
			return c, errors.New("CONSOLE_ALLOWED_HOSTS is a comma-separated list of host names (with an optional :port), not URLs")
		}
		c.AllowedHosts = append(c.AllowedHosts, h)
	}
	if c.TrustedProxies, err = parseTrustedProxies(getenv("CONSOLE_TRUSTED_PROXIES")); err != nil {
		return c, err
	}
	if v := getenv("CONSOLE_REQUEST_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < time.Second || d > 5*time.Minute {
			return c, errors.New("CONSOLE_REQUEST_TIMEOUT must be a duration between 1s and 5m")
		}
		c.RequestTimeout = d
	}
	if v := getenv("CONSOLE_DEV_FAKE_SETTLE"); v != "" {
		s, err := strconv.Atoi(v)
		if err != nil || s < 0 {
			return c, errors.New("CONSOLE_DEV_FAKE_SETTLE must be a number of seconds, 0 or more")
		}
		c.DevFakeSettle = time.Duration(s) * time.Second
	}

	if c.DevFake {
		// A demo console must never be one that could be pointed at a cluster by accident.
		var clash []string
		for _, k := range []string{"CONSOLE_KUBE_API", "CONSOLE_CATALOG_FILE", "CONSOLE_POLICY_FILE", "CONSOLE_KUBE_TOKEN_FILE", "CONSOLE_KUBE_CA_FILE", "CONSOLE_A2A_URL", "CONSOLE_A2A_TOKEN_FILE", "CONSOLE_KB_URL", "CONSOLE_KB_TOKEN_FILE", "KUBERNETES_SERVICE_HOST"} {
			if getenv(k) != "" {
				clash = append(clash, k)
			}
		}
		if len(clash) > 0 {
			return c, fmt.Errorf("CONSOLE_DEV_FAKE is set together with real cluster settings (%s); the demo mode refuses to start so that fake data is never shown for a real cluster", strings.Join(clash, ", "))
		}
		c.Addr = or(c.Addr, "127.0.0.1:8080")
		c.Namespace = or(c.Namespace, "kagent")
		c.Context = or(c.Context, "demo · kagent")
		return c, nil
	}

	c.Addr = or(c.Addr, ":8080")
	if c.TokenFile == "" {
		return c, errors.New("CONSOLE_TOKEN_FILE is required")
	}
	if c.CatalogFile == "" || c.PolicyFile == "" {
		return c, errors.New("CONSOLE_CATALOG_FILE and CONSOLE_POLICY_FILE are required")
	}
	if c.KubeAPI == "" {
		h, p := getenv("KUBERNETES_SERVICE_HOST"), or(getenv("KUBERNETES_SERVICE_PORT"), "443")
		if h == "" {
			return c, errors.New("CONSOLE_KUBE_API is required outside a cluster (KUBERNETES_SERVICE_HOST is not set)")
		}
		if strings.Contains(h, ":") {
			h = "[" + h + "]"
		}
		c.KubeAPI = "https://" + h + ":" + p
		c.KubeCAFile = or(c.KubeCAFile, saDir+"/ca.crt")
	}
	switch {
	case strings.HasPrefix(c.KubeAPI, "https://"):
	case strings.HasPrefix(c.KubeAPI, "http://") && c.AllowInsecureKube:
	case strings.HasPrefix(c.KubeAPI, "http://"):
		return c, errors.New("CONSOLE_KUBE_API must be an https URL: the ServiceAccount token is sent with every request and must not cross the network in clear text. For a local development API server only, set CONSOLE_ALLOW_INSECURE_KUBE_API=1")
	default:
		return c, errors.New("CONSOLE_KUBE_API must be an https URL")
	}
	return c, nil
}

// urlEnv reads an optional http or https base URL (no user info, no query).
func urlEnv(getenv func(string) string, name string) (string, error) {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return "", nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("%s must be an http or https URL without credentials or query", name)
	}
	return v, nil
}

// minTrustedBits is the shortest prefix that a trusted proxy entry may have: /8 for IPv4 and /16 for IPv6.
func minTrustedBits(a netip.Addr) int {
	if a.Is4() {
		return 8
	}
	return 16
}

// parseTrustedProxies reads CONSOLE_TRUSTED_PROXIES: at most 64 entries, each a CIDR or a single address. A range shorter than /8 (IPv4) or /16 (IPv6) is refused
// (trusting a large part of the internet would let a client choose its address), and so is an IPv4-mapped IPv6 range (it matches nothing). A repeat is dropped.
func parseTrustedProxies(v string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	n := 0
	for _, e := range strings.Split(v, ",") {
		if e = strings.TrimSpace(e); e == "" {
			continue
		}
		if n++; n > 64 {
			return nil, errors.New("CONSOLE_TRUSTED_PROXIES has more than 64 entries")
		}
		p, err := netip.ParsePrefix(e)
		if err != nil {
			a, aerr := netip.ParseAddr(e)
			if aerr != nil || a.Zone() != "" {
				return nil, fmt.Errorf("CONSOLE_TRUSTED_PROXIES entry %q is not a CIDR (for example 10.244.0.0/16) or an address", e)
			}
			p = netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
		}
		if p.Addr().Is4In6() {
			return nil, fmt.Errorf("CONSOLE_TRUSTED_PROXIES entry %q is an IPv4-mapped IPv6 range, which matches nothing: write the IPv4 range (for example 10.0.0.0/24)", e)
		}
		if min := minTrustedBits(p.Addr()); p.Bits() < min {
			return nil, fmt.Errorf("CONSOLE_TRUSTED_PROXIES entry %q is too wide (at least /%d for %s): name the proxies, not a large part of the internet", e, min, map[bool]string{true: "IPv4", false: "IPv6"}[p.Addr().Is4()])
		}
		p = p.Masked()
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	return out, nil
}
