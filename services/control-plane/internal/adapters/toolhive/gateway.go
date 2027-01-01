package toolhive

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/openagentix/openagentix/services/control-plane/internal/kube"
	"github.com/openagentix/openagentix/services/control-plane/internal/registry"
	"github.com/openagentix/openagentix/services/control-plane/internal/registrygw"
)

// The tool gateways of the governed registry (ADR 0033 Amendment 7): what the tools adapter writes for one profile version, and how it reads a gateway's own
// report. The upstream words are here and nowhere in the platform packages.

var (
	groupKind   = kube.Resource{Group: "toolhive.stacklok.dev", Version: "v1beta1", Plural: "mcpgroups", Kind: "MCPGroup", Namespaced: true}
	entryKind   = kube.Resource{Group: "toolhive.stacklok.dev", Version: "v1beta1", Plural: "mcpserverentries", Kind: "MCPServerEntry", Namespaced: true}
	authKind    = kube.Resource{Group: "toolhive.stacklok.dev", Version: "v1beta1", Plural: "mcpexternalauthconfigs", Kind: "MCPExternalAuthConfig", Namespaced: true}
	accountKind = kube.Resource{Version: "v1", Plural: "serviceaccounts", Kind: "ServiceAccount", Namespaced: true}
	bindingKind = kube.Resource{Group: "rbac.authorization.k8s.io", Version: "v1", Plural: "rolebindings", Kind: "RoleBinding", Namespaced: true}
	policyKind  = kube.Resource{Group: "networking.k8s.io", Version: "v1", Plural: "networkpolicies", Kind: "NetworkPolicy", Namespaced: true}
)

// The label and annotation keys of ADR 0033 Amendment 7, point 2.
const (
	labelManagedBy  = "app.kubernetes.io/managed-by"
	managedByValue  = "openagentix-control-plane"
	labelGateway    = "openagentix.io/registry-gateway"
	annNamespace    = "openagentix.io/registry-namespace"
	annProfile      = "openagentix.io/registry-profile"
	annVersion      = "openagentix.io/registry-version"
	annHash         = "openagentix.io/registry-hash"
	annRender       = "openagentix.io/registry-render"
	maxGatewayTools = 256
)

var (
	gatewayNameRE = regexp.MustCompile(`^tp-[a-z0-9-]{1,20}-[0-9a-f]{8}$`)
	toolNameRE    = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
	headerRE      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9-]{0,63}$`)
	secretKeyRE   = regexp.MustCompile(`^[-._a-zA-Z0-9]{1,253}$`)
	secretNameRE  = regexp.MustCompile(`^toolserver[.][a-z0-9-]+[.][a-z0-9-]+[.][0-9a-f]{8}$`)
	urlRE         = regexp.MustCompile(`^https?://[^\s"'\\]+$`)
)

func hex8(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "/")))
	return hex.EncodeToString(sum[:4])
}

func cut20(s string) string {
	if len(s) > 20 {
		s = s[:20]
	}
	return strings.TrimRight(s, "-")
}

// GatewayName is the name of the tool gateway of a profile version, and of its group, account, binding and network policy: tp-<the profile name cut to 20
// characters>-<the first 8 hex of the sha256 of namespace/profile/version>. Two profiles of one name in two namespaces, and two names that share their first 20
// characters, never collide in the shared tools namespace.
func (a *Adapter) GatewayName(namespace, profile, version string) string {
	return "tp-" + cut20(profile) + "-" + hex8(namespace, profile, version)
}

// EntryName is the name of the entry of a server version in one gateway: ts-<the server name cut to 20 characters>-<the first 8 hex of the sha256 of gateway
// name/server namespace/server version object>. It is also the prefix of the tool names an agent sees.
func EntryName(gateway, serverNamespace, serverItem, serverObject string) string {
	return "ts-" + cut20(serverItem) + "-" + hex8(gateway, serverNamespace, serverObject)
}

// GatewayResources lists the seven kinds the controller writes for a gateway, the gateway's own first. The controller can write nothing else.
func (a *Adapter) GatewayResources() []kube.Resource {
	return []kube.Resource{virtualServers, groupKind, entryKind, authKind, accountKind, bindingKind, policyKind}
}

// GatewaySelector selects the gateways the controller made.
func (a *Adapter) GatewaySelector() string {
	return labelManagedBy + "=" + managedByValue + "," + labelGateway
}

// GatewayIdentity reads the four registry annotations of a gateway. ok is false when one is missing or empty.
func (a *Adapter) GatewayIdentity(o kube.Object) (registrygw.Identity, bool) {
	ann, _ := kube.Meta(o)["annotations"].(map[string]any)
	get := func(k string) string { s, _ := ann[k].(string); return s }
	id := registrygw.Identity{Namespace: get(annNamespace), Profile: get(annProfile), Version: get(annVersion), Hash: get(annHash), Fingerprint: get(annRender)}
	return id, id.Namespace != "" && id.Profile != "" && id.Version != "" && id.Hash != ""
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("tool gateway: "+format, args...)
}

