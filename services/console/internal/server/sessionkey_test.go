package server

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/console/internal/playground"
)

type nopSender struct{}

func (nopSender) Send(context.Context, playground.Request) (playground.Reply, error) {
	return playground.Reply{}, nil
}

// a test value, built here so that no key-looking literal sits in the file
var goodKey = strings.Repeat("k3y-", 16)

func keyFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func suffix(s *Server, tok string) string {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	return s.userSuffix(r, &call{})
}

func newKeyed(path string, logs *bytes.Buffer) *Server {
	log := slog.New(slog.NewJSONHandler(logs, nil))
	return New(Options{Log: log, Playground: nopSender{}, SessionKey: LoadSessionKey(path, log)})
}

func TestSessionKeyShared(t *testing.T) {
	var l1, l2 bytes.Buffer
	p := keyFile(t, goodKey+"\n")
	a, b := newKeyed(p, &l1), newKeyed(p, &l2)
	if x, y := suffix(a, "tok-one"), suffix(b, "tok-one"); x != y {
		t.Fatalf("two replicas with one key file disagree: %s %s", x, y)
	}
	if suffix(a, "tok-one") == suffix(a, "tok-two") {
		t.Fatal("two tokens gave one id")
	}
	if suffix(a, "tok-one") != suffix(a, "  tok-one ") {
		t.Fatal("spaces around the token changed the id")
	}
	if strings.Contains(l1.String()+l2.String(), goodKey) {
		t.Fatal("the key is in the log")
	}
	if strings.Contains(l1.String(), "differ") {
		t.Fatalf("a keyed server warned about per-process ids: %s", l1.String())
	}
}

func TestSessionKeyMissingOrShortFallsBack(t *testing.T) {
	for name, path := range map[string]string{
		"none":    "",
		"missing": filepath.Join(t.TempDir(), "nope"),
		"empty":   keyFile(t, ""),
		"short":   keyFile(t, "short-key-0123456789\n"),
	} {
		var l1, l2 bytes.Buffer
		a, b := newKeyed(path, &l1), newKeyed(path, &l2)
		if suffix(a, "tok") == suffix(b, "tok") {
			t.Errorf("%s: two processes without a key gave one id", name)
		}
		if suffix(a, "tok") != suffix(a, "tok") {
			t.Errorf("%s: one process changed its id", name)
		}
		if strings.Count(l1.String(), "differ") != 1 {
			t.Errorf("%s: want one warning that ids differ per replica, log: %q", name, l1.String())
		}
		if strings.Contains(l1.String(), "short-key-0123456789") {
			t.Errorf("%s: key content in the log", name)
		}
	}
}

func TestSessionKeyNoWarningWithoutPlayground(t *testing.T) {
	var l bytes.Buffer
	New(Options{Log: slog.New(slog.NewJSONHandler(&l, nil))})
	if strings.Contains(l.String(), "differ") {
		t.Fatalf("warned although the playground is off: %s", l.String())
	}
}
