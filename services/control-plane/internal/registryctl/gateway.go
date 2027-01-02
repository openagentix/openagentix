package registryctl

import (
	"encoding/json"
	"reflect"
	"strings"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
)

// What the gateway controller (package registrygw) needs from this controller, and what it gives back (ADR 0033 Amendment 7). The two never call each other's
// internals: a hold goes in, facts come back, and a change of either makes the item evaluated once more.

// VersionGateway is what the gateway controller knows about the tool gateway of one profile version. Name is empty when there is none.
type VersionGateway struct {
	Name  string
	Tools []string // the tool names as an agent sees them
	// Ready is "True", "False" or "Unknown" when there is a gateway, and "" when there is none.
	Ready   string
	Message string // the gateway's own report in a fixed sentence
	// NotRendered is the reason a version that is wanted has no gateway (a cap), as a sentence.
	NotRendered string
}

// GatewayFacts is what the gateway controller knows about the gateways of one profile item: one entry per profile version object that has a gateway or is
// wanted, and, for each server version that a rendered gateway holds, "true", "false" or "unknown" (whether its entry reports ready).
type GatewayFacts struct {
	Versions map[string]VersionGateway
	Reach    map[registry.ServerKey]string
}

// SetHeld tells the controller which versions of a profile item must not be served yet (a cap, or a gateway that is not ready while another version can be
// served). The decision logic receives it as its Held input. A change makes the item evaluated again; the same hold again does nothing.
func (c *Controller) SetHeld(k Key, h registry.Held) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur := c.held[k]
	if len(cur) == 0 && len(h) == 0 || reflect.DeepEqual(cur, h) {
		return
	}
	if len(h) == 0 {
		delete(c.held, k)
	} else {
		next := make(registry.Held, len(h))
		for vk, s := range h {
			next[vk] = s
		}
		c.held[k] = next
	}
	c.gen++
	c.enqueue(k)
}

// SetGatewayFacts stores what the gateway controller knows about the gateways of a profile item. The status of the profile, of its versions and of the
// server versions it holds follows. The same facts again do nothing.
func (c *Controller) SetGatewayFacts(k Key, f GatewayFacts) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cur := c.facts[k]
	if cur == nil && len(f.Versions) == 0 && len(f.Reach) == 0 || cur != nil && reflect.DeepEqual(*cur, f) {
		return
	}
	touched := map[registry.ServerKey]bool{}
	if cur != nil {
		for sk, v := range cur.Reach {
			if f.Reach[sk] != v {
				touched[sk] = true
			}
		}
	}
	for sk, v := range f.Reach {
		if cur == nil || cur.Reach[sk] != v {
			touched[sk] = true
		}
	}
	if len(f.Versions) == 0 && len(f.Reach) == 0 {
		delete(c.facts, k)
	} else {
		c.facts[k] = &f
	}
	c.gen++
	c.enqueue(k)
	for sk := range touched {
		c.enqueue(Key{sk.Namespace, api.ToolServerKind, itemOf(sk.Name)})
	}
}

// Version returns the spec of a version object as stored (a ToolServerVersion or a ToolProfileVersion), with the presence: NotLoaded when the namespace is not
// served or its caches are not in sync, Absent when they are and the object is not there. It reads the cache and makes no request.
func (c *Controller) Version(ns, kind, name string) (json.RawMessage, Presence) {
	if kind != api.ToolServerVersionKind && kind != api.ToolProfileVersionKind {
		return nil, NotLoaded
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.stores[skey{ns, kind}]
	if st == nil || !c.nsLoaded(ns) {
		return nil, NotLoaded
	}
	o, ok := st.objs[name]
	if !ok {
		return nil, Absent
	}
	return append(json.RawMessage(nil), o.Spec...), Present
}

// reachOf is status.reachable of a server version: "false" when any gateway that holds it reports its entry not ready, "true" when every one does, and
// "unknown" when no gateway holds it or one has no report. Callers hold c.mu.
func (c *Controller) reachOf(sk registry.ServerKey) string {
	seen, all := 0, true
	for v := range c.pinnedBy[sk] {
		f := c.facts[Key{v.NS, api.ToolProfileKind, itemOf(v.Name)}]
		if f == nil {
			continue
		}
		switch f.Reach[sk] {
		case "false":
			return "false"
		case "true":
			seen++
		case "unknown":
			seen++
			all = false
		}
	}
	if seen == 0 || !all {
		return "unknown"
	}
	return "true"
}

func (f *GatewayFacts) version(name string) (VersionGateway, bool) {
	if f == nil {
		return VersionGateway{}, false
	}
	g, ok := f.Versions[name]
	return g, ok
}

// versionOf is the version string of a version object name: the name is <item>.<version>.
func versionOf(object, item string) string { return strings.TrimPrefix(object, item+".") }

// ProfileServed is Profile with a mark: stored is true when the served version of the answer rests on the version that the stored status names, in a process
// that has not seen the gateway of that version report ready. Such a version is a hint: it keeps the gateway it has, and no gateway is made for it. It is false
// when the served version was evaluated in this process (ADR 0033 Amendment 8).
func (c *Controller) ProfileServed(ns, name string) (res *registry.ItemResult, pres Presence, stored bool) {
	res, pres, hint := c.profile(ns, name)
	if res == nil {
		return res, pres, false
	}
	k := Key{ns, api.ToolProfileKind, name}
	c.mu.Lock()
	defer c.mu.Unlock()
	st := c.storedServed[k]
	if _, seen := c.lastServed[k]; !seen && st == "" && hint != "" && hint == res.ServedObject {
		// the status controller has not come to this profile in this process yet (it sets the mark when it does, by the same rule), and this answer rests on the
		// stored status alone: the mark must not depend on which of the two controllers asks first
		if f := c.facts[k]; f == nil || f.Versions[res.ServedObject].Ready != "True" {
			st = hint
		}
	}
	return res, pres, st != "" && st == res.ServedObject
}
