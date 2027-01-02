package fake

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/openagentix/openagentix/services/console/internal/backend"
	"github.com/openagentix/openagentix/services/console/internal/registry"
)

// Registry is the demo mode's registry: invented items, versions and approvals, with the paging and the namespace check of the real one. It plays
// no controller: the states are written down, as the status of a real object would be.
type Registry struct{}

const (
	demoPlatform = "openagentix"
	demoTeam     = "security-tools"
	hashV14      = "sha256:0f3c9a7d2b1e4c5a6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6"
	hashV13      = "sha256:1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f809"
	hashV15      = "sha256:2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f80912"
	hashP3       = "sha256:3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b"
	hashP2       = "sha256:4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c"
	hashChart    = "sha256:5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d"
)

func ip(n int) *int { return &n }

func (Registry) Info(context.Context) (registry.Info, error) {
	return registry.Info{Configured: true, Demo: true, PlatformNamespace: demoPlatform, Namespaces: []string{demoPlatform, demoTeam}, DefaultLimit: registry.DefaultLimit, MaxLimit: registry.MaxLimit}, nil
}

func (r Registry) check(ns string) error {
	info, _ := r.Info(context.Background())
	if e := registry.Served(info, ns); e != nil {
		return e
	}
	return nil
}

func okCond(t, reason string) registry.Condition {
	return registry.Condition{Type: t, Status: "True", Reason: reason, LastTransitionTime: "2027-01-02T09:00:00Z"}
}

func (Registry) items(k registry.Kind, ns string) []registry.Item {
	switch {
	case k == registry.Servers && ns == demoPlatform:
		return []registry.Item{{Kind: k, Namespace: ns, Name: "quickstart-tools", Description: "Tools of the quick start, seeded by the chart", OwnerTeam: "platform", Created: "2027-01-01T08:00:00Z", ChartManaged: true,
			Ready: "True", ReadyReason: "Ready", Conditions: []registry.Condition{okCond("Ready", "Ready")}, Versions: &registry.VersionCounts{Approved: 1}, UsedBy: registry.UsedBy{Profiles: ip(1), Agents: ip(1)}}}
	case k == registry.Servers:
		return []registry.Item{{Kind: k, Namespace: ns, Name: "vulndb", Description: "Looks up known vulnerabilities in open-source packages", OwnerTeam: "security-tools", Created: "2027-01-01T09:00:00Z",
			Ready: "True", ReadyReason: "Ready", Conditions: []registry.Condition{okCond("Ready", "Ready")}, Versions: &registry.VersionCounts{Approved: 1, Draft: 1, Retired: 1}, UsedBy: registry.UsedBy{Profiles: ip(2), Agents: ip(2)}}}
	case k == registry.Profiles && ns == demoPlatform:
		return []registry.Item{{Kind: k, Namespace: ns, Name: "quickstart", Description: "Quick start profile, seeded by the chart", OwnerTeam: "platform", Created: "2027-01-01T08:00:00Z", ChartManaged: true,
			Ready: "unknown", ReadyReason: "GatewayUnknown", Conditions: []registry.Condition{{Type: "Ready", Status: "Unknown", Reason: "GatewayUnknown", Message: "The chart serves this profile's gateway, so the controller cannot verify it."}},
			ServedVersion: "chart-1a2b3c4d", UsedBy: registry.UsedBy{Agents: ip(1)}}}
	}
	return []registry.Item{{Kind: k, Namespace: ns, Name: "lookup", Description: "Read-only vulnerability lookup", OwnerTeam: "security-tools", Created: "2027-01-01T10:00:00Z",
		Ready: "True", ReadyReason: "Ready", Conditions: []registry.Condition{okCond("Ready", "Ready")}, ServedVersion: "3", UsedBy: registry.UsedBy{Agents: ip(2)}}}
}

func page[T any](all []T, p registry.Page) ([]T, string) {
	start := 0
	if strings.HasPrefix(p.Continue, "o") {
		start, _ = strconv.Atoi(p.Continue[1:])
	}
	start = min(max(start, 0), len(all))
	end := min(start+p.Limit, len(all))
	next := ""
	if end < len(all) {
		next = "o" + strconv.Itoa(end)
	}
	return all[start:end], next
}

func (r Registry) Items(_ context.Context, k registry.Kind, ns string, p registry.Page) (registry.ItemList, error) {
	if err := r.check(ns); err != nil {
		return registry.ItemList{}, err
	}
	items, next := page(r.items(k, ns), p)
	return registry.ItemList{Configured: true, Kind: k, Namespace: ns, Items: items, Continue: next}, nil
}

