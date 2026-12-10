package gate

// Conversation ids belong to one caller and one user (ADR 0006, Amendment 3).
//
// The gate does not pass the conversation id of a message to the runtime as the client wrote it. It sends "<id>.<tag>", where
// the tag is 24 hex digits of HMAC-SHA-256 over the kind, the caller, the user id and the id, under a key derived from the key
// file that the replicas share. The same caller and user get the same id on every replica, so a conversation continues on any
// replica, and the gate keeps no state and looks nothing up.
//
// Only the request is changed. The answer is not read: the runtime echoes the bound id, the client sends it back, and the
// gate accepts an id that already carries the tag of this caller and user as it is. Any other id is bound. A tag-shaped suffix
// that does not verify for the sender (it came from another key, for instance after a key change) is taken off first, so the id
// does not grow. A message without a conversation id gets a random one from the gate, already bound, so another caller or user
// cannot continue it from the first turn on. Task ids are not bound (the answer would have to be rewritten); a message that
// carries one is refused unless the caller's rule allows it.
//
// Only the two methods that carry a message are rewritten, and only three levels of the body are decoded (the top, params and
// message); every other value is kept as the bytes it came in. A body that is not the expected shape is refused, never forwarded.

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

const (
	tagHex         = 24
	kindContext    = "context"
	reasonContext  = "context"
	reasonTask     = "task"
	generatedIDHex = 32
	// maxClientIDLen is the longest id a client may choose; the bound id (the id, a dot and the tag) is at most maxBoundIDLen.
	maxClientIDLen = 128
	maxBoundIDLen  = maxClientIDLen + 1 + tagHex
)

