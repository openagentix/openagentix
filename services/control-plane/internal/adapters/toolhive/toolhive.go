// Package toolhive is the Tools adapter. In this version it is catalog-backed: the chart renders the profiles and the
// names of the tool servers ToolHive serves into the adapter's own section of the catalog (tools.toolhive), and this
// adapter only looks them up. It writes nothing. Facts that are ToolHive's (the code-mode tool, the wording about what a
// profile's virtual MCP server offers) live here and not in the policy.
package toolhive

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openagentix/openagentix/services/control-plane/internal/catalog"
	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/plan"
)

// virtualServers is read only (get): ToolHive writes its status, this adapter never writes it.
var virtualServers = kube.Resource{Group: "toolhive.stacklok.dev", Version: "v1beta1", Plural: "virtualmcpservers", Kind: "VirtualMCPServer", Namespaced: true}

// stateCacheTTL is how long a read of a tool server object, a failed read too, is reused. Thousands of definitions on one profile
// read its server object about once per window (ADR 0007, Amendment 5).
const stateCacheTTL = 10 * time.Second

// maxCachedServers bounds the cache (one entry per profile in practice).
const maxCachedServers = 256

// Getter reads one object.
type Getter interface {
	Get(ctx context.Context, r kube.Resource, ns, name string) (kube.Object, error)
}

type Adapter struct {
	s       *catalog.ToolhiveSettings
	toolsNS string
	get     Getter
	now     func() time.Time
	hash    func(parts ...string) string // the hash of the names of a gateway and its entries (hex16); a test may force it

	mu       sync.Mutex
	cache    map[string]cachedServer
	inflight map[string]*flight
}

type cachedServer struct {
	at  time.Time
	st  serverStatus
	err error
}

// flight is one read in progress; those who ask for the same object meanwhile wait for it.
type flight struct {
	done chan struct{}
	st   serverStatus
	err  error
}

// New returns the adapter over a loaded catalog. It cannot read the cluster: ToolServerState has no source.
func New(c *catalog.Catalog) *Adapter { return NewWithReader(c, nil) }

// NewWithReader returns the adapter with a reader of the cluster, so that it can say whether a profile's tool server is ready.
func NewWithReader(c *catalog.Catalog, get Getter) *Adapter {
	a := &Adapter{s: &catalog.ToolhiveSettings{}, toolsNS: c.Namespaces.Tools, get: get, now: time.Now, cache: map[string]cachedServer{}, inflight: map[string]*flight{}}
	if c.Tools.Toolhive != nil {
		a.s = c.Tools.Toolhive
	}
	return a
}

// Profile resolves a profile to the tool server that serves it (the opaque Backend) and the tool names it offers (a copy).
func (a *Adapter) Profile(name string) (catalog.ToolProfile, bool) {
	p, ok := a.s.Profile(name)
	if !ok {
		return catalog.ToolProfile{}, false
	}
	out := catalog.ToolProfile{Name: p.Name, Backend: p.ToolServer, Tools: slices.Clone(p.Tools)}
	if w := p.Workload; w != nil {
		out.Workload = &catalog.WorkloadAccess{URL: w.URL, Audience: w.Audience, Namespace: w.Namespace, PodSelector: maps.Clone(w.PodSelector), Port: w.Port}
	}
	return out, true
}

func (a *Adapter) Profiles() []string {
	var n []string
	for _, p := range a.s.Profiles {
		n = append(n, p.Name)
	}
	return n
}

// Missing says why the profile does not offer the tool: either the tool is not one of the profile's, or it is the
// code-mode tool and the profile has code mode off.
func (a *Adapter) Missing(p catalog.ToolProfile, tool string) string {
	if tool == a.s.CodeModeTool {
		return fmt.Sprintf("the definition lists tool %q but profile %q has codeMode off (set codeMode: true on the profile)", tool, p.Name)
	}
	return fmt.Sprintf("the definition lists tool %q which is not in profile %q (the profile offers: %s)", tool, p.Name, strings.Join(p.Tools, ", "))
}

// Fixed messages: nothing the upstream wrote (a reason or a message) is copied into the state.
const (
	msgNoObject    = "the tool server of the profile was not found"
	msgNoReady     = "the tool server of the profile reports no Ready condition"
	msgBadReady    = "the Ready condition of the tool server of the profile is not True or False"
	msgNoBackends  = "the tool server of the profile reports no list of backends"
	msgNotReady    = "the tool server of the profile is not ready"
	msgStale       = "the status of the tool server of the profile is older than its spec, or has no generation"
	ReadyMessage   = "the profile's tool server and its backends report ready (tool names are not checked)"
	maxMissingName = 64
	maxMissing     = 5
)

// serverStatus is what the decision needs from a tool server object, and all that is kept: the object itself can hold inline credentials in its
// spec and URLs in its status, and none of that is stored.
type serverStatus struct {
	found        bool
	generation   float64 // metadata.generation
	hasGen       bool
	observed     float64 // status.observedGeneration
	hasObserved  bool
	ready        string // status of the condition Ready: "", "True", "False" or anything else the object says
	hasBackends  bool   // status.discoveredBackends is a list
	backendReady map[string]bool
}