func (r Registry) Item(_ context.Context, k registry.Kind, ns, name string) (registry.Item, error) {
	if err := r.check(ns); err != nil {
		return registry.Item{}, err
	}
	for _, it := range r.items(k, ns) {
		if it.Name == name {
			return it, nil
		}
	}
	return registry.Item{}, backend.Errf(http.StatusNotFound, "not_found", "There is no registry item of that name in this namespace.")
}

func (Registry) versions(k registry.Kind, ns, item string) []registry.VersionDetail {
	v := func(ver, state, hash, by, created string, n int, ap []registry.Approval) registry.VersionDetail {
		d := registry.VersionDetail{Version: registry.Version{Kind: k, Namespace: ns, Item: item, Version: ver, Hash: hash, State: state, PublishedBy: by, Created: created,
			Accepted: "True", AcceptedReason: "Accepted", ToolsCount: n, Approvals: len(ap)}, Conditions: []registry.Condition{okCond("Accepted", "Accepted")},
			Tools: []registry.Tool{}, Servers: []registry.ProfileServer{}, AgentTools: []string{}, History: ap}
		if state == "unknown" {
			d.Accepted, d.AcceptedReason, d.Conditions = "unknown", "", []registry.Condition{}
		}
		if k == registry.Servers {
			d.Reachable, d.Source, d.Origin, d.Transport = "unknown", "remote", "https://mcp.vulndb.example.invalid", "streamable-http"
			d.Tools = []registry.Tool{{Name: "query_vulnerability", Effect: "read"}, {Name: "list_advisories", Effect: "read"}}
		}
		return d
	}
	ap := func(name, state, who, kind, reason, at, mode string) registry.Approval {
		return registry.Approval{Name: name, State: state, Approver: who, ApproverKind: kind, Reason: reason, Created: at, Accepted: "True", AcceptedReason: "Accepted", EvaluatedMode: mode}
	}
	switch {
	case k == registry.Servers && ns == demoPlatform && item == "quickstart-tools":
		d := v("chart-1a2b3c4d", "Approved", hashChart, "platform:chart", "2027-01-01T08:00:00Z", 2, []registry.Approval{ap("chart-5e6f7081", "Approved", "platform", "platform", "Seeded by the chart", "2027-01-01T08:00:01Z", "self")})
		d.ChartManaged = true
		d.Tools = []registry.Tool{{Name: "echo", Effect: "unknown"}}
		return []registry.VersionDetail{d}
	case k == registry.Servers && item == "vulndb":
		return []registry.VersionDetail{
			v("1.3.0", "Retired", hashV13, "user:alice@example.invalid", "2027-01-01T09:10:00Z", 2, []registry.Approval{
				ap("vulndb-1-3-0-ok", "Approved", "user:alice@example.invalid", "user", "Endpoint owner and tool list reviewed", "2027-01-01T09:30:00Z", "self"),
				ap("vulndb-1-3-0-stop", "Retired", "user:bob@example.invalid", "user", "The endpoint moved; use 1.4.0", "2027-01-02T08:00:00Z", "self")}),
			v("1.4.0", "Approved", hashV14, "user:alice@example.invalid", "2027-01-02T08:30:00Z", 2, []registry.Approval{
				ap("vulndb-1-4-0-ok", "Approved", "user:bob@example.invalid", "user", "Reviewed the new tool list", "2027-01-02T09:00:00Z", "two-person")}),
			v("1.5.0", "Draft", hashV15, "user:alice@example.invalid", "2027-01-02T09:30:00Z", 2, []registry.Approval{}),
			v("1.6.0", "unknown", "", "user:alice@example.invalid", "2027-01-02T09:45:00Z", 2, []registry.Approval{}),
		}
	case k == registry.Profiles && ns == demoPlatform && item == "quickstart":
		d := v("chart-1a2b3c4d", "Approved", hashChart, "platform:chart", "2027-01-01T08:00:00Z", 1, []registry.Approval{ap("chart-5e6f7081", "Approved", "platform", "platform", "Seeded by the chart", "2027-01-01T08:00:01Z", "self")})
		d.ChartManaged = true
		d.Servers = []registry.ProfileServer{{Namespace: demoPlatform, Name: "quickstart-tools.chart-1a2b3c4d", Hash: hashChart, ToolsCount: 1}}
		d.AgentTools = []string{"tools_echo"}
		return []registry.VersionDetail{d}
	case k == registry.Profiles && item == "lookup":
		srv := func(ver, hash string) []registry.ProfileServer {
			return []registry.ProfileServer{{Namespace: ns, Name: "vulndb." + ver, Hash: hash, ToolsCount: 1}}
		}
		v2 := v("2", "Deprecated", hashP2, "user:alice@example.invalid", "2027-01-01T11:00:00Z", 1, []registry.Approval{
			ap("lookup-2-ok", "Approved", "user:alice@example.invalid", "user", "First release", "2027-01-01T11:10:00Z", "self"),
			ap("lookup-2-old", "Deprecated", "user:alice@example.invalid", "user", "Version 3 uses the new server", "2027-01-02T09:05:00Z", "self")})
		v2.Servers, v2.AgentTools = srv("1.3.0", hashV13), []string{"vulndb_query_vulnerability"}
		v3 := v("3", "Approved", hashP3, "user:alice@example.invalid", "2027-01-02T09:00:00Z", 1, []registry.Approval{
			ap("lookup-3-ok", "Approved", "user:bob@example.invalid", "user", "Server 1.4.0 is approved", "2027-01-02T09:10:00Z", "two-person")})
		v3.Servers, v3.AgentTools = srv("1.4.0", hashV14), []string{"vulndb_query_vulnerability"}
		return []registry.VersionDetail{v2, v3}
	}
	return nil
}

