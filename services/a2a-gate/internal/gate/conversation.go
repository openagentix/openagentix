package gate

// Conversation ids belong to one caller and one user (ADR 0006, Amendment 3).
//
// A conversation id is a UUID: the runtime refuses any other form, and it only continues a conversation that it made itself (a
// message without an id starts one, and the answer carries the id). The gate therefore never makes an id. It keeps the one the
// runtime issued, and shows the client another UUID: the runtime's id enciphered as one 128-bit block with AES, under a key
// derived from the shared key file, the caller and the user id. The same caller and user get the same UUID on every replica, and
// the same one back for the same conversation, so the gate keeps no state and looks nothing up.
//
// A request carries the client's id: the gate deciphers it with the sender's own key and sends the result to the runtime. An id
// that another caller, another user or another key sends is deciphered with the sender's key and gives a value that no
// conversation has, so it never reaches the owner's conversation. An answer carries the runtime's id: the gate enciphers it on
// the way out. The two ids have the same length, so an answer is changed in place as it passes (idrewrite.go) and is never held.
//
// Only the two methods that carry a message are changed. Task ids are not changed; a message that carries one is refused unless
// the caller's rule allows it. Only three levels of a request are decoded (the top, params and message); every other value is kept
// as the bytes it came in. A body that is not the expected shape is refused, never forwarded.

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"strings"
)

const (
	kindContext   = "context-id-permutation"
	reasonContext = "context"
	reasonTask    = "task"
)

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

// block is the AES-128 cipher of one caller and user: its key is HMAC-SHA-256(conversationKey, len-prefixed kind, caller, user
// id), cut to 16 bytes.
func (b *binder) block() cipher.Block {
	m := hmac.New(sha256.New, b.key.conv)
	m.Write(lenPrefixed(kindContext, b.caller, b.user))
	c, err := aes.NewCipher(m.Sum(nil)[:16])
	if err != nil { // a 16-byte key is always valid
		panic(err)
	}
	return c
}

// parseUUID reads the canonical form: 36 characters, hex digits of either case, dashes at 8, 13, 18 and 23.
func parseUUID(s []byte) (u [16]byte, ok bool) {
	if len(s) != 36 {
		return u, false
	}
	j := 0
	for i := 0; i < 36; i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if s[i] != '-' {
				return u, false
			}
			continue
		}
		h := hexVal(s[i])
		if h < 0 {
			return u, false
		}
		if j%2 == 0 {
			u[j/2] = byte(h) << 4
		} else {
			u[j/2] |= byte(h)
		}
		j++
	}
	return u, true
}

func hexVal(c byte) int {
	switch {
	case c >= '0' && c <= '9':
		return int(c - '0')
	case c >= 'a' && c <= 'f':
		return int(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return int(c-'A') + 10
	}
	return -1
}

// putUUID writes the canonical lowercase form into dst, which is 36 bytes long.
func putUUID(dst []byte, u [16]byte) {
	const digits = "0123456789abcdef"
	j := 0
	for i := 0; i < 36; i++ {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			dst[i] = '-'
			continue
		}
		v := u[j/2]
		if j%2 == 0 {
			v >>= 4
		}
		dst[i] = digits[v&0xf]
		j++
	}
}

// runtimeShaped says whether a deciphered value looks like an id a runtime makes: RFC 4122 variant, version 4 or 7. It exists
// for a clear error (an id that is stale or that another sender made is refused here 31 times in 32, and the client can start a
// new conversation). It is not a security check: isolation does not depend on it.
func runtimeShaped(u [16]byte) bool {
	v := u[6] >> 4
	return (v == 4 || v == 7) && u[8]&0xc0 == 0x80
}

// toRuntime turns the id a client sent into the id the runtime holds. It refuses what is not a UUID in the canonical form, and
// what does not decipher to the shape of a runtime id.
func (b *binder) toRuntime(v string) (string, error) {
	u, ok := parseUUID([]byte(v))
	if !ok {
		return "", bindError{reasonContext}
	}
	b.block().Decrypt(u[:], u[:])
	if !runtimeShaped(u) {
		return "", bindError{reasonContext}
	}
	var out [36]byte
	putUUID(out[:], u)
	return string(out[:]), nil
}

// toClient turns the runtime's id into the id the client sees, in place (val is 36 bytes). A value that is not a UUID is left as
// it is and false is returned.
func toClient(blk cipher.Block, val []byte) bool {
	u, ok := parseUUID(val)
	if !ok {
		return false
	}
	blk.Encrypt(u[:], u[:])
	putUUID(val, u)
	return true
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

// rewriteRequest turns the conversation id in a request body into the one the runtime holds. route is routeRPC for the JSON-RPC
// route, else the method of the REST path; method is the JSON-RPC method (the same as route for the REST routes). A method that
// carries no message is returned as it is. clientCtx is the id the client sent and runtimeCtx the one the runtime gets; both are
// empty when the message starts a conversation.
func (b *binder) rewriteRequest(body []byte, route, method string) (out []byte, clientCtx, runtimeCtx string, err error) {
	if !isMessageMethod(method) {
		return body, "", "", nil
	}
	top, err := decodeRaw(body)
	if err != nil {
		return nil, "", "", err
	}
	holder, holderKey, outer := top, "", rawObj(nil)
	if route == routeRPC {
		holderKey, holder, err = top.sub("params")
		if err != nil {
			return nil, "", "", err
		}
		outer = top
	}
	msgKey, msg, err := holder.sub("message")
	if err != nil {
		return nil, "", "", err
	}
	if clientCtx, runtimeCtx, err = b.bindMessage(msg); err != nil {
		return nil, "", "", err
	}
	if err := holder.set(msgKey, msg); err != nil {
		return nil, "", "", err
	}
	if outer != nil {
		if err := outer.set(holderKey, holder); err != nil {
			return nil, "", "", err
		}
	}
	out, err = marshal(top)
	return out, clientCtx, runtimeCtx, err
}

// messageMembers are the members of a message that the gate lets through (names compared without case and underscores). parts and metadata
// are opaque: the gate reads nothing in them. Any other member is refused, so a sender cannot put an object named like part of an answer
// (task, message, history, result) into a message that an agent may echo.
var messageMembers = map[string]bool{
	"messageid": true, "contextid": true, "taskid": true, "role": true, "parts": true, "metadata": true, "extensions": true, "referencetaskids": true,
}

func (b *binder) bindMessage(msg rawObj) (clientCtx, runtimeCtx string, err error) {
	for k := range msg {
		if !messageMembers[norm(k)] {
			return "", "", bindError{reasonContext}
		}
	}
	if !b.allowTaskIDs {
		for _, name := range []string{"taskid", "referencetaskids"} {
			if _, _, found, err := msg.member(name); err != nil {
				return "", "", err
			} else if found {
				return "", "", bindError{reasonTask}
			}
		}
	}
	ck, cv, hasCtx, err := msg.member("contextid")
	if err != nil {
		return "", "", err
	}
	if !hasCtx {
		return "", "", nil // the runtime makes the conversation; its id is changed in the answer
	}
	var s string
	if bytes.Equal(bytes.TrimSpace(cv), []byte("null")) || json.Unmarshal(cv, &s) != nil {
		return "", "", bindError{reasonContext}
	}
	rt, err := b.toRuntime(s)
	if err != nil {
		return "", "", err
	}
	return s, rt, msg.set(ck, rt)
}
