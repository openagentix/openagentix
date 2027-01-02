package registry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"sync"

	"github.com/openagentix/openagentix/services/console/internal/backend"
	"github.com/openagentix/openagentix/services/console/internal/kube"
	"github.com/openagentix/openagentix/services/console/internal/platform"
)

const apiBase = "/apis/openagentix.io/v1alpha1/namespaces/"

// Kube reads the registry objects with the console's own Kubernetes client (get and list only, in the served namespaces, and the definitions of
// the agents namespace). The served namespaces come from the platform policy file that the controller reads, so no second list exists.
//
// What one request reads, in objects of the API server:
//   - an item list: one list call of at most `limit` items (at most 500);
//   - an item: one get;
//   - the versions of an item: no selector exists for the versions of one item, so it looks through the namespace's version objects in pages of
//     at most 100, at most 5 pages (500 objects), and stops early once a further page could not fit in the limit;
//   - a version: one get and one get for each approval name in status.approvals (at most 64, 8 at a time). No list of approvals;
//   - the users of a profile version: one get of the profile, then the same bounded walk over the definitions of the agents namespace;
//   - the users of a server version: the same bounded walk over the profile versions of the namespace.
//
// Nothing reads all objects of a cluster, and nothing is cached: there is no memory per object.
type Kube struct {
	C               *kube.Client
	Platform        platform.Source
	AgentsNamespace string
}

func (k *Kube) served() (*platform.RegistryServed, error) {
	b, err := k.Platform.Get()
	if err != nil {
		return nil, err
	}
	return b.Registry, nil
}

func (k *Kube) Info(context.Context) (Info, error) {
	s, err := k.served()
	if err != nil {
		return Info{}, err
	}
	return infoOf(s, false), nil
}

func infoOf(s *platform.RegistryServed, demo bool) Info {
	i := Info{Demo: demo, Namespaces: []string{}, DefaultLimit: DefaultLimit, MaxLimit: MaxLimit}
	if s == nil {
		return i
	}
	i.Configured, i.PlatformNamespace = true, s.PlatformNamespace
	seen := map[string]bool{}
	for _, n := range append([]string{s.PlatformNamespace}, s.Namespaces...) {
		if n != "" && !seen[n] && ValidNamespace(n) {
			seen[n] = true
			i.Namespaces = append(i.Namespaces, n)
		}
	}
	sort.Strings(i.Namespaces)
	return i
}

// check returns the served info, or the error that ends the request before any cluster read.
func (k *Kube) check(ns string, listing bool) (Info, error) {
	s, err := k.served()
	if err != nil {
		return Info{}, err
	}
	info := infoOf(s, false)
	if !info.Configured {
		if listing {
			return info, nil
		}
		return info, backend.Errf(http.StatusNotFound, "registry_off", "The registry is not turned on. Set controlPlane.registry.enabled in chart values.")
	}
	if e := Served(info, ns); e != nil {
		return info, e
	}
	return info, nil
}

func plural(k Kind, version bool) string {
	switch {
	case k == Servers && version:
		return "toolserverversions"
	case k == Servers:
		return "toolservers"
	case version:
		return "toolprofileversions"
	}
	return "toolprofiles"
}

func listPath(ns, pl string) string { return apiBase + url.PathEscape(ns) + "/" + pl }

// get reads one object by name and decodes it into v. A missing object is a 404 of this API.
func (k *Kube) get(ctx context.Context, ns, pl, name, what string, v any) error {
	r, err := k.C.Do(ctx, http.MethodGet, listPath(ns, pl)+"/"+url.PathEscape(name), nil, "", nil)
	if err != nil {
		return err
	}
	switch r.Status {
	case http.StatusOK:
	case http.StatusNotFound:
		return backend.Errf(http.StatusNotFound, "not_found", "There is no %s of that name in this namespace.", what)
	default:
		return unexpected(what, r.Status)
	}
	if err := json.Unmarshal(r.Body, v); err != nil {
		return backend.Errf(http.StatusBadGateway, "cluster_error", "Could not read the %s: the Kubernetes API sent an answer the console cannot read.", what)
	}
	return nil
}

type listMeta struct {
	Continue string `json:"continue"`
}

