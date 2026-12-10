// Package govern reads what governs an agent today, for two read-only pages: the schedules the chart defines (CronJobs)
// and the A2A gate's caller rules (a ConfigMap). It builds its own requests with the console's Kubernetes client, so no
// browser header reaches the API server. It never copies a user id value, a prompt, an environment value other than the
// ones named below, a key or a hash: what it returns is names, agents, methods and the kind of user id rule.
package govern

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/backend"
	"github.com/openagentix/openagentix/services/console/internal/kube"
)

// Error is the backend's error type, so the server answers it the same way (its own sentence, the detail in the log only).
type Error = backend.Error

// Schedule is one chart-defined schedule.
type Schedule struct {
	Name              string `json:"name"`
	Agent             string `json:"agent"`
	Cron              string `json:"cron"`
	TimeZone          string `json:"timeZone"`
	ConcurrencyPolicy string `json:"concurrencyPolicy"`
	Timeout           string `json:"timeout"`
	// State is active or suspended. A CronJob has no conditions; the console does not read Jobs, so the outcome of a run is not here.
	State         string `json:"state"`
	Active        int    `json:"active"`
	LastScheduled string `json:"lastScheduled"`
	LastSucceeded string `json:"lastSucceeded"`
	Created       string `json:"created"`
}

// ScheduleList is GET /api/v1/schedules. Configured is false when the console was not told where schedules live.
type ScheduleList struct {
	Configured bool       `json:"configured"`
	Namespace  string     `json:"namespace"`
	Items      []Schedule `json:"items"`
}

