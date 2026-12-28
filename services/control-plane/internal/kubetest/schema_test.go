package kubetest

import (
	"strings"
	"testing"
)

func TestTheSchemaCheckKnowsFormatsAndListMapKeys(t *testing.T) {
	list := map[string]any{"type": "array", "x-kubernetes-list-type": "map", "x-kubernetes-list-map-keys": []any{"type"},
		"items": map[string]any{"type": "object", "properties": map[string]any{
			"type": map[string]any{"type": "string"},
			"at":   map[string]any{"type": "string", "format": "date-time"},
			"n":    map[string]any{"type": "integer", "format": "int32"},
		}}}
	for _, c := range []struct {
		name string
		v    any
		want string // "" is valid
	}{
		{"valid", []any{map[string]any{"type": "A", "at": "2026-12-28T00:00:00Z", "n": 5.0}}, ""},
		{"duplicate key", []any{map[string]any{"type": "A"}, map[string]any{"type": "A"}}, "repeats the key"},
		{"missing key", []any{map[string]any{"at": "2026-12-28T00:00:00Z"}}, "list-map key"},
		{"bad date", []any{map[string]any{"type": "A", "at": "yesterday"}}, "not a date-time"},
		{"int32 range", []any{map[string]any{"type": "A", "n": 3e9}}, "int32"},
	} {
		var errs []string
		checkSchema(list, c.v, "status.conditions", &errs)
		got := strings.Join(errs, "; ")
		if (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
