// Package registry is the read-only view of the governed registry for the console (ADR 0033, Amendment 13): the tool servers and tool
// profiles of the served namespaces, their versions, the approvals that the controller counted for a version, and the users of a version.
//
// The console shows what the controller decided. Nothing here judges a version: the state, the hash and the list of counted approvals are
// copied from the status that the controller wrote, and a missing status is the word "unknown". Every list is paged on the server and one
// request reads a bounded number of objects (see Kube). No answer carries a credential, a header, the name of a Secret or the opaque name of
// a gateway. Text that came from a cluster object (descriptions, reasons, messages, identities) is data: it is length-limited here and the
// JSON encoder escapes it; the web app renders it as text.
package registry

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/openagentix/openagentix/services/console/internal/backend"
)

// The paging contract of every list route (ADR 0033 section 7).
const (
	DefaultLimit = 50
	MaxLimit     = 500
	// ScanPage is the most objects one call to the API server reads when a route has to look through a namespace for the objects of one item. One
	// request makes at most MaxScanPages such calls.
	ScanPage     = 100
	MaxScanPages = 5
	maxContinue  = 2048
	maxText      = 1024
)

// Kind is a kind of registry item, as the routes name it.
type Kind string

const (
	Servers  Kind = "toolservers"
	Profiles Kind = "toolprofiles"
)

// ParseKind accepts the two route words.
func ParseKind(s string) (Kind, bool) {
	switch Kind(s) {
	case Servers, Profiles:
		return Kind(s), true
	}
	return "", false
}

// Page is a limit and the continue token of the API server, which the console passes on and never reads.
type Page struct {
	Limit    int
	Continue string
}

var continueRE = regexp.MustCompile(`^[A-Za-z0-9_=.+/-]*$`)

// ParsePage reads the two query values. limit: a whole number from 1 to 500, 50 when absent. More than 500 is refused, not cut, so a caller that
// asks for more learns the bound.
func ParsePage(limit, cont string) (Page, *backend.Error) {
	p := Page{Limit: DefaultLimit}
	if limit != "" {
		n, err := strconv.Atoi(limit)
		if err != nil || n < 1 || n > MaxLimit {
			return p, backend.Errf(http.StatusBadRequest, "invalid", "limit must be a whole number from 1 to %d.", MaxLimit)
		}
		p.Limit = n
	}
	if len(cont) > maxContinue || !continueRE.MatchString(cont) {
		return p, backend.Errf(http.StatusBadRequest, "invalid", "continue is not a token this API gave out.")
	}
	p.Continue = cont
	return p, nil
}

var (
	nsRE      = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	itemRE    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,38}[a-z0-9])?$`)
	versionRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,38}[a-z0-9])?$`)
	objNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
)

// ValidNamespace, ValidItem and ValidVersion are the name rules of ADR 0033 section 2. A value that fails them is never put into a request path.
func ValidNamespace(s string) bool { return nsRE.MatchString(s) }
func ValidItem(s string) bool      { return itemRE.MatchString(s) }
func ValidVersion(s string) bool   { return versionRE.MatchString(s) }

// Info is GET /api/v1/registry: whether the registry is on and which namespaces the console serves.
type Info struct {
	Configured        bool     `json:"configured"`
	Demo              bool     `json:"demo"`
	PlatformNamespace string   `json:"platformNamespace"`
	Namespaces        []string `json:"namespaces"`
	DefaultLimit      int      `json:"defaultLimit"`
	MaxLimit          int      `json:"maxLimit"`
}

// Condition is a condition of the status, copied with its text cut.
type Condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	LastTransitionTime string `json:"lastTransitionTime"`
}

// VersionCounts are the counts by state of a tool server (status.versions).
type VersionCounts struct {
	Approved   int `json:"approved"`
	Draft      int `json:"draft"`
	Deprecated int `json:"deprecated"`
	Lapsed     int `json:"lapsed"`
	Retired    int `json:"retired"`
}