// Caller is one rule of the A2A gate. The user id value is never copied: UserIDRule says only whether it is an exact
// value, a prefix or a fixed value.
type Caller struct {
	Name           string   `json:"name"`
	Source         string   `json:"source"` // chart: derived from the bridge, a schedule or a channel binding; values: governance.a2a.callers
	ServiceAccount string   `json:"serviceAccount"`
	Key            bool     `json:"key"`
	Agents         []string `json:"agents"`
	UserIDRule     string   `json:"userIdRule"`
	Methods        []string `json:"methods"`
	Memory         bool     `json:"memory"`
	// Rules that come from an AgentAccess resource (source "resource", ADR 0016) also say which resource, where it stands and why.
	// State is ready (in the access list), pending (the controller has not finished) or refused. Reason is the controller's reason word.
	Resource string `json:"resource,omitempty"`
	State    string `json:"state,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// AccessList is GET /api/v1/access.
type AccessList struct {
	Configured bool     `json:"configured"`
	Namespace  string   `json:"namespace"`
	Items      []Caller `json:"items"`
}

// ScheduleSource and AccessSource are what the server needs. A nil source means "not configured".
type ScheduleSource interface {
	Schedules(ctx context.Context) (ScheduleList, error)
}
type AccessSource interface {
	Access(ctx context.Context) (AccessList, error)
}

// DefaultMethods are what the gate allows a caller without its own list (services/a2a-gate/internal/rules).
var DefaultMethods = []string{"SendMessage", "SendStreamingMessage"}

func unexpected(what string, status int, body []byte) *Error {
	var st struct {
		Message string `json:"message"`
		Reason  string `json:"reason"`
	}
	_ = json.Unmarshal(body, &st)
	msg := st.Message
	if len(msg) > 300 {
		msg = msg[:300] + "..."
	}
	e := backend.Errf(http.StatusBadGateway, "cluster_error", "Could not read %s: the Kubernetes API answered %d. Check that the console's Role allows this read.", what, status)
	e.Detail = fmt.Sprintf("upstream status %d reason %q message %q", status, st.Reason, msg)
	return e
}

// KubeSchedules lists the CronJobs the chart labels openagentix.io/schedule in one namespace. Namespace empty: not configured.
type KubeSchedules struct {
	C         *kube.Client
	Namespace string
}

type cronJobList struct {
	Items []struct {
		Metadata struct {
			Name              string `json:"name"`
			CreationTimestamp string `json:"creationTimestamp"`
		} `json:"metadata"`
		Spec struct {
			Schedule          string `json:"schedule"`
			TimeZone          string `json:"timeZone"`
			Suspend           bool   `json:"suspend"`
			ConcurrencyPolicy string `json:"concurrencyPolicy"`
			JobTemplate       struct {
				Spec struct {
					Template struct {
						Spec struct {
							Containers []struct {
								Env []struct {
									Name  string `json:"name"`
									Value string `json:"value"`
								} `json:"env"`
							} `json:"containers"`
						} `json:"spec"`
					} `json:"template"`
				} `json:"spec"`
			} `json:"jobTemplate"`
		} `json:"spec"`
		Status struct {
			Active             []json.RawMessage `json:"active"`
			LastScheduleTime   string            `json:"lastScheduleTime"`
			LastSuccessfulTime string            `json:"lastSuccessfulTime"`
		} `json:"status"`
	} `json:"items"`
}

// agentOf takes the agent name from the end of A2A_URL (.../agents/<namespace>/<agent>). Nothing else of the URL is kept.
func agentOf(u string) string {
	i := strings.LastIndex(u, "/agents/")
	if i < 0 {
		return ""
	}
	parts := strings.Split(strings.Trim(u[i+len("/agents/"):], "/"), "/")
	if len(parts) != 2 {
		return ""
	}
	return parts[1]
}

func (k KubeSchedules) Schedules(ctx context.Context) (ScheduleList, error) {
	out := ScheduleList{Items: []Schedule{}}
	if k.C == nil || k.Namespace == "" {
		return out, nil
	}
	out.Configured, out.Namespace = true, k.Namespace
	q := url.Values{"labelSelector": {"openagentix.io/schedule"}, "limit": {"500"}}
	r, err := k.C.Do(ctx, http.MethodGet, "/apis/batch/v1/namespaces/"+url.PathEscape(k.Namespace)+"/cronjobs", q, "", nil)
	if err != nil {
		return out, err
	}
	if r.Status != http.StatusOK {
		return out, unexpected("the schedules", r.Status, r.Body)
	}
	var l cronJobList
	if err := json.Unmarshal(r.Body, &l); err != nil {
		return out, backend.Errf(http.StatusBadGateway, "cluster_error", "Could not read the schedules: the Kubernetes API sent an answer the console cannot read.")
	}
	for _, c := range l.Items {
		s := Schedule{Name: c.Metadata.Name, Cron: c.Spec.Schedule, TimeZone: c.Spec.TimeZone, ConcurrencyPolicy: c.Spec.ConcurrencyPolicy,
			State: "active", Active: len(c.Status.Active), LastScheduled: c.Status.LastScheduleTime, LastSucceeded: c.Status.LastSuccessfulTime,
			Created: c.Metadata.CreationTimestamp}
		if c.Spec.Suspend {
			s.State = "suspended"
		}
		for _, ct := range c.Spec.JobTemplate.Spec.Template.Spec.Containers {
			for _, e := range ct.Env {
				switch e.Name {
				case "A2A_URL":
					s.Agent = agentOf(e.Value)
				case "A2A_TIMEOUT":
					s.Timeout = e.Value
				}
			}
		}
		out.Items = append(out.Items, s)
	}
	sort.Slice(out.Items, func(i, j int) bool { return out.Items[i].Name < out.Items[j].Name })
	return out, nil
}

// KubeAccess reads the gate's rules ConfigMap (a2a-gate-rules) in one namespace. Namespace empty: not configured.
// AgentsNamespace, when set, also lists the AgentAccess resources of that namespace (ADR 0016).
type KubeAccess struct {
	C               *kube.Client
	Namespace       string
	AgentsNamespace string
}

type gateRules struct {
	Callers []struct {
		Name           string `json:"name"`
		ServiceAccount *struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"serviceAccount"`
		Key    bool     `json:"key"`
		Agents []string `json:"agents"`
		UserID struct {
			Exact  string `json:"exact"`
			Prefix string `json:"prefix"`
			Fixed  string `json:"fixed"`
		} `json:"userId"`
		Methods []string `json:"methods"`
		Memory  bool     `json:"memory"`
	} `json:"callers"`
}

