package guardtest

// For every leaf of what the renderer really makes (the golden file of the control plane), the guard refuses (a) a gateway object without the leaf, (b) the leaf
// with another type, and (c) the leaf with another value, unless the leaf is declared here. The two lists are short on purpose: a new free leaf is a decision that
// shows in review. A list element is not removed (a list of three statements may be valid with two); an emptied list is tested instead.

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// apiSet leaves are set by the API server from the request and cannot differ from it: they are not tested.
var apiSetLeaves = []string{"*:apiVersion", "*:kind", "*:metadata.namespace"}

// free leaves: the guard checks the type and a pattern but not the value, because the value is chosen by the team (a server's URL, header name, secret key and tool
// names) or cannot be bound to another field by CEL (the identity annotations: no sha256 in CEL, so the name cannot be tied to them; the uid of the gateway is
// not in the object). Path form: Kind:dotted.path with [] for every list index.
var freeLeaves = []string{
	"*:metadata.ownerReferences[].uid",
	"*:metadata.annotations.openagentix.io/registry-namespace",
	"*:metadata.annotations.openagentix.io/registry-profile",
	"*:metadata.annotations.openagentix.io/registry-version",
	"MCPServerEntry:spec.remoteUrl",
	"MCPServerEntry:spec.headerForward.addHeadersFromSecret[].headerName",
	"MCPServerEntry:spec.headerForward.addHeadersFromSecret[].valueSecretRef.key",
	"VirtualMCPServer:spec.config.aggregation.tools[].filter[]",
	"MCPServerEntry:spec.allowPrivateEndpoint", // true or false: false is the safe direction, true is judged by the host rule
}

// optional leaves: the guard may accept the object without them.
var optionalLeaves = []string{
	"*:metadata.ownerReferences",                                           // absent until the gateway has a uid (the first write)
	"*:metadata.ownerReferences[].blockOwnerDeletion",                      // false is the API default
	"MCPServerEntry:spec.allowPrivateEndpoint",                             // false is the upstream default
	"MCPServerEntry:spec.headerForward",                                    // a server with no credential
	"VirtualMCPServer:metadata.annotations.openagentix.io/registry-render", // the draft has no seal
	"RoleBinding:subjects[].apiGroup",                                      // the API server defaults it for a ServiceAccount
	"VirtualMCPServer:spec.config.audit.detectApplicationErrors",           // the three upstream defaults may be added or not
	"VirtualMCPServer:spec.config.audit.maxDataSize",
	"VirtualMCPServer:spec.config.audit.maxDelegationDepth",
}

func matchLeaf(list []string, kind, path string) bool {
	for _, p := range list {
		if p == kind+":"+path || p == "*:"+path {
			return true
		}
	}
	return false
}

type leaf struct {
	path  []any // string keys and int indexes
	gen   string
	value any
}

func walkLeaves(n any, path []any, gen string, out *[]leaf) {
	switch v := n.(type) {
	case map[string]any:
		keys := make([]string, 0, len(v))
		for k := range v {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			walkLeaves(v[k], append(append([]any{}, path...), k), gen+"."+k, out)
		}
		if len(v) == 0 {
			*out = append(*out, leaf{path, gen, v})
		}
	case []any:
		for i, e := range v {
			walkLeaves(e, append(append([]any{}, path...), i), gen+"[]", out)
		}
		if len(v) == 0 {
			*out = append(*out, leaf{path, gen, v})
		}
	default:
		*out = append(*out, leaf{path, gen, n})
	}
}

func deepCopyJSON(o m) m {
	b, _ := json.Marshal(o)
	var c m
	_ = json.Unmarshal(b, &c)
	return c
}