// listPage reads one page of a list.
func (k *Kube) listPage(ctx context.Context, path string, limit int, cont, what string) ([]json.RawMessage, string, error) {
	q := url.Values{"limit": {strconv.Itoa(limit)}}
	if cont != "" {
		q.Set("continue", cont)
	}
	r, err := k.C.Do(ctx, http.MethodGet, path, q, "", nil)
	if err != nil {
		return nil, "", err
	}
	switch r.Status {
	case http.StatusOK:
	case http.StatusGone:
		return nil, "", backend.Errf(http.StatusGone, "continue_expired", "This page of the list has expired. Start the list again.")
	case http.StatusNotFound:
		return nil, "", backend.Errf(http.StatusNotFound, "kinds_missing", "The registry kinds are not installed in the cluster. Check controlPlane.registry.enabled and that install.sh ran after it.")
	default:
		return nil, "", unexpected(what, r.Status)
	}
	var l struct {
		Items    []json.RawMessage `json:"items"`
		Metadata listMeta          `json:"metadata"`
	}
	if err := json.Unmarshal(r.Body, &l); err != nil {
		return nil, "", backend.Errf(http.StatusBadGateway, "cluster_error", "Could not read %s: the Kubernetes API sent an answer the console cannot read.", what)
	}
	return l.Items, l.Metadata.Continue, nil
}

// walk looks through a list page by page for the objects that match. Each page is at most ScanPage objects, at most MaxScanPages pages are read,
// and it stops when a further page could not fit in the limit (so an answer never has more than `limit` items and never cuts a page in two).
// take decodes one object, and reports whether it is one of the wanted and was added; have says how many were added.
func (k *Kube) walk(ctx context.Context, path string, p Page, what string, take func(raw json.RawMessage), have func() int) (scanned int, next string, err error) {
	size := min(p.Limit, ScanPage)
	cont := p.Continue
	for pages := 0; pages < MaxScanPages; pages++ {
		items, nx, err := k.listPage(ctx, path, size, cont, what)
		if err != nil {
			return scanned, "", err
		}
		scanned += len(items)
		for _, it := range items {
			take(it)
		}
		cont = nx
		if cont == "" || have()+size > p.Limit {
			break
		}
	}
	return scanned, cont, nil
}

// --- the objects ---

type meta struct {
	Name              string            `json:"name"`
	Namespace         string            `json:"namespace"`
	CreationTimestamp string            `json:"creationTimestamp"`
	Labels            map[string]string `json:"labels"`
}

type cond struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	LastTransitionTime string `json:"lastTransitionTime"`
}

type conds []cond

func (cs conds) find(t string) *cond {
	for i := range cs {
		if cs[i].Type == t {
			return &cs[i]
		}
	}
	return nil
}

// statusWord is True or False as the condition says, and unknown for a missing condition and for Unknown.
func (cs conds) statusWord(t string) (string, string) {
	c := cs.find(t)
	if c == nil {
		return "unknown", ""
	}
	switch c.Status {
	case "True", "False":
		return c.Status, Clip(c.Reason, 64)
	}
	return "unknown", Clip(c.Reason, 64)
}

func (cs conds) out() []Condition {
	o := make([]Condition, 0, len(cs))
	for _, c := range cs {
		o = append(o, Condition{Type: Clip(c.Type, 32), Status: Clip(c.Status, 16), Reason: Clip(c.Reason, 64), Message: Clip(c.Message, maxText), LastTransitionTime: Clip(c.LastTransitionTime, 40)})
	}
	return o
}

func intp(v *int32) *int {
	if v == nil {
		return nil
	}
	n := int(*v)
	return &n
}

type itemObj struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		Description string `json:"description"`
		Owner       struct {
			Team string `json:"team"`
		} `json:"owner"`
	} `json:"spec"`
	Status struct {
		Conditions    conds  `json:"conditions"`
		ServedVersion string `json:"servedVersion"`
		Versions      *struct {
			Approved   int `json:"approved"`
			Draft      int `json:"draft"`
			Deprecated int `json:"deprecated"`
			Lapsed     int `json:"lapsed"`
			Retired    int `json:"retired"`
		} `json:"versions"`
		UsedBy *struct {
			Profiles *int32 `json:"profiles"`
			Agents   *int32 `json:"agents"`
		} `json:"usedBy"`
	} `json:"status"`
}