// UsedBy are the counts of status.usedBy. A count that the controller did not write is null, which the page shows as unknown.
type UsedBy struct {
	Profiles *int `json:"profiles"`
	Agents   *int `json:"agents"`
}

// Item is a tool server or a tool profile. It carries counts only, never a list of versions or users.
type Item struct {
	Kind        Kind   `json:"kind"`
	Namespace   string `json:"namespace"`
	Name        string `json:"name"`
	Description string `json:"description"`
	OwnerTeam   string `json:"ownerTeam"`
	Created     string `json:"created"`
	// ChartManaged is true for an item that the chart seeded: label managed-by Helm in the platform namespace (ADR 0033 section 6). It is read-only by design.
	ChartManaged bool `json:"chartManaged"`
	// Ready is the status of the Ready condition: True, False or unknown.
	Ready         string         `json:"ready"`
	ReadyReason   string         `json:"readyReason"`
	Conditions    []Condition    `json:"conditions"`
	Versions      *VersionCounts `json:"versions"`
	ServedVersion string         `json:"servedVersion"`
	UsedBy        UsedBy         `json:"usedBy"`
}

// ItemList is GET /api/v1/registry/{kind}.
type ItemList struct {
	Configured bool   `json:"configured"`
	Kind       Kind   `json:"kind"`
	Namespace  string `json:"namespace"`
	Items      []Item `json:"items"`
	// Continue is the API server's token for the next page; empty on the last page.
	Continue string `json:"continue"`
}

// Version is one version of an item, as the controller's status reports it.
type Version struct {
	Kind        Kind   `json:"kind"`
	Namespace   string `json:"namespace"`
	Item        string `json:"item"`
	Version     string `json:"version"`
	Hash        string `json:"hash"`  // empty: unknown
	State       string `json:"state"` // Draft, Approved, Deprecated, Lapsed, Retired or unknown
	PublishedBy string `json:"publishedBy"`
	Created     string `json:"created"`
	// Accepted is the status of the Accepted condition: True, False or unknown.
	Accepted       string `json:"accepted"`
	AcceptedReason string `json:"acceptedReason"`
	// Reachable is the tool gateway's report for a server version: true, false or unknown. Empty for a profile version.
	Reachable string `json:"reachable"`
	// Source is remote or image for a server version, Origin and Transport belong to a remote one. The origin has no path and no query.
	Source       string `json:"source"`
	Origin       string `json:"origin"`
	Transport    string `json:"transport"`
	ToolsCount   int    `json:"toolsCount"`
	Approvals    int    `json:"approvals"` // how many approvals the controller lists as applying
	ChartManaged bool   `json:"chartManaged"`
}

// VersionList is GET .../versions.
type VersionList struct {
	Kind      Kind      `json:"kind"`
	Namespace string    `json:"namespace"`
	Item      string    `json:"item"`
	Items     []Version `json:"items"`
	Continue  string    `json:"continue"`
	// Scanned is how many version objects of the namespace this request looked through. There is no selector for the versions of one item.
	Scanned int `json:"scanned"`
}

// Tool is a tool name a server version offers and its effect hint.
type Tool struct {
	Name   string `json:"name"`
	Effect string `json:"effect"`
}

// ProfileServer is a server version that a profile version names, with how many of its tools are used. Its content is not copied.
type ProfileServer struct {
	Namespace  string `json:"namespace"`
	Name       string `json:"name"`
	Hash       string `json:"hash"`
	ToolsCount int    `json:"toolsCount"`
}

