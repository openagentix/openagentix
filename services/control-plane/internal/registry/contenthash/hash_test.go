package contenthash

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

type vector struct {
	Name      string `json:"name"`
	Input     string `json:"input"`
	Canonical string `json:"canonical"`
	Hash      string `json:"hash"`
	Error     string `json:"error"`
}

func loadVectors(t *testing.T) []vector {
	t.Helper()
	b, err := os.ReadFile("testdata/hash-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Prefix  string   `json:"prefix"`
		Vectors []vector `json:"vectors"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.Prefix != Prefix {
		t.Fatalf("prefix in the vectors file %q, in code %q", doc.Prefix, Prefix)
	}
	return doc.Vectors
}

func TestVectorsFileHasAtLeastTwelveAcceptedAndSomeRefused(t *testing.T) {
	ok, refused := 0, 0
	for _, v := range loadVectors(t) {
		if v.Error != "" {
			refused++
		} else {
			ok++
		}
	}
	if ok < 12 || refused < 5 {
		t.Fatalf("vectors: %d accepted, %d refused", ok, refused)
	}
}

func TestFixedVectors(t *testing.T) {
	for _, v := range loadVectors(t) {
		t.Run(v.Name, func(t *testing.T) {
			canon, hash, err := Canonical([]byte(v.Input))
			if v.Error != "" {
				var e *Error
				if !errors.As(err, &e) || e.Code != v.Error {
					t.Fatalf("want a refusal with code %q, got %v", v.Error, err)
				}
				if hash != "" || canon != "" {
					t.Fatalf("a refused input gave output %q %q", canon, hash)
				}
				if _, err := JSON([]byte(v.Input)); err == nil {
					t.Fatal("JSON accepted an input that Canonical refused")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if canon != v.Canonical {
				t.Fatalf("canonical\n got %s\nwant %s", canon, v.Canonical)
			}
			if hash != v.Hash {
				t.Fatalf("hash %s want %s", hash, v.Hash)
			}
			if got, err := JSON([]byte(v.Input)); err != nil || got != v.Hash {
				t.Fatalf("JSON: %s, %v", got, err)
			}
		})
	}
}

// The pairs that the vectors say are the same, and the pairs that must differ.
func TestVectorRelations(t *testing.T) {
	by := map[string]vector{}
	for _, v := range loadVectors(t) {
		by[v.Name] = v
	}
	same := [][]string{
		{"key-order-a", "key-order-b", "whitespace-ignored"},
		{"unicode-raw", "unicode-escaped"},
		{"empty-object", "missing-field"},
	}
	for _, g := range same {
		for _, n := range g[1:] {
			if by[g[0]].Hash != by[n].Hash || by[g[0]].Hash == "" {
				t.Errorf("%s and %s must have the same hash", g[0], n)
			}
		}
	}
	differ := [][]string{
		{"list-order-1", "list-order-2"},
		{"no-normalisation-nfc", "no-normalisation-nfd"},
		{"missing-field", "empty-list", "empty-map", "empty-string"},
	}
	for _, g := range differ {
		seen := map[string]string{}
		for _, n := range g {
			h := by[n].Hash
			if prev, dup := seen[h]; dup {
				t.Errorf("%s and %s must differ", prev, n)
			}
			seen[h] = n
		}
	}
}

func TestRefusalsNotInTheVectorsFile(t *testing.T) {
	cases := map[string]string{
		"invalid-utf8":     "{\"a\":\"\xff\"}",
		"syntax":           `{"a":`,
		"trailing":         `{"a":1} {"b":2}`,
		"trailing-garbage": `{"a":1}x`,
		"empty":            ``,
		"negative-zero":    `{"a":-0}`,
		"nan":              `{"a":NaN}`,
		"top-string":       `"x"`,
		"top-null":         `null`,
		"replacement-raw":  "{\"a\":\"\xef\xbf\xbd\"}",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if h, err := JSON([]byte(in)); err == nil {
				t.Fatalf("accepted, hash %s", h)
			}
		})
	}
}

func TestSpecTypedValueGivesTheSameHashAsItsJSON(t *testing.T) {
	type src struct {
		URL  string `json:"url"`
		Port int32  `json:"port"`
	}
	type spec struct {
		Name string   `json:"name"`
		S    src      `json:"source"`
		T    []string `json:"tools"`
	}
	v := spec{"a<b", src{"https://x/?a=1&b=2", 8080}, []string{"x", "y"}}
	got, err := Spec(v)
	if err != nil {
		t.Fatal(err)
	}
	want, err := JSON([]byte(`{"tools":["x","y"],"source":{"port":8080,"url":"https://x/?a=1&b=2"},"name":"a<b"}`))
	if err != nil || got != want {
		t.Fatalf("%s vs %s (%v)", got, want, err)
	}
	// a nil slice is JSON null, which is refused: it never comes from a stored spec
	if _, err := Spec(spec{T: nil}); err == nil {
		t.Fatal("a null from a nil slice was accepted")
	}
	// a float field is refused
	if _, err := Spec(map[string]any{"n": 1.5}); err == nil {
		t.Fatal("a float was accepted")
	}
	// an integral float64 prints as a plain integer, and so counts as one (a decoded map[string]any holds float64)
	if _, err := Spec(map[string]any{"n": float64(8080)}); err != nil {
		t.Fatalf("an integral float64: %v", err)
	}
	if _, err := Spec(map[string]any{"n": float64(1 << 60)}); err == nil {
		t.Fatal("a number past 2^53 was accepted")
	}
}

// Our own escaper must equal Go's encoding/json for every character the spec names, so that the chart (Helm's toJson is
// Go) and this code agree. It is written by hand so that a later Go release cannot change a hash (Go 1.22 changed \b and \f).
func TestEscaperEqualsGoEncodingJSONForEveryCodePoint(t *testing.T) {
	for r := rune(0); r <= 0x10FFFF; r++ {
		if r > 0xFFFF && r%7 != 0 { // every code point of the BMP, every seventh above it
			continue
		}
		if r >= 0xD800 && r <= 0xDFFF || r == utf8.RuneError {
			continue
		}
		s := string(r)
		var want strings.Builder
		b, _ := json.Marshal(s)
		want.Write(b)
		if got := quote(s); got != want.String() {
			t.Fatalf("U+%04X: got %s want %s", r, got, want.String())
		}
	}
}

func randValue(r *rand.Rand, depth int) any {
	n := r.Intn(6)
	if depth > 3 && n > 3 {
		n = r.Intn(3)
	}
	switch n {
	case 0:
		return float64(r.Intn(100000))
	case 1:
		return fmt.Sprintf("s%d<&>\u2028é", r.Intn(1000))
	case 2:
		return r.Intn(2) == 0
	case 3:
		l := r.Intn(4)
		a := make([]any, l)
		for i := range a {
			a[i] = randValue(r, depth+1)
		}
		return a
	default:
		m := map[string]any{}
		for i, l := 0, r.Intn(5); i < l; i++ {
			m[fmt.Sprintf("k%d", r.Intn(20))] = randValue(r, depth+1)
		}
		return m
	}
}

// writes the value as JSON text with the keys of every object in a random order
func shuffledJSON(r *rand.Rand, v any) string {
	switch x := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		r.Shuffle(len(keys), func(i, j int) { keys[i], keys[j] = keys[j], keys[i] })
		parts := make([]string, len(keys))
		for i, k := range keys {
			kb, _ := json.Marshal(k)
			parts[i] = string(kb) + ":" + shuffledJSON(r, x[k])
		}
		return "{" + strings.Join(parts, ",") + "}"
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = shuffledJSON(r, e)
		}
		return "[" + strings.Join(parts, ",") + "]"
	default:
		b, _ := json.Marshal(x)
		return string(b)
	}
}

func TestPropertyKeyOrderDoesNotChangeTheHash(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for i := 0; i < 300; i++ {
		v := map[string]any{"root": randValue(r, 0), "z": randValue(r, 0), "a": randValue(r, 0)}
		first, err := JSON([]byte(shuffledJSON(r, v)))
		if err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 4; j++ {
			again, err := JSON([]byte(shuffledJSON(r, v)))
			if err != nil || again != first {
				t.Fatalf("round %d: key order changed the hash (%v)", i, err)
			}
		}
	}
}

// every leaf, key and list position is changed once; the hash must change each time
func TestPropertyAnySingleChangeChangesTheHash(t *testing.T) {
	r := rand.New(rand.NewSource(11))
	for i := 0; i < 100; i++ {
		v := map[string]any{"root": randValue(r, 0), "z": randValue(r, 0), "a": randValue(r, 0)}
		base, err := Spec(v)
		if err != nil {
			t.Fatal(err)
		}
		changes := 0
		walkChanges(v, func(mutated any) {
			changes++
			h, err := Spec(mutated)
			if err != nil {
				t.Fatalf("mutation not hashable: %v", err)
			}
			if h == base {
				b, _ := json.Marshal(mutated)
				t.Fatalf("a change did not change the hash: %s", b)
			}
		})
		if changes == 0 {
			t.Fatal("no change tried")
		}
	}
}

func deepCopy(v any) any {
	b, _ := json.Marshal(v)
	var out any
	_ = json.Unmarshal(b, &out)
	return out
}

// walkChanges calls fn with a copy of root in which exactly one thing differs: a leaf value, a key name, an added key or a dropped element.
func walkChanges(root any, fn func(any)) {
	var paths [][]any
	var collect func(v any, p []any)
	collect = func(v any, p []any) {
		paths = append(paths, append([]any(nil), p...))
		switch x := v.(type) {
		case map[string]any:
			for k, e := range x {
				collect(e, append(p, k))
			}
		case []any:
			for i, e := range x {
				collect(e, append(p, i))
			}
		}
	}
	collect(root, nil)
	for _, p := range paths {
		for _, mode := range []string{"replace", "append"} {
			c := deepCopy(root)
			if apply(&c, p, mode) {
				fn(c)
			}
		}
	}
}

// apply changes the value at path p; it reports false when the mode does not fit that value
func apply(root *any, p []any, mode string) bool {
	slot := root
	var parentMap map[string]any
	var parentKey string
	var parentList []any
	var parentIdx = -1
	for _, step := range p {
		switch s := step.(type) {
		case string:
			m := (*slot).(map[string]any)
			parentMap, parentKey, parentList, parentIdx = m, s, nil, -1
			v := m[s]
			slot = &v
		case int:
			l := (*slot).([]any)
			parentList, parentIdx, parentMap = l, s, nil
			slot = &l[s]
		}
	}
	cur := *slot
	switch mode {
	case "replace":
		var nv any
		switch x := cur.(type) {
		case float64:
			nv = x + 1
		case string:
			nv = x + "x"
		case bool:
			nv = !x
		case []any:
			if len(x) == 0 {
				nv = []any{"added"}
			} else {
				nv = x[:len(x)-1]
			}
		case map[string]any:
			if len(x) == 0 {
				nv = map[string]any{"added": "1"}
			} else {
				var ks []string
				for k := range x {
					ks = append(ks, k)
				}
				sort.Strings(ks)
				n := map[string]any{}
				for k, v := range x {
					if k == ks[0] {
						n[k+"-renamed"] = v
					} else {
						n[k] = v
					}
				}
				nv = n
			}
		}
		if parentMap != nil {
			parentMap[parentKey] = nv
		} else if parentIdx >= 0 {
			parentList[parentIdx] = nv
		} else {
			*root = nv
		}
		return true
	case "append":
		switch x := cur.(type) {
		case map[string]any:
			x["extra-key"] = "v"
			return true
		}
	}
	return false
}

func nested(depth int) string {
	// the top-level object is depth 1
	return strings.Repeat(`{"a":`, depth-1) + `{}` + strings.Repeat(`}`, depth-1)
}

func TestNestingOf64IsAcceptedAndOf65IsRefused(t *testing.T) {
	if _, err := JSON([]byte(nested(64))); err != nil {
		t.Fatalf("64: %v", err)
	}
	var e *Error
	if _, err := JSON([]byte(nested(65))); !errors.As(err, &e) || e.Code != CodeDepth {
		t.Fatalf("65: %v", err)
	}
	// the same for lists
	list := func(d int) string { return `{"a":` + strings.Repeat("[", d-1) + strings.Repeat("]", d-1) + `}` }
	if _, err := JSON([]byte(list(64))); err != nil {
		t.Fatalf("lists 64: %v", err)
	}
	if _, err := JSON([]byte(list(65))); !errors.As(err, &e) || e.Code != CodeDepth {
		t.Fatalf("lists 65: %v", err)
	}
}

func TestReplacementCharacterInAKeyIsRefused(t *testing.T) {
	for _, in := range []string{"{\"a\ufffdb\":1}", `{"a\ufffdb":1}`, `{"a\ud800b":1}`} {
		var e *Error
		if _, err := JSON([]byte(in)); !errors.As(err, &e) || e.Code != CodeReplacement {
			t.Errorf("%s: %v", in, err)
		}
	}
	if _, err := JSON([]byte(`{"ab":"\ufffd"}`)); err == nil {
		t.Error("a value with U+FFFD must be refused too")
	}
}