// contextIDOK is a plain id: what a client may send, or the gate's own bound form of one.
var contextIDOK = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,153}$`)

// tagSuffix is a dot and 24 lowercase hex digits at the end of an id.
var tagSuffix = regexp.MustCompile(`^(.+)\.[0-9a-f]{24}$`)

// bindError is a refusal with the audit reason.
type bindError struct{ reason string }

func (e bindError) Error() string { return "refused: " + e.reason }

type binder struct {
	key          *UserKey
	caller, user string
	allowTaskIDs bool // the caller's rule lets a message carry taskId or referenceTaskIds
}

// lenPrefixed encodes the parts with a 4-byte big-endian length in front of each, so no two inputs run together.
func lenPrefixed(parts ...string) []byte {
	var b bytes.Buffer
	for _, p := range parts {
		var n [4]byte
		binary.BigEndian.PutUint32(n[:], uint32(len(p)))
		b.Write(n[:])
		b.WriteString(p)
	}
	return b.Bytes()
}

// tag is HMAC-SHA-256(conversationKey, len-prefixed kind, caller, user id, id), the first 24 hex digits.
func (b *binder) tag(kind, id string) string {
	m := hmac.New(sha256.New, b.key.conv)
	m.Write(lenPrefixed(kind, b.caller, b.user, id))
	return hex.EncodeToString(m.Sum(nil))[:tagHex]
}

func (b *binder) bind(kind, id string) string { return id + "." + b.tag(kind, id) }

// unbind returns the id without its tag, and whether the tag is the one for this caller and user.
func (b *binder) unbind(kind, s string) (string, bool) {
	i := len(s) - tagHex - 1
	if i < 1 || s[i] != '.' {
		return "", false
	}
	id := s[:i]
	if !hmac.Equal([]byte(s[i+1:]), []byte(b.tag(kind, id))) {
		return "", false
	}
	return id, true
}

// norm is the name of a member with case and underscores ignored: the runtime may read "context_id" and "contextId" alike.
func norm(k string) string { return strings.ToLower(strings.ReplaceAll(k, "_", "")) }

// rawObj is one level of a body: its members, each kept as the bytes it came in.
type rawObj map[string]json.RawMessage

// asciiKeys refuses an object with a member name that is not ASCII. Go's decoder folds some other characters to ASCII letters
// (U+017F to s, U+212A to k), so a runtime written in Go could read as "contextId" a name that the gate does not see as one.
func (m rawObj) asciiKeys() error {
	for k := range m {
		for i := 0; i < len(k); i++ {
			if k[i] >= 0x80 {
				return bindError{reasonContext}
			}
		}
	}
	return nil
}

// member finds the one member whose name is name (ignoring case and underscores). Two spellings in one object are an error: the
// runtime could read the one the gate did not.
func (m rawObj) member(name string) (key string, val json.RawMessage, found bool, err error) {
	for k, v := range m {
		if norm(k) != name {
			continue
		}
		if found {
			return "", nil, false, bindError{reasonContext}
		}
		key, val, found = k, v, true
	}
	return
}

func newID() (string, error) {
	var r [generatedIDHex / 2]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", errors.New("no random source")
	}
	return hex.EncodeToString(r[:]), nil
}

// decodeRaw reads one JSON object, one level deep. A repeated member keeps the last, as the runtime's decoder does.
func decodeRaw(b []byte) (rawObj, error) {
	var m rawObj
	if err := json.Unmarshal(b, &m); err != nil || m == nil {
		return nil, bindError{reasonContext}
	}
	if err := m.asciiKeys(); err != nil {
		return nil, err
	}
	return m, nil
}

// sub finds the member name of m and reads it as an object.
func (m rawObj) sub(name string) (key string, o rawObj, err error) {
	k, v, found, err := m.member(name)
	if err != nil {
		return "", nil, err
	}
	if !found {
		return "", nil, bindError{reasonContext}
	}
	o, err = decodeRaw(v)
	return k, o, err
}

func (m rawObj) set(key string, v any) error {
	b, err := marshal(v)
	if err != nil {
		return err
	}
	m[key] = b
	return nil
}

func marshal(v any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(out.Bytes(), "\n"), nil
}

// isMessageMethod says whether a JSON-RPC method (or the method of a REST path) carries a message.
func isMessageMethod(method string) bool {
	return method == "SendMessage" || method == "SendStreamingMessage"
}

// rewriteRequest binds the conversation id in a request body. route is routeRPC for the JSON-RPC route, else the method of the
// REST path; method is the JSON-RPC method (the same as route for the REST routes). A method that carries no message is
// returned as it is. clientCtx is the id the client sent (the id the gate made, when there was none).
func (b *binder) rewriteRequest(body []byte, route, method string) (out []byte, clientCtx string, err error) {
	if !isMessageMethod(method) {
		return body, "", nil
	}
	top, err := decodeRaw(body)
	if err != nil {
		return nil, "", err
	}
	holder, holderKey, outer := top, "", rawObj(nil)
	if route == routeRPC {
		holderKey, holder, err = top.sub("params")
		if err != nil {
			return nil, "", err
		}
		outer = top
	}
	msgKey, msg, err := holder.sub("message")
	if err != nil {
		return nil, "", err
	}
	if clientCtx, err = b.bindMessage(msg); err != nil {
		return nil, "", err
	}
	if err := holder.set(msgKey, msg); err != nil {
		return nil, "", err
	}
	if outer != nil {
		if err := outer.set(holderKey, holder); err != nil {
			return nil, "", err
		}
	}
	out, err = marshal(top)
	return out, clientCtx, err
}

func (b *binder) bindMessage(msg rawObj) (string, error) {
	if !b.allowTaskIDs {
		for _, name := range []string{"taskid", "referencetaskids"} {
			if _, _, found, err := msg.member(name); err != nil {
				return "", err
			} else if found {
				return "", bindError{reasonTask}
			}
		}
	}
	ck, cv, hasCtx, err := msg.member("contextid")
	if err != nil {
		return "", err
	}
	if !hasCtx {
		id, err := newID()
		if err != nil {
			return "", err
		}
		return id, msg.set("contextId", b.bind(kindContext, id))
	}
	var s string
	if bytes.Equal(bytes.TrimSpace(cv), []byte("null")) || json.Unmarshal(cv, &s) != nil || !contextIDOK.MatchString(s) {
		return "", bindError{reasonContext}
	}
	bound, err := b.boundForm(s)
	if err != nil {
		return "", err
	}
	return s, msg.set(ck, bound)
}

// boundForm is the id to send the runtime for the id a client sent. An id that carries this caller's and user's tag is kept. A
// tag-shaped suffix that does not verify is taken off, one at a time, and the rest is checked the same way; the first id that
// carries a valid tag is kept as it is, and what has no valid tag is bound. So the result always ends with a tag made for the
// sender, and its length does not grow with every change of key.
func (b *binder) boundForm(s string) (string, error) {
	for {
		if _, ok := b.unbind(kindContext, s); ok {
			return s, nil
		}
		m := tagSuffix.FindStringSubmatch(s)
		if m == nil {
			break
		}
		s = m[1]
	}
	if len(s) > maxClientIDLen {
		return "", bindError{reasonContext}
	}
	return b.bind(kindContext, s), nil
}
