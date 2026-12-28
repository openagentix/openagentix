package kubetest

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"time"
	"unicode/utf8"
)

// A schema check for the status of one resource, like the API server's for a custom resource with a status subresource. It knows the keywords the
// registry CRDs use: type, properties, required, enum, pattern, minimum, maxLength, maxItems, maxProperties, items, additionalProperties and
// x-kubernetes-preserve-unknown-fields. A key that the schema does not list is refused (the real server prunes it, which would hide a bug in a client
// that builds a field the schema has not got). A null is refused, as it is in a stored object.

// StatusSchema makes a patch of the status subresource of plural be checked against schema (the openAPIV3Schema of the status property). A patch whose
// result is not valid answers 422 and changes nothing.
func (s *Server) StatusSchema(plural string, schema Object) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.schemas == nil {
		s.schemas = map[string]Object{}
	}
	s.schemas[plural] = schema
}

func checkSchema(sc map[string]any, v any, path string, errs *[]string) {
	add := func(f string, a ...any) { *errs = append(*errs, path+": "+fmt.Sprintf(f, a...)) }
	if v == nil {
		add("null is not allowed")
		return
	}
	if en, ok := sc["enum"].([]any); ok {
		found := false
		for _, e := range en {
			if e == v {
				found = true
			}
		}
		if !found {
			add("%v is not one of %v", v, en)
		}
	}
	switch sc["type"] {
	case "object":
		m, ok := v.(map[string]any)
		if !ok {
			add("must be an object")
			return
		}
		if mp, ok := num(sc["maxProperties"]); ok && float64(len(m)) > mp {
			add("has %d properties, at most %v", len(m), mp)
		}
		if req, ok := sc["required"].([]any); ok {
			for _, r := range req {
				if _, ok := m[r.(string)]; !ok {
					add("required key %q is missing", r)
				}
			}
		}
		props, _ := sc["properties"].(map[string]any)
		extra, _ := sc["additionalProperties"].(map[string]any)
		keep, _ := sc["x-kubernetes-preserve-unknown-fields"].(bool)
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			switch {
			case props[k] != nil:
				checkSchema(props[k].(map[string]any), m[k], path+"."+k, errs)
			case extra != nil:
				checkSchema(extra, m[k], path+"."+k, errs)
			case keep:
			default:
				add("unknown field %q", k)
			}
		}
	case "array":
		l, ok := v.([]any)
		if !ok {
			add("must be a list")
			return
		}
		if mx, ok := num(sc["maxItems"]); ok && float64(len(l)) > mx {
			add("has %d items, at most %v", len(l), mx)
		}
		if mn, ok := num(sc["minItems"]); ok && float64(len(l)) < mn {
			add("has %d items, at least %v", len(l), mn)
		}
		// x-kubernetes-list-type: map with list-map-keys: every item has each key, and no two items have the same keys
		if lt, _ := sc["x-kubernetes-list-type"].(string); lt == "map" {
			seen := map[string]bool{}
			keys, _ := sc["x-kubernetes-list-map-keys"].([]any)
			for i, e := range l {
				m, _ := e.(map[string]any)
				id := ""
				for _, k := range keys {
					kv, ok := m[k.(string)]
					if !ok {
						add("item %d has no %q (a list-map key)", i, k)
					}
					id += fmt.Sprintf("%v\x00", kv)
				}
				if seen[id] {
					add("item %d repeats the key of an earlier item", i)
				}
				seen[id] = true
			}
		}
		if it, ok := sc["items"].(map[string]any); ok {
			for i, e := range l {
				checkSchema(it, e, fmt.Sprintf("%s[%d]", path, i), errs)
			}
		}
	case "string":
		s, ok := v.(string)
		if !ok {
			add("must be a string")
			return
		}
		if mx, ok := num(sc["maxLength"]); ok && float64(utf8.RuneCountInString(s)) > mx {
			add("is %d characters long, at most %v", utf8.RuneCountInString(s), mx)
		}
		if sc["format"] == "date-time" {
			if _, err := time.Parse(time.RFC3339, s); err != nil {
				add("%q is not a date-time", s)
			}
		}
		if p, ok := sc["pattern"].(string); ok && !regexp.MustCompile(p).MatchString(s) {
			add("does not match %s", p)
		}
	case "integer":
		f, ok := v.(float64)
		if !ok || f != float64(int64(f)) {
			add("must be an integer")
			return
		}
		switch sc["format"] {
		case "int32":
			if f < math.MinInt32 || f > math.MaxInt32 {
				add("%v does not fit int32", f)
			}
		}
		if mn, ok := num(sc["minimum"]); ok && f < mn {
			add("%v is below the minimum %v", f, mn)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			add("must be a boolean")
		}
	}
}

func num(v any) (float64, bool) { f, ok := v.(float64); return f, ok }

// invalid answers 422 like the API server does for an object that breaks its schema.
func invalid(w http.ResponseWriter, errs []string) {
	msg := "Invalid value:"
	for _, e := range errs {
		msg += " " + e + ";"
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(422)
	_ = json.NewEncoder(w).Encode(Object{"kind": "Status", "apiVersion": "v1", "status": "Failure", "code": 422, "reason": "Invalid", "message": msg})
}

// EditStatusSchema changes the schema of plural while the server runs.
func (s *Server) EditStatusSchema(plural string, f func(Object)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s.schemas[plural])
}