// setAt replaces (or deletes, when del) the value at the path of a copy.
func setAt(o m, path []any, val any, del bool) m {
	c := deepCopyJSON(o)
	var cur any = c
	for i, p := range path {
		last := i == len(path)-1
		switch k := p.(type) {
		case string:
			mm := cur.(map[string]any)
			if last {
				if del {
					delete(mm, k)
				} else {
					mm[k] = val
				}
				return c
			}
			cur = mm[k]
		case int:
			ll := cur.([]any)
			if last {
				ll[k] = val
				return c
			}
			cur = ll[k]
		}
	}
	return c
}

func TestEveryLeafOfWhatTheRendererMakesIsPinnedByTheGuard(t *testing.T) {
	raw, err := os.ReadFile("../../../services/control-plane/internal/adapters/toolhive/testdata/gateway-set.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Draft    m   `json:"draft"`
		Children []m `json:"children"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	e, tns := gwEngine(t)
	plural := map[string]string{"VirtualMCPServer": "virtualmcpservers", "MCPGroup": "mcpgroups", "MCPServerEntry": "mcpserverentries",
		"MCPExternalAuthConfig": "mcpexternalauthconfigs", "ServiceAccount": "serviceaccounts", "RoleBinding": "rolebindings", "NetworkPolicy": "networkpolicies"}
	objs := append([]m{doc.Draft}, doc.Children...)
	allowed := func(o m, kind string) bool {
		c := deepCopyJSON(o)
		if md, ok := c["metadata"].(map[string]any); ok {
			md["namespace"] = tns
		}
		return judge(e, tns, plural[kind], "CREATE", c, nil).Allowed
	}
	seenKinds := map[string]bool{}
	checked := 0
	var bad []string
	for _, o := range objs {
		kind := o["kind"].(string)
		if !allowed(o, kind) {
			t.Fatalf("the control: %s from the renderer is refused", kind)
		}
		var ls []leaf
		walkLeaves(map[string]any(o), nil, "", &ls)
		for _, l := range ls {
			gp := strings.TrimPrefix(l.gen, ".")
			// a key that holds a dot in its name (the annotation keys) is one path element: rebuild the generic path from the elements
			gp = ""
			for i, p := range l.path {
				switch k := p.(type) {
				case string:
					if i > 0 {
						gp += "."
					}
					gp += k
				case int:
					gp += "[]"
				}
			}
			isList := false
			if _, ok := l.path[len(l.path)-1].(int); ok {
				isList = true
			}
			id := kind + ":" + gp
			if matchLeaf(apiSetLeaves, kind, gp) {
				continue
			}
			free := matchLeaf(freeLeaves, kind, gp)
			opt := matchLeaf(optionalLeaves, kind, gp)
			checked++
			seenKinds[kind] = true
			// (a) removal
			if !isList && !opt && allowed(setAt(o, l.path, nil, true), kind) {
				bad = append(bad, "remove "+id)
			}
			if isList && len(l.path) > 1 {
				// the list with this element only: checked as "emptied" at the parent when the parent has one element
			}
			// (b) another type, and (c) another value (not for a free leaf)
			var types []any
			var changed any
			switch v := l.value.(type) {
			case string:
				types, changed = []any{float64(7), m{"x": "CANARY"}, true}, v+"-CHANGED"
			case bool:
				types, changed = []any{"true", float64(7)}, !v
			case float64:
				types, changed = []any{fmt.Sprint(v), true}, v+1
			default:
				continue
			}
			for _, tv := range types {
				if allowed(setAt(o, l.path, tv, false), kind) {
					bad = append(bad, fmt.Sprintf("type %s -> %T", id, tv))
				}
			}
			if !free && allowed(setAt(o, l.path, changed, false), kind) {
				bad = append(bad, "value "+id)
			}
		}
	}
	if len(seenKinds) != 7 {
		t.Errorf("the golden file holds %d of the 7 kinds", len(seenKinds))
	}
	sort.Strings(bad)
	uniq := bad[:0]
	for i, b := range bad {
		if i == 0 || b != bad[i-1] {
			uniq = append(uniq, b)
		}
	}
	bad = uniq
	re := regexp.MustCompile(`\s+`)
	for _, b := range bad {
		t.Errorf("the guard allows: %s", re.ReplaceAllString(b, " "))
	}
	t.Logf("%d leaves of %d objects checked, %d allowed changes", checked, len(objs), len(bad))
}

// Parent nodes (round 3): a map or a list that holds other things is removed whole, and emptied, and the guard must refuse both unless the node is declared here.
// The first version of the leaves walk never removed a parent map, so `spec.outgoingAuth` could be left out: the guard now requires it.
// optionalLeaves above also declares the nodes that may be absent. emptiedOK nodes may be empty because an empty one is the safe direction (it adds nothing).
var emptiedOK = []string{
	"MCPServerEntry:spec.headerForward.addHeadersFromSecret",
	"VirtualMCPServer:spec.incomingAuth.authzConfig.inline.policies", // no policy permits nothing: every call is denied
}

type node struct {
	path  []any
	gen   string
	isMap bool
}

func walkNodes(n any, path []any, out *[]node) {
	switch v := n.(type) {
	case map[string]any:
		if len(path) > 0 && len(v) > 0 {
			*out = append(*out, node{append([]any{}, path...), genericPath(path), true})
		}
		for k, c := range v {
			walkNodes(c, append(append([]any{}, path...), k), out)
		}
	case []any:
		if len(path) > 0 && len(v) > 0 {
			*out = append(*out, node{append([]any{}, path...), genericPath(path), false})
		}
		for i, c := range v {
			walkNodes(c, append(append([]any{}, path...), i), out)
		}
	}
}

func genericPath(path []any) string {
	gp := ""
	for i, p := range path {
		switch k := p.(type) {
		case string:
			if i > 0 {
				gp += "."
			}
			gp += k
		case int:
			gp += "[]"
		}
	}
	return gp
}

func TestEveryParentNodeOfWhatTheRendererMakesIsRequiredOrDeclaredAndNeverEmptied(t *testing.T) {
	raw, err := os.ReadFile("../../../services/control-plane/internal/adapters/toolhive/testdata/gateway-set.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Draft    m   `json:"draft"`
		Children []m `json:"children"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	e, tns := gwEngine(t)
	plural := map[string]string{"VirtualMCPServer": "virtualmcpservers", "MCPGroup": "mcpgroups", "MCPServerEntry": "mcpserverentries",
		"MCPExternalAuthConfig": "mcpexternalauthconfigs", "ServiceAccount": "serviceaccounts", "RoleBinding": "rolebindings", "NetworkPolicy": "networkpolicies"}
	allowed := func(o m, kind string) bool {
		c := deepCopyJSON(o)
		if md, ok := c["metadata"].(map[string]any); ok {
			md["namespace"] = tns
		}
		return judge(e, tns, plural[kind], "CREATE", c, nil).Allowed
	}
	var bad []string
	checked := 0
	for _, o := range append([]m{doc.Draft}, doc.Children...) {
		kind := o["kind"].(string)
		var ns []node
		walkNodes(map[string]any(o), nil, &ns)
		for _, n := range ns {
			checked++
			id := kind + ":" + n.gen
			if _, inList := n.path[len(n.path)-1].(int); !inList && !matchLeaf(optionalLeaves, kind, n.gen) && allowed(setAt(o, n.path, nil, true), kind) {
				bad = append(bad, "remove "+id)
			}
			var empty any = []any{}
			if n.isMap {
				empty = map[string]any{}
			}
			if !matchLeaf(optionalLeaves, kind, n.gen) && !matchLeaf(emptiedOK, kind, n.gen) && allowed(setAt(o, n.path, empty, false), kind) {
				bad = append(bad, "empty "+id)
			}
		}
	}
	sort.Strings(bad)
	for i, b := range bad {
		if i == 0 || b != bad[i-1] {
			t.Errorf("the guard allows: %s", b)
		}
	}
	t.Logf("%d parent nodes checked", checked)
}
