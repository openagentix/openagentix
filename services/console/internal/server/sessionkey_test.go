package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openagentix/openagentix/services/console/internal/builtin"
	"github.com/openagentix/openagentix/services/console/internal/playground"
)

type nopSender struct{}

func (nopSender) Send(context.Context, playground.Request) (playground.Reply, error) {
	return playground.Reply{}, nil
}

// the token files of the tests: a test value built here, long enough for the console
func tok(s string) string { return strings.Repeat(s, 20) }

func tokenFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	writeToken(t, p, content)
	return p
}

// writeToken writes a new content and moves the modification time on, so the console sees the change even when the size is equal.
var tick = time.Now()

func writeToken(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tick = tick.Add(2 * time.Second)
	_ = os.Chtimes(p, tick, tick)
}

func suffix(s *Server, bearer string) string {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+bearer)
	return s.userSuffix(r, &call{})
}

// replica is one console process that reads the token file at path.
func replica(path string, logs *bytes.Buffer) *Server {
	ta := &builtin.TokenAuth{Path: path, MinLen: 32}
	return New(Options{Log: slog.New(slog.NewJSONHandler(logs, nil)), Playground: nopSender{}, Authenticator: ta, SessionKey: ta.PlaygroundKey})
}

func TestUserIDSameTokenFileSameIDOnEveryReplica(t *testing.T) {
	var l1, l2, l3 bytes.Buffer
	p := tokenFile(t, tok("a1"))
	a, b := replica(p, &l1), replica(p, &l2)
	x := suffix(a, tok("a1"))
	if x != suffix(b, tok("a1")) {
		t.Fatal("two replicas with one token file give one token two ids")
	}
	if len(x) != 16 {
		t.Fatalf("the id has %d characters, want 16 as before", len(x))
	}
	if x != suffix(a, "  "+tok("a1")+" ") {
		t.Fatal("spaces around the token changed the id")
	}
	// a restart: a new process on the same file gives the same id (before, a restart changed it)
	if c := replica(p, &l3); suffix(c, tok("a1")) != x {
		t.Fatal("the id changed across a restart")
	}
}

func TestUserIDDifferentTokensDifferentIDs(t *testing.T) {
	var l bytes.Buffer
	a := replica(tokenFile(t, tok("a1")), &l)
	b := replica(tokenFile(t, tok("b2")), &l)
	if suffix(a, tok("a1")) == suffix(b, tok("b2")) {
		t.Fatal("two tokens gave one id")
	}
	if suffix(a, tok("a1")) == suffix(a, tok("b2")) {
		t.Fatal("one replica gave two tokens one id")
	}
}

func TestUserIDChangesWhenTheTokenFileIsRotated(t *testing.T) {
	var l1, l2 bytes.Buffer
	p := tokenFile(t, tok("a1"))
	a, b := replica(p, &l1), replica(p, &l2)
	before := suffix(a, tok("a1"))
	writeToken(t, p, tok("c3"))
	after := suffix(a, tok("c3"))
	if after == before {
		t.Fatal("a rotated token gave the old id")
	}
	if after != suffix(b, tok("c3")) {
		t.Fatal("the two replicas disagree after the rotation")
	}
	// the key is not the one of the old token: the old token no longer maps to the same id as before under the new file
	if suffix(a, tok("a1")) == before {
		t.Fatal("the derived key did not change with the token file")
	}
}

func TestUserIDKeyAndTokenAreNeverLogged(t *testing.T) {
	var l bytes.Buffer
	p := tokenFile(t, tok("a1"))
	ta := &builtin.TokenAuth{Path: p, MinLen: 32}
	s := New(Options{Log: slog.New(slog.NewJSONHandler(&l, nil)), Playground: nopSender{}, Authenticator: ta, SessionKey: ta.PlaygroundKey})
	id := suffix(s, tok("a1"))
	key := hex.EncodeToString(ta.PlaygroundKey())
	for _, bad := range []string{key, tok("a1"), "a1a1a1a1a1a1a1a1"} {
		if strings.Contains(l.String(), bad) {
			t.Fatalf("the log holds secret material: %q", l.String())
		}
	}
	if strings.Contains(id, key[:8]) {
		t.Fatal("the id shows the key")
	}
}

func TestUserIDWithoutATokenFileKeepsAKeyOfTheProcess(t *testing.T) {
	var l bytes.Buffer
	a := New(Options{Log: slog.New(slog.NewJSONHandler(&l, nil)), Playground: nopSender{}})
	b := New(Options{Log: slog.New(slog.NewJSONHandler(&l, nil)), Playground: nopSender{}})
	if suffix(a, "t") != suffix(a, "t") || suffix(a, "t") == suffix(b, "t") {
		t.Fatal("the demo and test key must be stable inside a process and differ between processes")
	}
	// a token file that cannot be read gives no key: the process key is used, no crash
	ta := &builtin.TokenAuth{Path: filepath.Join(t.TempDir(), "missing"), MinLen: 32}
	c := New(Options{Log: slog.New(slog.NewJSONHandler(&l, nil)), Playground: nopSender{}, SessionKey: ta.PlaygroundKey})
	if suffix(c, "t") != suffix(c, "t") {
		t.Fatal("unstable id without a token file")
	}
}