func (k KubeAccess) Access(ctx context.Context) (AccessList, error) {
	out := AccessList{Items: []Caller{}}
	if k.C == nil || k.Namespace == "" {
		return out, nil
	}
	out.Configured, out.Namespace = true, k.Namespace
	r, err := k.C.Do(ctx, http.MethodGet, "/api/v1/namespaces/"+url.PathEscape(k.Namespace)+"/configmaps/a2a-gate-rules", nil, "", nil)
	if err != nil {
		return out, err
	}
	switch r.Status {
	case http.StatusOK:
	case http.StatusNotFound:
		return out, backend.Errf(http.StatusNotFound, "gate_rules_missing", "The gate's rules are not there: the ConfigMap a2a-gate-rules does not exist in namespace %s. Check that governance.a2a.enabled is true.", k.Namespace)
	default:
		return out, unexpected("the gate's access rules", r.Status, r.Body)
	}
	bad := backend.Errf(http.StatusBadGateway, "cluster_error", "Could not read the gate's access rules: the rules file in the ConfigMap is not valid JSON.")
	var cm struct {
		Data map[string]string `json:"data"`
	}
	if err := json.Unmarshal(r.Body, &cm); err != nil {
		return out, bad
	}
	var gr gateRules
	if err := json.Unmarshal([]byte(cm.Data["rules.json"]), &gr); err != nil {
		return out, bad
	}
	for _, c := range gr.Callers {
		x := Caller{Name: c.Name, Source: "values", Key: c.Key, Agents: append([]string{}, c.Agents...), Memory: c.Memory, Methods: append([]string{}, c.Methods...)}
		if c.Name == "bridge" || c.Name == "console" || strings.HasPrefix(c.Name, "schedule-") || strings.HasPrefix(c.Name, "kourier-") {
			x.Source = "chart"
		}
		if c.ServiceAccount != nil {
			x.ServiceAccount = c.ServiceAccount.Namespace + "/" + c.ServiceAccount.Name
		}
		switch {
		case c.UserID.Exact != "":
			x.UserIDRule = "exact"
		case c.UserID.Prefix != "":
			x.UserIDRule = "prefix"
		case c.UserID.Fixed != "":
			x.UserIDRule = "fixed"
		}
		if len(x.Methods) == 0 {
			x.Methods = append([]string{}, DefaultMethods...)
		}
		out.Items = append(out.Items, x)
	}
	if k.AgentsNamespace != "" {
		rs, err := k.resources(ctx)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, rs...)
	}
	sort.Slice(out.Items, func(i, j int) bool {
		if out.Items[i].Name != out.Items[j].Name {
			return out.Items[i].Name < out.Items[j].Name
		}
		return out.Items[i].Source < out.Items[j].Source
	})
	return out, nil
}