func (k *Kube) itemOf(kind Kind, ns string, o itemObj, platformNS string) Item {
	it := Item{Kind: kind, Namespace: ns, Name: Clip(o.Metadata.Name, 63), Description: Clip(o.Spec.Description, maxText), OwnerTeam: Clip(o.Spec.Owner.Team, 63),
		Created: Clip(o.Metadata.CreationTimestamp, 40), ChartManaged: ns == platformNS && o.Metadata.Labels["app.kubernetes.io/managed-by"] == "Helm",
		Conditions: o.Status.Conditions.out(), ServedVersion: Clip(o.Status.ServedVersion, 40)}
	it.Ready, it.ReadyReason = o.Status.Conditions.statusWord("Ready")
	if c := o.Status.Versions; c != nil && kind == Servers {
		it.Versions = &VersionCounts{Approved: c.Approved, Draft: c.Draft, Deprecated: c.Deprecated, Lapsed: c.Lapsed, Retired: c.Retired}
	}
	if u := o.Status.UsedBy; u != nil {
		it.UsedBy = UsedBy{Profiles: intp(u.Profiles), Agents: intp(u.Agents)}
	}
	return it
}

func (k *Kube) Items(ctx context.Context, kind Kind, ns string, p Page) (ItemList, error) {
	info, err := k.check(ns, true)
	if err != nil {
		return ItemList{}, err
	}
	out := ItemList{Configured: info.Configured, Kind: kind, Namespace: ns, Items: []Item{}}
	if !info.Configured {
		return out, nil
	}
	raw, next, err := k.listPage(ctx, listPath(ns, plural(kind, false)), p.Limit, p.Continue, "the registry items")
	if err != nil {
		return out, err
	}
	for _, r := range raw {
		var o itemObj
		if json.Unmarshal(r, &o) == nil && o.Metadata.Name != "" {
			out.Items = append(out.Items, k.itemOf(kind, ns, o, info.PlatformNamespace))
		}
	}
	out.Continue = next
	return out, nil
}

func (k *Kube) Item(ctx context.Context, kind Kind, ns, name string) (Item, error) {
	info, err := k.check(ns, false)
	if err != nil {
		return Item{}, err
	}
	if !ValidItem(name) {
		return Item{}, backend.Errf(http.StatusBadRequest, "invalid", "An item name is a DNS label of at most 40 characters.")
	}
	var o itemObj
	if err := k.get(ctx, ns, plural(kind, false), name, "registry item", &o); err != nil {
		return Item{}, err
	}
	return k.itemOf(kind, ns, o, info.PlatformNamespace), nil
}

type versionObj struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		ToolServer  string `json:"toolServer"`
		ToolProfile string `json:"toolProfile"`
		Version     string `json:"version"`
		PublishedBy string `json:"publishedBy"`
		CodeMode    bool   `json:"codeMode"`
		// Source is read without its credential: the struct has no field for it, so it can never be copied.
		Source struct {
			Remote *struct {
				URL       string `json:"url"`
				Transport string `json:"transport"`
			} `json:"remote"`
			Image *struct {
				Reference string `json:"reference"`
			} `json:"image"`
		} `json:"source"`
		Tools   []Tool `json:"tools"`
		Servers []struct {
			ToolServerVersion struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
				Hash      string `json:"hash"`
			} `json:"toolServerVersion"`
			Tools []string `json:"tools"`
		} `json:"servers"`
	} `json:"spec"`
	Status struct {
		Conditions conds    `json:"conditions"`
		Hash       string   `json:"hash"`
		State      string   `json:"state"`
		Approvals  []string `json:"approvals"`
		Reachable  string   `json:"reachable"`
		Tools      []string `json:"tools"`
	} `json:"status"`
}

func (o versionObj) item(kind Kind) string {
	if kind == Servers {
		return o.Spec.ToolServer
	}
	return o.Spec.ToolProfile
}

