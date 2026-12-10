package gate

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Two different 64-character test keys, built at run time so no key-shaped literal sits in the file.
var (
	keyA = strings.Repeat("0123456789abcdef", 4)
	keyB = strings.Repeat("fedcba9876543210", 4)
)

func mustKey(t *testing.T, m string) *UserKey {
	t.Helper()
	k, err := NewUserKey([]byte(m))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSameKeySameHashOnEveryReplica(t *testing.T) {
	a, b := mustKey(t, keyA), mustKey(t, keyA)
	if a.Hash("telegram:42") != b.Hash("telegram:42") {
		t.Fatal("two instances with one key must give one hash")
	}
	if a.ID() != b.ID() {
		t.Fatal("two instances with one key must give one key id")
	}
	if a.Hash("telegram:42") == a.Hash("telegram:43") {
		t.Fatal("different users must differ")
	}
}

func TestDifferentKeyDifferentHash(t *testing.T) {
	a, b := mustKey(t, keyA), mustKey(t, keyB)
	if a.Hash("telegram:42") == b.Hash("telegram:42") {
		t.Fatal("a different key must give a different hash")
	}
	if a.ID() == b.ID() {
		t.Fatal("a different key must give a different key id")
	}
}

func TestHashFormatIsLongerAndKeyIDIsShort(t *testing.T) {
	k := mustKey(t, keyA)
	if !regexp.MustCompile(`^h:[0-9a-f]{16}$`).MatchString(k.Hash("u")) {
		t.Errorf("hash = %q", k.Hash("u"))
	}
	if !regexp.MustCompile(`^[0-9a-f]{8}$`).MatchString(k.ID()) {
		t.Errorf("id = %q", k.ID())
	}
	if k.Hash("") != "" {
		t.Error("an empty user id has no hash")
	}
}

func TestKeyIDAndHashAreNotPlainDigestsOfTheKey(t *testing.T) {
	k := mustKey(t, keyA)
	plain := sha256.Sum256([]byte(keyA))
	if k.ID() == hex.EncodeToString(plain[:])[:8] {
		t.Error("the key id must not be a plain SHA-256 of the key")
	}
	both := sha256.Sum256([]byte(keyA + "u"))
	if k.Hash("u") == "h:"+hex.EncodeToString(both[:])[:16] {
		t.Error("the hash must be keyed (HMAC), not a SHA-256 of key and id")
	}
}

func TestPrintingAKeyNeverShowsTheSubkey(t *testing.T) {
	k := mustKey(t, keyA)
	sub := hex.EncodeToString(k.sub)
	for name, v := range map[string]any{"pointer": k, "value": *k} {
		for _, f := range []string{"%v", "%+v", "%#v", "%s", "%x", "%d", "%q"} {
			out := fmt.Sprintf(f, v)
			if strings.Contains(out, sub) || strings.Contains(out, keyA) || strings.Contains(strings.ToLower(out), "sub:") {
				t.Errorf("%s %s printed key material: %s", name, f, out)
			}
		}
	}
	if got := fmt.Sprint(*k); got != "UserKey("+k.ID()+")" {
		t.Errorf("value print = %q", got)
	}
}

func TestKeyTrimsTrailingNewlineAndRefusesShortKeys(t *testing.T) {
	if mustKey(t, keyA+"\n").Hash("u") != mustKey(t, keyA).Hash("u") {
		t.Error("a trailing newline must not change the key")
	}
	for _, m := range []string{"", "short", keyA[:31], "\n\n"} {
		if _, err := NewUserKey([]byte(m)); err == nil {
			t.Errorf("%q: want an error", m)
		}
	}
}

func TestEphemeralKeysDifferAndSayWhy(t *testing.T) {
	a, b := EphemeralUserKey(), EphemeralUserKey()
	if a.Hash("u") == b.Hash("u") {
		t.Error("two ephemeral keys must differ")
	}
	if a.ID() != "ephemeral" || !a.Ephemeral() {
		t.Errorf("id = %q", a.ID())
	}
	if mustKey(t, keyA).Ephemeral() {
		t.Error("a loaded key is not ephemeral")
	}
}

func TestLoadUserKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "key")
	if _, err := LoadUserKey(p); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: err = %v, want not-exist", err)
	}
	if err := os.WriteFile(p, []byte("tooshort"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadUserKey(p); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("short file: err = %v", err)
	}
	if err := os.WriteFile(p, []byte(keyA), 0o600); err != nil {
		t.Fatal(err)
	}
	k, err := LoadUserKey(p)
	if err != nil || k.Hash("u") != mustKey(t, keyA).Hash("u") {
		t.Fatalf("%v", err)
	}
}

func TestShortKeyErrorDoesNotEchoTheKey(t *testing.T) {
	_, err := NewUserKey([]byte("secretish-short"))
	if err == nil || strings.Contains(err.Error(), "secretish") {
		t.Errorf("err = %v", err)
	}
}

func TestAuditLineCarriesTheKeyIDNotTheKey(t *testing.T) {
	k := mustKey(t, keyA)
	r := newRig(t, func(o *Options) { o.UserKey = k })
	r.do("POST", agentPath, tokBridge, map[string]string{"X-User-Id": "telegram:424242"}, msg("c1"))
	r.waitLines(1)
	raw := r.audit.String()
	if strings.Contains(raw, keyA) || strings.Contains(raw, "telegram:424242") {
		t.Fatalf("audit output has a secret:\n%s", raw)
	}
	a := r.auditLines()[0]
	if a["user_id"] != k.Hash("telegram:424242") || a["user_key"] != k.ID() {
		t.Errorf("user_id=%v user_key=%v", a["user_id"], a["user_key"])
	}
}

func TestRawModeHasNoKeyID(t *testing.T) {
	r := newRig(t, func(o *Options) { o.AuditUserID = "raw"; o.UserKey = mustKey(t, keyA) })
	r.do("POST", agentPath, tokBridge, map[string]string{"X-User-Id": "telegram:424242"}, msg("c1"))
	r.waitLines(1)
	if _, ok := r.auditLines()[0]["user_key"]; ok {
		t.Error("raw mode must not write user_key")
	}
}

func TestTwoGatesWithOneKeyWriteTheSameUserID(t *testing.T) {
	k1, k2 := mustKey(t, keyA), mustKey(t, keyA)
	r1 := newRig(t, func(o *Options) { o.UserKey = k1 })
	r2 := newRig(t, func(o *Options) { o.UserKey = k2 })
	for _, r := range []*rig{r1, r2} {
		r.do("POST", agentPath, tokBridge, map[string]string{"X-User-Id": "telegram:424242"}, msg("c1"))
		r.waitLines(1)
	}
	if r1.auditLines()[0]["user_id"] != r2.auditLines()[0]["user_id"] {
		t.Fatal("two replicas with one key must write one user_id")
	}
}
