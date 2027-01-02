// Package contenthash is the content hash of a registry version, spec v1 (ADR 0033, "The hash").
//
// It holds no cluster access and no upstream vocabulary, and imports only the standard library, so that the command
// that hashes a file in a Git repository and the chart's tests can use the same rules and the same fixed vectors
// (testdata/hash-vectors.json).
//
// The rules, in the stricter reading where the ADR is open (see Error codes):
//   - input: the text Prefix, one newline byte, then the canonical JSON of the version object's spec;
//   - canonical JSON: object keys sorted by their UTF-8 bytes, no white space outside strings, lists in stored order,
//     strings as stored (no Unicode normalisation) escaped as Go's encoding/json escapes them, written by hand here so a
//     later Go release cannot change a hash;
//   - numbers: integers only, written in plain decimal, with an absolute value below 2^53; a float, an exponent, "-0"
//     and a number past the limit are refused whatever their value;
//   - refused as well: null at any depth, a duplicate key, text that is not valid UTF-8, the character U+FFFD (Go turns
//     a lone surrogate into it silently), and a top level that is not an object;
//   - output: "sha256:" and 64 lower-case hex characters.
package contenthash

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Prefix is the first line of the hashed text. A new API version of a version kind, or a new field whose absence has a
// meaning, is a new prefix: never a change of v1.
const Prefix = "openagentix.io/registry-hash/v1"

const maxInteger = 1 << 53

// Error codes. They are stable: the vectors file names them.
const (
	CodeFloat       = "float"
	CodeRange       = "range"
	CodeNull        = "null"
	CodeDuplicate   = "duplicate-key"
	CodeUTF8        = "invalid-utf8"
	CodeReplacement = "replacement-char"
	CodeNotObject   = "not-object"
	CodeSyntax      = "syntax"
	CodeDepth       = "depth"
)

const maxDepth = 64

// Error is a refusal. The input is not hashed.
type Error struct {
	Code string
	Msg  string
}

func (e *Error) Error() string { return "content hash: " + e.Code + ": " + e.Msg }

func refuse(code, format string, a ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, a...)}
}

// JSON hashes a spec given as JSON text.
func JSON(spec []byte) (string, error) {
	_, h, err := Canonical(spec)
	return h, err
}

// Spec hashes a value that encoding/json can write as an object: a struct, or a map decoded from JSON. A number that
// prints as a plain integer is an integer (a float64 of 8080 prints as 8080), so a map decoded with encoding/json works.
// A nil slice or map prints as null and is refused.
func Spec(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "", refuse(CodeSyntax, "%v", err)
	}
	return JSON(b)
}

// Canonical returns the canonical JSON that is hashed, and the hash.
func Canonical(spec []byte) (canonical, hash string, err error) {
	if !utf8.Valid(spec) {
		return "", "", refuse(CodeUTF8, "the spec is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(spec))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return "", "", refuse(CodeSyntax, "%v", err)
	}
	if d, ok := tok.(json.Delim); !ok || d != '{' {
		return "", "", refuse(CodeNotObject, "a spec is a JSON object")
	}
	var sb strings.Builder
	if err := writeObject(&sb, dec, 1); err != nil {
		return "", "", err
	}
	if _, err := dec.Token(); err != io.EOF {
		return "", "", refuse(CodeSyntax, "data after the spec")
	}
	canonical = sb.String()
	sum := sha256.Sum256([]byte(Prefix + "\n" + canonical))
	return canonical, "sha256:" + hex.EncodeToString(sum[:]), nil
}

// writeObject reads the members of an object whose "{" is read, and writes them sorted by key.
func writeObject(sb *strings.Builder, dec *json.Decoder, depth int) error {
	if depth > maxDepth {
		return refuse(CodeDepth, "nested deeper than %d", maxDepth)
	}
	type member struct{ key, value string }
	var members []member
	seen := map[string]bool{}
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return refuse(CodeSyntax, "%v", err)
		}
		key, ok := kt.(string)
		if !ok {
			return refuse(CodeSyntax, "an object key is not a string")
		}
		if seen[key] {
			return refuse(CodeDuplicate, "the key %q is written twice", key)
		}
		seen[key] = true
		if strings.ContainsRune(key, utf8.RuneError) {
			return refuse(CodeReplacement, "a key holds U+FFFD")
		}
		var vb strings.Builder
		if err := writeValue(&vb, dec, depth); err != nil {
			return err
		}
		members = append(members, member{key, vb.String()})
	}
	if _, err := dec.Token(); err != nil { // the closing brace
		return refuse(CodeSyntax, "%v", err)
	}
	sort.Slice(members, func(i, j int) bool { return members[i].key < members[j].key }) // Go compares strings by bytes
	sb.WriteByte('{')
	for i, m := range members {
		if i > 0 {
			sb.WriteByte(',')
		}
		sb.WriteString(quote(m.key))
		sb.WriteByte(':')
		sb.WriteString(m.value)
	}
	sb.WriteByte('}')
	return nil
}

func writeValue(sb *strings.Builder, dec *json.Decoder, depth int) error {
	tok, err := dec.Token()
	if err != nil {
		return refuse(CodeSyntax, "%v", err)
	}
	switch t := tok.(type) {
	case nil:
		return refuse(CodeNull, "null is not allowed: the API server drops it, so a stored spec has none")
	case bool:
		sb.WriteString(strconv.FormatBool(t))
	case string:
		if strings.ContainsRune(t, utf8.RuneError) {
			return refuse(CodeReplacement, "a string holds U+FFFD (or a lone surrogate, which Go turns into it)")
		}
		sb.WriteString(quote(t))
	case json.Number:
		return writeNumber(sb, string(t))
	case json.Delim:
		switch t {
		case '{':
			return writeObject(sb, dec, depth+1)
		case '[':
			if depth+1 > maxDepth {
				return refuse(CodeDepth, "nested deeper than %d", maxDepth)
			}
			sb.WriteByte('[')
			first := true
			for dec.More() {
				if !first {
					sb.WriteByte(',')
				}
				first = false
				if err := writeValue(sb, dec, depth+1); err != nil {
					return err
				}
			}
			if _, err := dec.Token(); err != nil {
				return refuse(CodeSyntax, "%v", err)
			}
			sb.WriteByte(']')
		default:
			return refuse(CodeSyntax, "unexpected %q", t)
		}
	default:
		return refuse(CodeSyntax, "unexpected token %v", tok)
	}
	return nil
}

func writeNumber(sb *strings.Builder, s string) error {
	if strings.ContainsAny(s, ".eE") {
		return refuse(CodeFloat, "%s is not an integer in plain decimal", s)
	}
	if s == "-0" {
		return refuse(CodeFloat, "-0 is not written in plain decimal")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n >= maxInteger || n <= -maxInteger {
		return refuse(CodeRange, "%s is not below 2^53", s)
	}
	sb.WriteString(strconv.FormatInt(n, 10))
	return nil
}

const hexDigits = "0123456789abcdef"

// quote writes a string as Go's encoding/json does with HTML escaping on: \" \\ \n \r \t \b \f, \u00xx (lower case) for the
// other controls, \u003c \u003e \u0026 for < > &, \u2028 and \u2029, everything else as it is.
func quote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r < 0x20 || r == '<' || r == '>' || r == '&':
			b.WriteString(`\u00`)
			b.WriteByte(hexDigits[(r>>4)&0xf])
			b.WriteByte(hexDigits[r&0xf])
		case r == 0x2028:
			b.WriteString(`\u2028`)
		case r == 0x2029:
			b.WriteString(`\u2029`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