// summarize keeps the needed fields of a tool server object.
func summarize(o kube.Object) serverStatus {
	if o == nil {
		return serverStatus{}
	}
	r := serverStatus{found: true, backendReady: map[string]bool{}}
	if m, ok := o["metadata"].(map[string]any); ok {
		r.generation, r.hasGen = m["generation"].(float64)
	}
	st, _ := o["status"].(map[string]any)
	r.observed, r.hasObserved = st["observedGeneration"].(float64)
	conds, _ := st["conditions"].([]any)
	for _, c := range conds {
		if m, ok := c.(map[string]any); ok && m["type"] == "Ready" {
			r.ready, _ = m["status"].(string)
			if r.ready == "" {
				r.ready = "?" // a Ready condition whose status cannot be read
			}
		}
	}
	if list, ok := st["discoveredBackends"].([]any); ok {
		r.hasBackends = true
		for _, b := range list {
			if m, ok := b.(map[string]any); ok && m["status"] == "ready" {
				if n, _ := m["name"].(string); n != "" {
					r.backendReady[n] = true
				}
			}
		}
	}
	return r
}

// ToolServerState says whether the profile's own tool server (the VirtualMCPServer named by the catalog) is ready and every backend
// the profile draws its tools from is ready (issue 389). It reads status.conditions[type=Ready] and status.discoveredBackends[].name and
// .status, as the CRD of ToolHive 0.67.1 describes them, and trusts them only when status.observedGeneration has caught up with
// metadata.generation. It does not list tool names: the profile's filter is the chart's, and a ready backend is what the filter needs. The
// bool is false when this adapter has no source for the backend (no reader, an older catalog, an unknown name): the core then asks the
// runtime. A failed read is an error and is remembered for the window like a read (a canceled one is not). Anything this code cannot
// interpret is Unknown, never a guess.
func (a *Adapter) ToolServerState(ctx context.Context, backend string) (plan.ToolState, bool, error) {
	if a.get == nil || a.toolsNS == "" {
		return plan.ToolState{}, false, nil
	}
	var prof *catalog.ToolhiveProfile
	for i := range a.s.Profiles {
		if a.s.Profiles[i].ToolServer == backend {
			prof = &a.s.Profiles[i]
		}
	}
	if prof == nil || prof.VirtualServer == "" || len(prof.Backends) == 0 {
		return plan.ToolState{}, false, nil
	}
	unknown := func(reason, msg string) (plan.ToolState, bool, error) {
		return plan.ToolState{Status: "Unknown", Reason: reason, Message: msg}, true, nil
	}
	st, err := a.server(ctx, a.toolsNS, prof.VirtualServer)
	if err != nil {
		return plan.ToolState{}, true, err
	}
	if !st.found {
		return unknown("ToolsUnknown", msgNoObject)
	}
	// a status that belongs to an older spec, or that carries no generation, says nothing about the spec the chart renders now
	if !st.hasGen || !st.hasObserved || st.observed < st.generation {
		return unknown("ToolServerStatusStale", msgStale)
	}
	switch st.ready {
	case "":
		return unknown("ToolsUnknown", msgNoReady)
	case "False":
		return plan.ToolState{Status: "False", Reason: "ToolServerNotReady", Message: msgNotReady}, true, nil
	case "True":
	default:
		return unknown("ToolsUnknown", msgBadReady)
	}
	if !st.hasBackends {
		return unknown("ToolsUnknown", msgNoBackends) // an absent field is not an empty list
	}
	var down []string
	for _, b := range prof.Backends {
		if !st.backendReady[b] {
			down = append(down, b) // our own catalog's names
		}
	}
	if len(down) > 0 {
		slices.Sort(down)
		var names []string
		for _, d := range down[:min(len(down), maxMissing)] {
			names = append(names, d[:min(len(d), maxMissingName)])
		}
		msg := "backends not ready: " + strings.Join(names, ", ")
		if len(down) > maxMissing {
			msg += fmt.Sprintf(" and %d more", len(down)-maxMissing)
		}
		return plan.ToolState{Status: "False", Reason: "ToolsMissing", Message: msg}, true, nil
	}
	return plan.ToolState{Status: "True", Reason: "ToolsAvailable", Message: ReadyMessage}, true, nil
}

// server reads one VirtualMCPServer and keeps its summary. A result, an error too, is reused for stateCacheTTL, and concurrent misses
// for one object share one read; a read that ended because a caller's context ended is not kept, as it says nothing about the object.
// The cache holds at most maxCachedServers entries.
func (a *Adapter) server(ctx context.Context, ns, name string) (serverStatus, error) {
	key := ns + "/" + name
	a.mu.Lock()
	if c, ok := a.cache[key]; ok && a.now().Sub(c.at) < stateCacheTTL {
		a.mu.Unlock()
		return c.st, c.err
	}
	if f, ok := a.inflight[key]; ok {
		a.mu.Unlock()
		select {
		case <-f.done:
			return f.st, f.err
		case <-ctx.Done():
			return serverStatus{}, ctx.Err()
		}
	}
	f := &flight{done: make(chan struct{})}
	a.inflight[key] = f
	a.mu.Unlock()

	o, err := a.get.Get(ctx, virtualServers, ns, name)
	if kube.IsNotFound(err) {
		o, err = nil, nil
	}
	f.st, f.err = summarize(o), err

	a.mu.Lock()
	delete(a.inflight, key)
	if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		if len(a.cache) >= maxCachedServers {
			for k, c := range a.cache { // drop the expired entries
				if a.now().Sub(c.at) >= stateCacheTTL {
					delete(a.cache, k)
				}
			}
			for k := range a.cache { // still full: drop one
				if len(a.cache) < maxCachedServers {
					break
				}
				delete(a.cache, k)
			}
		}
		a.cache[key] = cachedServer{at: a.now(), st: f.st, err: err}
	}
	a.mu.Unlock()
	close(f.done)
	return f.st, f.err
}
