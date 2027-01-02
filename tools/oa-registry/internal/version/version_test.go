package version

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

type vec struct {
	Name      string `json:"name"`
	Input     string `json:"input"`
	Hash      string `json:"hash"`
	Canonical string `json:"canonical"`
	Error     string `json:"error"`
}

func vectors(t *testing.T) []vec {
	t.Helper()
	b, err := os.ReadFile("testdata/version-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Vectors []vec `json:"vectors"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Vectors) < 10 {
		t.Fatalf("only %d vectors", len(doc.Vectors))
	}
	return doc.Vectors
}

// The vectors were made with an independent implementation (Python), so a shared mistake in the canonical form shows here.
func TestFixedVectors(t *testing.T) {
	for _, v := range vectors(t) {
		t.Run(v.Name, func(t *testing.T) {
			hash, canon, err := Hash([]byte(v.Input))
			if v.Error != "" {
				if err == nil {
					t.Fatalf("want an error with %q, got hash %s", v.Error, hash)
				}
				if !strings.Contains(err.Error(), v.Error) {
					t.Fatalf("error %q does not contain %q", err, v.Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if hash != v.Hash {
				t.Errorf("hash %s, want %s", hash, v.Hash)
			}
			if canon != v.Canonical {
				t.Errorf("canonical %s, want %s", canon, v.Canonical)
			}
		})
	}
}

func TestJSONInputIsReadToo(t *testing.T) {
	var want vec
	for _, v := range vectors(t) {
		if v.Name == "server-remote-html-escape" {
			want = v
		}
	}
	var o any
	if err := yaml.Unmarshal([]byte(want.Input), &o); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(o)
	hash, _, err := Hash(b)
	if err != nil || hash != want.Hash {
		t.Fatalf("%s %v", hash, err)
	}
}

// The field lists of the command are a copy of what the CRDs say. This test reads the CRD files of the repository, so a field added to a CRD and not here fails.
func TestFieldListsMatchTheCRDs(t *testing.T) {
	for kind, file := range map[string]string{"ToolServerVersion": "toolserverversion.yaml", "ToolProfileVersion": "toolprofileversion.yaml"} {
		path := filepath.Join("..", "..", "..", "..", "services", "control-plane", "crd", file)
		b, err := os.ReadFile(path)
		if err != nil {
			t.Skipf("the CRD files are not next to this module (%v): the test runs in the repository", err)
		}
		var crd map[string]any
		if err := yaml.Unmarshal(b, &crd); err != nil {
			t.Fatal(err)
		}
		v := crd["spec"].(map[string]any)["versions"].([]any)[0].(map[string]any)
		spec := v["schema"].(map[string]any)["openAPIV3Schema"].(map[string]any)["properties"].(map[string]any)["spec"].(map[string]any)
		if diff := sameShape(schemas[kind], spec, "spec"); diff != "" {
			t.Errorf("%s: %s", kind, diff)
		}
	}
}

// sameShape compares the names and the kinds of the fields of the command's schema with a CRD schema.
func sameShape(n *node, crd map[string]any, path string) string {
	want := map[string]string{"object": "object", "string": "string", "integer": "int", "boolean": "bool", "array": "array"}[crd["type"].(string)]
	if n.kind != want {
		return path + ": the command says " + n.kind + ", the CRD says " + want
	}
	switch want {
	case "object":
		props, _ := crd["properties"].(map[string]any)
		for k := range props {
			c, ok := n.props[k]
			if !ok {
				return path + "." + k + " is in the CRD and not in the command"
			}
			if d := sameShape(c, props[k].(map[string]any), path+"."+k); d != "" {
				return d
			}
		}
		for k := range n.props {
			if _, ok := props[k]; !ok {
				return path + "." + k + " is in the command and not in the CRD"
			}
		}
	case "array":
		if d := sameShape(n.items, crd["items"].(map[string]any), path+"[]"); d != "" {
			return d
		}
	}
	return ""
}