// GatewayObjects renders the seven objects of a gateway (ADR 0033 Amendment 1, point 2). It refuses, before anything is written, what the output guard would
// refuse: a name that does not match its pattern, a tool name that could change the allow list, a header or Secret name off its pattern, and a private endpoint
// outside the cluster. With an owner uid the children name the gateway as their owner, so that one delete of the gateway removes them all.
func (a *Adapter) GatewayObjects(g registrygw.Gateway, ownerUID string) (registrygw.Rendered, error) {
	rg := a.s.RegistryGateways
	if rg == nil || a.toolsNS == "" {
		return registrygw.Rendered{}, errors.New("tool gateway: the catalog has no registryGateways settings (the registry is off)")
	}
	if !gatewayNameRE.MatchString(g.Name) || g.Name != a.GatewayName(g.Namespace, g.Profile, g.Version) {
		return registrygw.Rendered{}, invalid("the name %q is not the derived name of %s/%s/%s", g.Name, g.Namespace, g.Profile, g.Version)
	}
	if g.Audience != g.Name {
		return registrygw.Rendered{}, invalid("the audience must be the gateway name")
	}
	if len(g.Servers) == 0 || len(g.Servers) > 16 {
		return registrygw.Rendered{}, invalid("a gateway has from 1 to 16 servers")
	}
	gw := g.Name
	labels := func() map[string]any { return map[string]any{labelManagedBy: managedByValue, labelGateway: gw} }
	meta := func(name string) map[string]any {
		return map[string]any{"name": name, "namespace": a.toolsNS, "labels": labels()}
	}
	man := func(r kube.Resource, o map[string]any) kube.Manifest {
		o["apiVersion"], o["kind"] = r.APIVersion(), r.Kind
		return kube.Manifest{Resource: r, Object: o, Namespace: a.toolsNS}
	}

	var children []kube.Manifest
	children = append(children,
		man(accountKind, map[string]any{"metadata": meta(gw)}),
		man(bindingKind, map[string]any{"metadata": meta(gw),
			"subjects": []any{map[string]any{"kind": "ServiceAccount", "name": gw, "namespace": a.toolsNS}},
			"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": rg.Role}}),
	)
	var from []any
	for _, p := range rg.Peers {
		ml := map[string]any{}
		for k, v := range p.PodLabels {
			ml[k] = v
		}
		from = append(from, map[string]any{
			"namespaceSelector": map[string]any{"matchLabels": map[string]any{"kubernetes.io/metadata.name": p.Namespace}},
			"podSelector":       map[string]any{"matchLabels": ml}})
	}
	children = append(children, man(policyKind, map[string]any{"metadata": meta(gw), "spec": map[string]any{
		"podSelector": map[string]any{"matchLabels": map[string]any{"app": "virtualmcpserver", "toolhive-name": gw}},
		"policyTypes": []any{"Ingress"},
		"ingress":     []any{map[string]any{"ports": []any{map[string]any{"protocol": "TCP", "port": rg.Port}}, "from": from}},
	}}))
	children = append(children, man(groupKind, map[string]any{"metadata": meta(gw), "spec": map[string]any{
		"description": "Backends of the tool profile version " + g.Namespace + "/" + g.Profile + "/" + g.Version}}))

	var entries, tools, policies []string
	var aggTools []any
	seen := map[string]bool{}
	for _, s := range g.Servers {
		e := EntryName(gw, s.Namespace, s.Item, s.Object)
		if seen[e] {
			return registrygw.Rendered{}, invalid("the server version %s/%s is listed twice", s.Namespace, s.Object)
		}
		seen[e] = true
		if !urlRE.MatchString(s.URL) {
			return registrygw.Rendered{}, invalid("the URL of %s is not an http or https URL", s.Object)
		}
		if s.Transport != "streamable-http" && s.Transport != "sse" {
			return registrygw.Rendered{}, invalid("the transport of %s must be streamable-http or sse", s.Object)
		}
		if len(s.Tools) == 0 {
			return registrygw.Rendered{}, invalid("the server version %s gives the gateway no tool", s.Object)
		}
		if s.AllowPrivate {
			if o, ok := registry.NormalOrigin(s.URL); !ok || !registry.InsideCluster(o) {
				return registrygw.Rendered{}, invalid("a private endpoint is allowed only for a host inside the cluster, not for %s", s.Object)
			}
		}
		spec := map[string]any{"remoteUrl": s.URL, "transport": s.Transport, "groupRef": map[string]any{"name": gw}, "externalAuthConfigRef": map[string]any{"name": e + "-noauth"}}
		if s.AllowPrivate {
			spec["allowPrivateEndpoint"] = true
		}
		if c := s.Credential; c != nil {
			if !headerRE.MatchString(c.Header) || !secretKeyRE.MatchString(c.Key) || !secretNameRE.MatchString(c.SecretName) {
				return registrygw.Rendered{}, invalid("the credential of %s names a header, key or Secret that does not match the derived pattern", s.Object)
			}
			spec["headerForward"] = map[string]any{"addHeadersFromSecret": []any{map[string]any{"headerName": c.Header, "valueSecretRef": map[string]any{"name": c.SecretName, "key": c.Key}}}}
		}
		children = append(children,
			man(authKind, map[string]any{"metadata": meta(e + "-noauth"), "spec": map[string]any{"type": "unauthenticated"}}),
			man(entryKind, map[string]any{"metadata": meta(e), "spec": spec}))
		filter := make([]any, 0, len(s.Tools))
		for _, t := range s.Tools {
			if !toolNameRE.MatchString(t) {
				return registrygw.Rendered{}, invalid("the tool name %q of %s is not a plain name", t, s.Object)
			}
			filter = append(filter, t)
			tools = append(tools, e+"_"+t)
		}
		aggTools = append(aggTools, map[string]any{"workload": e, "filter": filter})
		entries = append(entries, e)
	}
	if len(tools) > maxGatewayTools {
		return registrygw.Rendered{}, invalid("a gateway offers at most %d tools", maxGatewayTools)
	}
	slices.Sort(tools)
	for _, t := range tools {
		policies = append(policies, fmt.Sprintf(`permit(principal, action == Action::"call_tool", resource == Tool::"%s");`, t))
	}
	policies = append(policies, `permit(principal, action == Action::"list_tools", resource);`)
	pol := make([]any, len(policies))
	for i, p := range policies {
		pol[i] = p
	}
	primary := man(virtualServers, map[string]any{"metadata": meta(gw), "spec": map[string]any{
		"groupRef":       map[string]any{"name": gw},
		"serviceAccount": gw,
		"config": map[string]any{
			"aggregation": map[string]any{"conflictResolution": "prefix", "conflictResolutionConfig": map[string]any{"prefixFormat": rg.PrefixFormat},
				"defaultToolVisibility": "deny", "tools": aggTools},
			// what a tool is called with and what it answers are never copied into the audit
			"audit": map[string]any{"enabled": true, "includeRequestData": false, "includeResponseData": false},
		},
		"incomingAuth": map[string]any{"type": "oidc", "oidcConfigRef": map[string]any{"name": rg.IdentityConfig, "audience": g.Audience},
			"authzConfig": map[string]any{"type": "inline", "inline": map[string]any{"policies": pol}}},
		"outgoingAuth": map[string]any{"source": "discovered"},
	}})

	// The fingerprint covers every object except the owner references and the fingerprint itself.
	fp := sha256.New()
	for _, m := range append([]kube.Manifest{primary}, children...) {
		b, err := json.Marshal(m.Object)
		if err != nil {
			return registrygw.Rendered{}, err
		}
		fp.Write(b)
	}
	fingerprint := hex.EncodeToString(fp.Sum(nil))[:16]
	md := primary.Object["metadata"].(map[string]any)
	md["annotations"] = map[string]any{annNamespace: g.Namespace, annProfile: g.Profile, annVersion: g.Version, annHash: g.Hash, annRender: fingerprint}
	if ownerUID != "" {
		for _, c := range children {
			c.Object["metadata"].(map[string]any)["ownerReferences"] = []any{map[string]any{
				"apiVersion": virtualServers.APIVersion(), "kind": virtualServers.Kind, "name": gw, "uid": ownerUID, "blockOwnerDeletion": false}}
		}
	}
	sort.Strings(tools)
	return registrygw.Rendered{Primary: primary, Children: children, Entries: entries, Tools: tools, Fingerprint: fingerprint}, nil
}