var states = map[string]bool{"Draft": true, "Approved": true, "Deprecated": true, "Lapsed": true, "Retired": true}

func hashOf(s string) string {
	if len(s) == 71 && s[:7] == "sha256:" {
		return s
	}
	return ""
}

// originOf is the scheme, host and port of a URL. The path, the query and any user part are dropped: they are not part of what a reviewer decides on, and they are where a token would be.
func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	return Clip(u.Scheme+"://"+u.Host, 300)
}

func (k *Kube) versionOf(kind Kind, ns string, o versionObj, platformNS string) Version {
	v := Version{Kind: kind, Namespace: ns, Item: Clip(o.item(kind), 40), Version: Clip(o.Spec.Version, 40), Hash: hashOf(o.Status.Hash), State: "unknown",
		PublishedBy: Clip(o.Spec.PublishedBy, 253), Created: Clip(o.Metadata.CreationTimestamp, 40), Approvals: len(o.Status.Approvals),
		ChartManaged: ns == platformNS && o.Metadata.Labels["app.kubernetes.io/managed-by"] == "Helm"}
	if states[o.Status.State] {
		v.State = o.Status.State
	}
	v.Accepted, v.AcceptedReason = o.Status.Conditions.statusWord("Accepted")
	if kind == Servers {
		v.Reachable = "unknown"
		if o.Status.Reachable == "true" || o.Status.Reachable == "false" {
			v.Reachable = o.Status.Reachable
		}
		v.ToolsCount = len(o.Spec.Tools)
		switch {
		case o.Spec.Source.Remote != nil:
			v.Source, v.Origin, v.Transport = "remote", originOf(o.Spec.Source.Remote.URL), Clip(o.Spec.Source.Remote.Transport, 32)
		case o.Spec.Source.Image != nil:
			v.Source = "image"
		}
	} else {
		v.ToolsCount = len(o.Status.Tools)
	}
	return v
}

func (k *Kube) Versions(ctx context.Context, kind Kind, ns, item string, p Page) (VersionList, error) {
	info, err := k.check(ns, false)
	if err != nil {
		return VersionList{}, err
	}
	if !ValidItem(item) {
		return VersionList{}, backend.Errf(http.StatusBadRequest, "invalid", "An item name is a DNS label of at most 40 characters.")
	}
	out := VersionList{Kind: kind, Namespace: ns, Item: item, Items: []Version{}}
	scanned, next, err := k.walk(ctx, listPath(ns, plural(kind, true)), p, "the versions", func(raw json.RawMessage) {
		var o versionObj
		if json.Unmarshal(raw, &o) == nil && o.item(kind) == item && o.Spec.Version != "" {
			out.Items = append(out.Items, k.versionOf(kind, ns, o, info.PlatformNamespace))
		}
	}, func() int { return len(out.Items) })
	if err != nil {
		return out, err
	}
	out.Scanned, out.Continue = scanned, next
	return out, nil
}

type approvalObj struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		Subject struct {
			Kind string `json:"kind"`
			Name string `json:"name"`
			Hash string `json:"hash"`
		} `json:"subject"`
		State    string `json:"state"`
		Approver struct {
			User     string    `json:"user"`
			Platform *struct{} `json:"platform"`
		} `json:"approver"`
		Reason string `json:"reason"`
	} `json:"spec"`
	Status struct {
		EvaluatedMode string `json:"evaluatedMode"`
		ApprovedVia   string `json:"approvedVia"`
		Conditions    conds  `json:"conditions"`
	} `json:"status"`
}

const maxApprovals = 64

