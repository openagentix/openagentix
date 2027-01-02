// Package version turns a ToolServerVersion or ToolProfileVersion object (YAML or JSON) into the content hash of ADR 0033 ("The hash"): the hash of the spec
// as the API server will store it. The API server drops a null value and prunes a field that the schema does not know, and the controller hashes what is stored,
// so this package drops the nulls and refuses the unknown field instead of hashing something that would never be stored.
package version

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"sort"

	"gopkg.in/yaml.v3"

	"github.com/openagentix/openagentix/tools/oa-registry/internal/contenthash"
)

// APIVersion is the only form that the v1 hash is defined for (ADR 0033: a new API version of a version kind is a new prefix).
const APIVersion = "openagentix.io/v1alpha1"

// node describes what the command knows of a spec: the names and the kinds of the fields. It is a copy of the CRDs (services/control-plane/crd), and a test
// compares the two. Limits and patterns are not checked here: the API server does that, and a hash of a value it refuses is harmless.
type node struct {
	kind  string // object, string, int, bool, array
	props map[string]*node
	items *node
}

func obj(p map[string]*node) *node { return &node{kind: "object", props: p} }
func arr(n *node) *node            { return &node{kind: "array", items: n} }

var (
	str  = &node{kind: "string"}
	num  = &node{kind: "int"}
	flag = &node{kind: "bool"}
)

var schemas = map[string]*node{
	"ToolServerVersion": obj(map[string]*node{
		"toolServer":  str,
		"version":     str,
		"publishedBy": str,
		"source": obj(map[string]*node{
			"remote": obj(map[string]*node{
				"url":        str,
				"transport":  str,
				"credential": obj(map[string]*node{"header": str, "key": str}),
			}),
			"image": obj(map[string]*node{"reference": str, "port": num}),
		}),
		"tools": arr(obj(map[string]*node{"name": str, "effect": str})),
	}),
	"ToolProfileVersion": obj(map[string]*node{
		"toolProfile": str,
		"version":     str,
		"publishedBy": str,
		"codeMode":    flag,
		"servers": arr(obj(map[string]*node{
			"toolServerVersion": obj(map[string]*node{"namespace": str, "name": str, "hash": str}),
			"tools":             arr(str),
		})),
	}),
}

// Hash reads one object and returns the hash of its spec and the canonical text that was hashed.
func Hash(doc []byte) (hash, canonical string, err error) {
	dec := yaml.NewDecoder(bytes.NewReader(doc))
	var top any
	if err := dec.Decode(&top); err != nil {
		if errors.Is(err, io.EOF) {
			return "", "", errors.New("the input is empty")
		}
		return "", "", fmt.Errorf("the input is not YAML or JSON: %w", err)
	}
	var second any
	if err := dec.Decode(&second); err == nil {
		return "", "", errors.New("the input holds more than one document: give one object per file")
	} else if !errors.Is(err, io.EOF) {
		return "", "", fmt.Errorf("the input is not YAML or JSON: %w", err)
	}
	m, ok := top.(map[string]any)
	if !ok {
		return "", "", errors.New("the input is not an object")
	}
	kind, _ := m["kind"].(string)
	sch, ok := schemas[kind]
	if !ok {
		return "", "", fmt.Errorf("kind is %q: only a ToolServerVersion or ToolProfileVersion has a content hash", kind)
	}
	if av, _ := m["apiVersion"].(string); av != APIVersion {
		return "", "", fmt.Errorf("apiVersion is %q: the hash is defined for %s", av, APIVersion)
	}
	spec, ok := m["spec"].(map[string]any)
	if !ok {
		return "", "", errors.New("the object has no spec")
	}
	clean, err := check(sch, spec, "spec")
	if err != nil {
		return "", "", err
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "", "", err
	}
	canonical, hash, err = contenthash.Canonical(b)
	if err != nil {
		return "", "", err
	}
	return hash, canonical, nil
}

// check validates a value against the node and returns it with the null members dropped, as the API server stores it.
func check(n *node, v any, path string) (any, error) {
	switch n.kind {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("%s must be an object", path)
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := map[string]any{}
		for _, k := range keys {
			c, known := n.props[k]
			if !known {
				return nil, fmt.Errorf("%s.%s is not a field of this kind: the API server would prune it, so it is not part of the hash", path, k)
			}
			if m[k] == nil {
				continue // the API server drops a null value
			}
			x, err := check(c, m[k], path+"."+k)
			if err != nil {
				return nil, err
			}
			out[k] = x
		}
		return out, nil
	case "array":
		l, ok := v.([]any)
		if !ok {
			return nil, fmt.Errorf("%s must be a list", path)
		}
		out := make([]any, 0, len(l))
		for i, e := range l {
			if e == nil {
				return nil, fmt.Errorf("%s[%d] is null: a null in a list is not part of any version", path, i)
			}
			x, err := check(n.items, e, fmt.Sprintf("%s[%d]", path, i))
			if err != nil {
				return nil, err
			}
			out = append(out, x)
		}
		return out, nil
	case "string":
		if _, ok := v.(string); !ok {
			return nil, fmt.Errorf("%s must be a string (a number, a date or a word such as yes must be in quotes)", path)
		}
		return v, nil
	case "bool":
		if _, ok := v.(bool); !ok {
			return nil, fmt.Errorf("%s must be true or false (yes and no are not read as booleans here)", path)
		}
		return v, nil
	case "int":
		switch x := v.(type) {
		case int:
			return x, nil
		case int64:
			return x, nil
		case float64:
			if x == math.Trunc(x) && math.Abs(x) < 1<<53 {
				return int64(x), nil
			}
		}
		return nil, fmt.Errorf("%s must be a whole number", path)
	}
	return nil, fmt.Errorf("%s: unknown schema kind %q", path, n.kind)
}