// GatewayState reads a gateway's own report from its object (the one the controller keeps in its cache, so no request is made): Ready is "True" only when
// the gateway says it is ready, its report is not older than its spec and every entry is a discovered backend that is ready. The backends say the same for each
// entry. Anything this code cannot read is "Unknown", never a guess. The messages are fixed: nothing the upstream wrote is copied.
func (a *Adapter) GatewayState(o kube.Object, entries []string) registrygw.State {
	st := summarize(o)
	backends := map[string]string{}
	for _, e := range entries {
		backends[e] = "unknown"
	}
	unknown := func(msg string) registrygw.State {
		return registrygw.State{Ready: "Unknown", Message: msg, Backends: backends}
	}
	if !st.found {
		return unknown(msgNoObject)
	}
	if !st.hasGen || !st.hasObserved || st.observed < st.generation {
		return unknown(msgStale)
	}
	switch st.ready {
	case "":
		return unknown(msgNoReady)
	case "True", "False":
	default:
		return unknown(msgBadReady)
	}
	if !st.hasBackends {
		if st.ready == "False" {
			return registrygw.State{Ready: "False", Message: msgNotReady, Backends: backends}
		}
		return unknown(msgNoBackends)
	}
	var down []string
	for _, e := range entries {
		if st.backendReady[e] {
			backends[e] = "true"
		} else {
			backends[e] = "false"
			down = append(down, e)
		}
	}
	switch {
	case st.ready == "False":
		return registrygw.State{Ready: "False", Message: msgNotReady, Backends: backends}
	case len(down) > 0:
		return registrygw.State{Ready: "False", Message: fmt.Sprintf("%d of %d backends are not ready", len(down), len(entries)), Backends: backends}
	}
	return registrygw.State{Ready: "True", Message: "the tool gateway and its backends report ready (tool names are not checked)", Backends: backends}
}