func (k *Kube) Version(ctx context.Context, kind Kind, ns, item, version string) (VersionDetail, error) {
	info, err := k.check(ns, false)
	if err != nil {
		return VersionDetail{}, err
	}
	if !ValidItem(item) || !ValidVersion(version) {
		return VersionDetail{}, backend.Errf(http.StatusBadRequest, "invalid", "An item name is a DNS label of at most 40 characters and a version is 1 to 40 lower case letters, digits, dots and dashes.")
	}
	objName := item + "." + version
	var o versionObj
	if err := k.get(ctx, ns, plural(kind, true), objName, "version", &o); err != nil {
		return VersionDetail{}, err
	}
	if o.item(kind) != item || o.Spec.Version != version {
		return VersionDetail{}, backend.Errf(http.StatusNotFound, "not_found", "There is no version of that name in this namespace.")
	}
	d := VersionDetail{Version: k.versionOf(kind, ns, o, info.PlatformNamespace), Conditions: o.Status.Conditions.out(), Tools: []Tool{}, Servers: []ProfileServer{}, AgentTools: []string{},
		History: []Approval{}, CodeMode: o.Spec.CodeMode}
	for _, t := range o.Spec.Tools {
		d.Tools = append(d.Tools, Tool{Name: Clip(t.Name, 64), Effect: Clip(t.Effect, 16)})
	}
	for _, s := range o.Spec.Servers {
		d.Servers = append(d.Servers, ProfileServer{Namespace: Clip(s.ToolServerVersion.Namespace, 63), Name: Clip(s.ToolServerVersion.Name, 81), Hash: hashOf(s.ToolServerVersion.Hash), ToolsCount: len(s.Tools)})
	}
	for _, t := range o.Status.Tools {
		d.AgentTools = append(d.AgentTools, Clip(t, 160))
	}
	if o.Spec.Source.Image != nil {
		d.Image = Clip(o.Spec.Source.Image.Reference, 300)
	}
	d.History, d.Omitted = k.history(ctx, kind, ns, objName, d.Hash, o.Status.Approvals)
	return d, nil
}

// history reads the approvals the controller lists in status.approvals, each by name (no list of approvals, so no walk of a namespace that may hold
// 50,000). It shows an approval only when its subject is this version, and an Approved one only when its hash is the version's hash; the rest are
// counted in omitted. It does not decide whether an approval counts: the controller did, by listing it. Oldest first.
func (k *Kube) history(ctx context.Context, kind Kind, ns, objName, hash string, names []string) ([]Approval, int) {
	if len(names) > maxApprovals {
		names = names[:maxApprovals]
	}
	want := "ToolServerVersion"
	if kind == Profiles {
		want = "ToolProfileVersion"
	}
	got := make([]*approvalObj, len(names))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, n := range names {
		if !objNameRE.MatchString(n) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			var a approvalObj
			if k.get(ctx, ns, "registryapprovals", n, "approval", &a) == nil {
				got[i] = &a
			}
		}()
	}
	wg.Wait()
	out, omitted := []Approval{}, 0
	for _, a := range got {
		switch {
		case a == nil, a.Spec.Subject.Kind != want, a.Spec.Subject.Name != objName,
			a.Spec.State == "Approved" && (hash == "" || a.Spec.Subject.Hash != hash):
			omitted++
			continue
		}
		ap := Approval{Name: Clip(a.Metadata.Name, 253), State: Clip(a.Spec.State, 16), Reason: Clip(a.Spec.Reason, maxText), Created: Clip(a.Metadata.CreationTimestamp, 40),
			EvaluatedMode: Clip(a.Status.EvaluatedMode, 16), ApprovedVia: Clip(a.Status.ApprovedVia, 32)}
		if a.Spec.Approver.Platform != nil {
			ap.Approver, ap.ApproverKind = "platform", "platform"
		} else {
			ap.Approver, ap.ApproverKind = Clip(a.Spec.Approver.User, 253), "user"
		}
		ap.Accepted, ap.AcceptedReason = a.Status.Conditions.statusWord("Accepted")
		out = append(out, ap)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created < out[j].Created
		}
		return out[i].Name < out[j].Name
	})
	return out, omitted
}

type agentObj struct {
	Metadata meta `json:"metadata"`
	Spec     struct {
		ToolProfileRef *struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
			Version   string `json:"version"`
		} `json:"toolProfileRef"`
	} `json:"spec"`
	Status struct {
		Conditions conds `json:"conditions"`
	} `json:"status"`
}