// Approval is one RegistryApproval as the object carries it.
type Approval struct {
	Name string `json:"name"`
	// State is Approved, Deprecated or Retired.
	State string `json:"state"`
	// Approver is the identity the object carries ("platform" for a platform approval). Nothing is added.
	Approver       string `json:"approver"`
	ApproverKind   string `json:"approverKind"` // user or platform
	Reason         string `json:"reason"`
	Created        string `json:"created"`
	Accepted       string `json:"accepted"` // True, False or unknown, from the approval's own status
	AcceptedReason string `json:"acceptedReason"`
	EvaluatedMode  string `json:"evaluatedMode"`
	ApprovedVia    string `json:"approvedVia"`
}

// VersionDetail is GET .../versions/{version}: the version, the approvals the controller lists for it (oldest first) and what it holds.
type VersionDetail struct {
	Version
	Conditions []Condition `json:"conditions"`
	// Tools is for a server version (the names it is expected to offer). Servers and AgentTools are for a profile version.
	Tools      []Tool          `json:"tools"`
	Servers    []ProfileServer `json:"servers"`
	AgentTools []string        `json:"agentTools"`
	CodeMode   bool            `json:"codeMode"`
	Image      string          `json:"image"`
	History    []Approval      `json:"history"`
	// Omitted counts the names in status.approvals that are not shown: an object that is gone, one that names another version, and an Approved one
	// whose hash is not this version's hash.
	Omitted int `json:"omitted"`
}

// User is one user of a version: an agent of a profile version, or a profile version that names a server version.
type User struct {
	Kind      string `json:"kind"` // agent or toolprofileversion
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Version is the version the user pins: the version of the agent's reference, or the version of the profile version.
	Version string `json:"version"`
	// Via is pinned (the user names this version) or served (the agent names no version and the profile's served version is this one).
	Via string `json:"via"`
	// Current is the status of the agent's RegistryCurrent condition: True, False or unknown. Ready likewise. Both empty for a profile version.
	Current        string `json:"current"`
	CurrentReason  string `json:"currentReason"`
	CurrentMessage string `json:"currentMessage"`
	Ready          string `json:"ready"`
	State          string `json:"state"` // for a profile version: its state
}

// UserList is GET .../versions/{version}/users.
type UserList struct {
	Kind     string `json:"kind"` // agents or toolprofileversions
	Scope    string `json:"scope"`
	Scanned  int    `json:"scanned"`
	Items    []User `json:"items"`
	Continue string `json:"continue"`
	// Note says what the list is and is not, in one sentence.
	Note string `json:"note"`
}

// Source is what the server needs. A nil Source means the registry is not configured.
type Source interface {
	Info(ctx context.Context) (Info, error)
	Items(ctx context.Context, k Kind, ns string, p Page) (ItemList, error)
	Item(ctx context.Context, k Kind, ns, name string) (Item, error)
	Versions(ctx context.Context, k Kind, ns, item string, p Page) (VersionList, error)
	Version(ctx context.Context, k Kind, ns, item, version string) (VersionDetail, error)
	Users(ctx context.Context, k Kind, ns, item, version string, p Page) (UserList, error)
}

// Served is the check every route makes before it reads the cluster.
func Served(info Info, ns string) *backend.Error {
	if !ValidNamespace(ns) {
		return backend.Errf(http.StatusBadRequest, "invalid", "A namespace is lower case letters, digits and dashes.")
	}
	for _, s := range info.Namespaces {
		if s == ns {
			return nil
		}
	}
	return backend.Errf(http.StatusForbidden, "namespace_not_served", "The registry does not serve this namespace. Served: %s.", strings.Join(info.Namespaces, ", "))
}

// Clip cuts a text to n runes on a rune boundary.
func Clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return strings.ToValidUTF8(s, "\uFFFD")
	}
	r := []rune(strings.ToValidUTF8(s, "\uFFFD"))
	return string(r[:n]) + "..."
}

func unexpected(what string, status int) *backend.Error {
	e := backend.Errf(http.StatusBadGateway, "cluster_error", "Could not read %s: the Kubernetes API answered %d. Check that the console's Role allows this read.", what, status)
	e.Detail = fmt.Sprintf("upstream status %d", status)
	return e
}
