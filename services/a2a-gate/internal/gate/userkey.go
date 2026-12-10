package gate

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// ADR 0006, Amendment 2 (issue #335). The audit line holds a keyed hash of the user id. The key is one file shared by
// every gate replica, so one user has one hash on every replica and across restarts. Two labels keep the uses apart: the
// hash key and the key id are both derived from the file with HMAC-SHA-256, so neither shows the file content.
const (
	userHashLabel = "openagentix.io/a2a-gate/audit-user-id/v1"
	keyIDLabel    = "openagentix.io/a2a-gate/audit-key-id/v1"
	// convLabel keys the derivation of conversation and task ids (conversation.go). It is a third label on the same file:
	// the gate has one shared key and every use of it has its own derived key.
	convLabel = "openagentix.io/a2a-gate/conversation-id/v1"
	// MinUserKeyBytes is the shortest key file the gate accepts (after the trailing white space is cut).
	MinUserKeyBytes = 32
	// EphemeralKeyID is the key id written when the gate has no key file and made a random key for this process.
	EphemeralKeyID = "ephemeral"
)

// UserKey hashes user ids for the audit line. It holds a derived key, never the file content.
type UserKey struct {
	sub       []byte
	conv      []byte
	id        string
	ephemeral bool
}

func derive(key []byte, label string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(label))
	return m.Sum(nil)
}

// NewUserKey builds a key from the content of a key file. Trailing white space is cut; fewer than MinUserKeyBytes is an
// error that does not repeat the content.
func NewUserKey(material []byte) (*UserKey, error) {
	m := bytes.TrimRight(material, " \t\r\n")
	if len(m) < MinUserKeyBytes {
		return nil, fmt.Errorf("audit key has %d bytes, need at least %d", len(m), MinUserKeyBytes)
	}
	return &UserKey{sub: derive(m, userHashLabel), conv: derive(m, convLabel), id: hex.EncodeToString(derive(m, keyIDLabel))[:8]}, nil
}

// LoadUserKey reads a key file. A missing file returns an error that satisfies errors.Is(err, fs.ErrNotExist).
func LoadUserKey(path string) (*UserKey, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return NewUserKey(b)
}

// EphemeralUserKey is a random key for this process only: hashes cannot be joined with those of another process.
func EphemeralUserKey() *UserKey {
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		panic(errors.New("no random source: " + err.Error()))
	}
	return &UserKey{sub: derive(k, userHashLabel), conv: derive(k, convLabel), id: EphemeralKeyID, ephemeral: true}
}

// ID is the short, non-secret name of the key (8 hex digits of an HMAC under a different label), or "ephemeral".
func (k *UserKey) ID() string { return k.id }

// Ephemeral reports whether the key was made for this process only.
func (k *UserKey) Ephemeral() bool { return k.ephemeral }

// Hash is "h:" and 16 hex digits of HMAC-SHA-256(key, id); empty for an empty id.
func (k *UserKey) Hash(id string) string {
	if id == "" {
		return ""
	}
	m := hmac.New(sha256.New, k.sub)
	m.Write([]byte(id))
	return "h:" + hex.EncodeToString(m.Sum(nil))[:16]
}

// String, GoString and Format are on the value, not the pointer, so a dereferenced UserKey (or a struct that holds one by value)
// printed with any verb shows the key id only, never the derived key.
func (k UserKey) String() string             { return "UserKey(" + k.id + ")" }
func (k UserKey) GoString() string           { return k.String() }
func (k UserKey) Format(f fmt.State, _ rune) { _, _ = io.WriteString(f, k.String()) }