func (k *Kube) Users(ctx context.Context, kind Kind, ns, item, version string, p Page) (UserList, error) {
	info, err := k.check(ns, false)
	if err != nil {
		return UserList{}, err
	}
	if !ValidItem(item) || !ValidVersion(version) {
		return UserList{}, backend.Errf(http.StatusBadRequest, "invalid", "An item name is a DNS label of at most 40 characters and a version is 1 to 40 lower case letters, digits, dots and dashes.")
	}
	if kind == Servers {
		return k.profileUsers(ctx, info, ns, item, version, p)
	}
	return k.agentUsers(ctx, ns, item, version, p)
}

// agentUsers lists the definitions of the agents namespace whose spec.toolProfileRef names this profile and version. What an agent asked for is
// what its spec says; which version it runs comes from the tool gateway that the controller linked (ADR 0033 Amendment 10, point 1), which the
// console does not read, so the list says "by reference" and shows the controller's own RegistryCurrent condition next to each agent.
func (k *Kube) agentUsers(ctx context.Context, ns, item, version string, p Page) (UserList, error) {
	out := UserList{Kind: "agents", Scope: "agents-namespace", Items: []User{}, Note: "Agents whose spec names this profile version, or names no version while this one is served. What runs is the controller's decision: see each agent's RegistryCurrent."}
	var prof itemObj
	if err := k.get(ctx, ns, "toolprofiles", item, "registry item", &prof); err != nil {
		return out, err
	}
	served := prof.Status.ServedVersion
	scanned, next, err := k.walk(ctx, listPath(k.AgentsNamespace, "agentdefinitions"), p, "the agents", func(raw json.RawMessage) {
		var a agentObj
		if json.Unmarshal(raw, &a) != nil || a.Spec.ToolProfileRef == nil {
			return
		}
		r := a.Spec.ToolProfileRef
		if r.Namespace != ns || r.Name != item {
			return
		}
		via := ""
		switch {
		case r.Version == version:
			via = "pinned"
		case r.Version == "" && served != "" && served == version:
			via = "served"
		default:
			return
		}
		u := User{Kind: "agent", Namespace: k.AgentsNamespace, Name: Clip(a.Metadata.Name, 63), Version: Clip(r.Version, 40), Via: via}
		u.Current, u.CurrentReason = a.Status.Conditions.statusWord("RegistryCurrent")
		if c := a.Status.Conditions.find("RegistryCurrent"); c != nil {
			u.CurrentMessage = Clip(c.Message, maxText)
		}
		u.Ready, _ = a.Status.Conditions.statusWord("Ready")
		out.Items = append(out.Items, u)
	}, func() int { return len(out.Items) })
	if err != nil {
		return out, err
	}
	out.Scanned, out.Continue = scanned, next
	return out, nil
}

// profileUsers lists the profile versions of this namespace that name the server version. In slice 1 a profile version may name server versions
// of its own namespace or of a platform namespace, so the list is complete for a team namespace; for the platform namespace it lists the
// profile versions of that namespace only, and says so.
func (k *Kube) profileUsers(ctx context.Context, info Info, ns, item, version string, p Page) (UserList, error) {
	scope := "namespace"
	note := "Profile versions of this namespace that name this server version."
	if ns == info.PlatformNamespace {
		scope = "platform"
		note = "Profile versions of this platform namespace that name this server version. Profile versions of other namespaces may name it too and are not listed here; the counts on the item include them."
	}
	out := UserList{Kind: "toolprofileversions", Scope: scope, Items: []User{}, Note: note}
	objName := item + "." + version
	scanned, next, err := k.walk(ctx, listPath(ns, "toolprofileversions"), p, "the profile versions", func(raw json.RawMessage) {
		var o versionObj
		if json.Unmarshal(raw, &o) != nil {
			return
		}
		for _, s := range o.Spec.Servers {
			if s.ToolServerVersion.Namespace == ns && s.ToolServerVersion.Name == objName {
				st := "unknown"
				if states[o.Status.State] {
					st = o.Status.State
				}
				out.Items = append(out.Items, User{Kind: "toolprofileversion", Namespace: ns, Name: Clip(o.Spec.ToolProfile, 40), Version: Clip(o.Spec.Version, 40), Via: "pinned", State: st,
					Current: "", Ready: ""})
				return
			}
		}
	}, func() int { return len(out.Items) })
	if err != nil {
		return out, err
	}
	out.Scanned, out.Continue = scanned, next
	return out, nil
}