type accessObject struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Caller struct {
			ServiceAccount *struct {
				Namespace string `json:"namespace"`
				Name      string `json:"name"`
			} `json:"serviceAccount"`
		} `json:"caller"`
		Agents []struct {
			Name string `json:"name"`
		} `json:"agents"`
		UserID struct {
			Exact  string `json:"exact"`
			Prefix string `json:"prefix"`
			Fixed  string `json:"fixed"`
		} `json:"userId"`
		Methods []string `json:"methods"`
	} `json:"spec"`
	Status struct {
		Caller     string   `json:"caller"`
		Agents     []string `json:"agents"`
		Conditions []struct {
			Type   string `json:"type"`
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"conditions"`
	} `json:"status"`
}

func (o accessObject) cond(t string) (status, reason string) {
	for _, c := range o.Status.Conditions {
		if c.Type == t {
			return c.Status, c.Reason
		}
	}
	return "", ""
}

// list reads the AgentAccess objects of the agents namespace. A 404 means the kind is not installed (the feature is off): no objects.
func (k KubeAccess) list(ctx context.Context) ([]accessObject, error) {
	if k.C == nil || k.AgentsNamespace == "" {
		return nil, nil
	}
	r, err := k.C.Do(ctx, http.MethodGet, "/apis/openagentix.io/v1alpha1/namespaces/"+url.PathEscape(k.AgentsNamespace)+"/agentaccesses", nil, "", nil)
	if err != nil {
		return nil, err
	}
	switch r.Status {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, unexpected("the AgentAccess rules", r.Status, r.Body)
	}
	var l struct {
		Items []accessObject `json:"items"`
	}
	if err := json.Unmarshal(r.Body, &l); err != nil {
		return nil, backend.Errf(http.StatusBadGateway, "cluster_error", "Could not read the AgentAccess rules: the answer is not valid JSON.")
	}
	return l.Items, nil
}

// resources are the AgentAccess objects as Access rows. The user id value is never copied, only its kind.
func (k KubeAccess) resources(ctx context.Context) ([]Caller, error) {
	objs, err := k.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Caller, 0, len(objs))
	for _, o := range objs {
		x := Caller{Name: o.Metadata.Name, Source: "resource", Resource: o.Metadata.Name, Agents: []string{}, Methods: append([]string{}, o.Spec.Methods...)}
		if sa := o.Spec.Caller.ServiceAccount; sa != nil {
			x.ServiceAccount = sa.Namespace + "/" + sa.Name
		}
		for _, a := range o.Spec.Agents {
			x.Agents = append(x.Agents, k.AgentsNamespace+"/"+a.Name)
		}
		switch {
		case o.Spec.UserID.Exact != "":
			x.UserIDRule = "exact"
		case o.Spec.UserID.Prefix != "":
			x.UserIDRule = "prefix"
		case o.Spec.UserID.Fixed != "":
			x.UserIDRule = "fixed"
		}
		acc, accWhy := o.cond("Accepted")
		rdy, rdyWhy := o.cond("Ready")
		switch {
		case acc == "False":
			x.State, x.Reason = "refused", accWhy
		case acc == "True" && rdy == "True":
			x.State, x.Reason = "ready", rdyWhy
		case acc == "True":
			x.State, x.Reason = "pending", rdyWhy
		default:
			x.State = "pending"
		}
		out = append(out, x)
	}
	return out, nil
}

// GrantedAgents are the agents (namespace/name) that accepted, ready rules give to one identity ("serviceaccount:<namespace>/<name>", the
// status.caller of a rule). The console offers them in its Playground; the gate decides whether a call goes through.
func (k KubeAccess) GrantedAgents(ctx context.Context, caller string) ([]string, error) {
	if caller == "" {
		return nil, nil
	}
	objs, err := k.list(ctx)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, o := range objs {
		acc, _ := o.cond("Accepted")
		rdy, _ := o.cond("Ready")
		if o.Status.Caller != caller || acc != "True" || rdy != "True" {
			continue
		}
		out = append(out, o.Status.Agents...)
	}
	sort.Strings(out)
	return slices.Compact(out), nil
}

// GrantCache keeps the answer of GrantedAgents for TTL, so the session request of a page does not read the cluster every time. A failed read
// gives no grant (the page then offers only the chart's agents); it never keeps an old answer past its time.
type GrantCache struct {
	Src    KubeAccess
	Caller string
	TTL    time.Duration
	Now    func() time.Time // default time.Now

	mu   sync.Mutex
	at   time.Time
	have bool
	list []string
}

// Agents returns the granted agents.
func (g *GrantCache) Agents(ctx context.Context) []string {
	now := time.Now
	if g.Now != nil {
		now = g.Now
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.have && now().Sub(g.at) < g.TTL {
		return slices.Clone(g.list)
	}
	l, err := g.Src.GrantedAgents(ctx, g.Caller)
	if err != nil {
		l = nil
	}
	g.at, g.have, g.list = now(), true, l
	return slices.Clone(l)
}