func (r Registry) Versions(_ context.Context, k registry.Kind, ns, item string, p registry.Page) (registry.VersionList, error) {
	if err := r.check(ns); err != nil {
		return registry.VersionList{}, err
	}
	all := []registry.Version{}
	for _, d := range r.versions(k, ns, item) {
		all = append(all, d.Version)
	}
	items, next := page(all, p)
	return registry.VersionList{Kind: k, Namespace: ns, Item: item, Items: items, Continue: next, Scanned: len(items)}, nil
}

func (r Registry) Version(_ context.Context, k registry.Kind, ns, item, version string) (registry.VersionDetail, error) {
	if err := r.check(ns); err != nil {
		return registry.VersionDetail{}, err
	}
	for _, d := range r.versions(k, ns, item) {
		if d.Version.Version == version {
			return d, nil
		}
	}
	return registry.VersionDetail{}, backend.Errf(http.StatusNotFound, "not_found", "There is no version of that name in this namespace.")
}

func (r Registry) Users(_ context.Context, k registry.Kind, ns, item, version string, p registry.Page) (registry.UserList, error) {
	if err := r.check(ns); err != nil {
		return registry.UserList{}, err
	}
	out := registry.UserList{Kind: "agents", Scope: "agents-namespace", Items: []registry.User{}, Note: "Agents whose spec names this profile version, or names no version while this one is served. What runs is the controller's decision: see each agent's RegistryCurrent."}
	all := []registry.User{}
	switch {
	case k == registry.Profiles && item == "lookup" && version == "3":
		all = []registry.User{
			{Kind: "agent", Namespace: "kagent", Name: "triage-bot", Version: "3", Via: "pinned", Current: "True", CurrentReason: "Current", CurrentMessage: "the version 3 is approved", Ready: "True"},
			{Kind: "agent", Namespace: "kagent", Name: "researcher", Via: "served", Current: "unknown", Ready: "True"},
		}
	case k == registry.Profiles && item == "lookup" && version == "2":
		all = []registry.User{{Kind: "agent", Namespace: "kagent", Name: "legacy-bot", Version: "2", Via: "pinned", Current: "False", CurrentReason: "Deprecated", CurrentMessage: "the version 2 is deprecated; move to a newer one", Ready: "True"}}
	case k == registry.Servers && item == "vulndb" && version == "1.4.0":
		out.Kind, out.Scope = "toolprofileversions", "namespace"
		out.Note = "Profile versions of this namespace that name this server version."
		all = []registry.User{{Kind: "toolprofileversion", Namespace: ns, Name: "lookup", Version: "3", Via: "pinned", State: "Approved"}}
	case k == registry.Servers && item == "vulndb" && version == "1.3.0":
		out.Kind, out.Scope = "toolprofileversions", "namespace"
		out.Note = "Profile versions of this namespace that name this server version."
		all = []registry.User{{Kind: "toolprofileversion", Namespace: ns, Name: "lookup", Version: "2", Via: "pinned", State: "Deprecated"}}
	}
	out.Items, out.Continue = page(all, p)
	out.Scanned = len(out.Items)
	return out, nil
}
