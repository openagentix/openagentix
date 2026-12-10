package main

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const auditKeyCanary = "canary-audit-key-0123456789abcdef0123456789abcdef"

// startGate runs the gate with env additions, sends one request as a key caller with user id kourier:k, and returns
// the audit output, the process log and the error of run (when it returned early).
func startGate(t *testing.T, extra map[string]string) (audit, log string, runErr error) {
	t.Helper()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "{}") }))
	defer up.Close()
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "rules.json"), []byte(`{"callers":[{"name":"k","key":true,"agents":["kagent/assistant"],"userId":{"fixed":"kourier:k"}}]}`), 0o600)
	os.Mkdir(filepath.Join(dir, "keys"), 0o700)
	h := sha256.Sum256([]byte("the-key"))
	os.WriteFile(filepath.Join(dir, "keys", "k"), []byte(hex.EncodeToString(h[:])), 0o600)
	env := map[string]string{
		"A2A_GATE_UPSTREAM": up.URL, "A2A_GATE_RULES": filepath.Join(dir, "rules.json"), "A2A_GATE_KEYS_DIR": filepath.Join(dir, "keys"),
		"A2A_GATE_ADDR": "127.0.0.1:0",
	}
	for k, v := range extra {
		env[k] = strings.ReplaceAll(v, "$DIR", dir)
	}
	var out, errb syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, func(k string) string { return env[k] }, deps{Stdout: &out, Log: slog.New(slog.NewJSONHandler(&errb, nil)), OnListen: func(a string) { addr <- a }, Reviewer: noReviewer{}})
	}()
	select {
	case a := <-addr:
		req, _ := http.NewRequest("POST", "http://"+a+"/agents/kagent/assistant", strings.NewReader(`{"method":"SendMessage","params":{"message":{"contextId":"c1"}}}`))
		req.Header.Set("Authorization", "Bearer the-key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("%v %v", resp, err)
		}
		resp.Body.Close()
		out.waitFor(t, `"audit"`)
		cancel()
		<-done
		return out.String(), errb.String(), nil
	case err := <-done:
		return out.String(), errb.String(), err
	case <-time.After(3 * time.Second):
		t.Fatal("did not start")
	}
	return
}

func TestTwoProcessesWithOneKeyFileWriteOneUserID(t *testing.T) {
	kf := filepath.Join(t.TempDir(), "audit-key")
	os.WriteFile(kf, []byte(auditKeyCanary), 0o600)
	a1, _, err1 := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_FILE": kf})
	a2, _, err2 := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_FILE": kf})
	if err1 != nil || err2 != nil {
		t.Fatal(err1, err2)
	}
	id := func(s string) string {
		i := strings.Index(s, `"user_id":"`)
		if i < 0 {
			t.Fatalf("no user_id in %s", s)
		}
		return strings.SplitN(s[i+len(`"user_id":"`):], `"`, 2)[0]
	}
	if id(a1) != id(a2) || !strings.HasPrefix(id(a1), "h:") || len(id(a1)) != 18 {
		t.Errorf("user ids differ or have the wrong shape: %q %q", id(a1), id(a2))
	}
	if !strings.Contains(a1, `"user_key":"`) || strings.Contains(a1, `"user_key":"ephemeral"`) {
		t.Errorf("audit line has no key id:\n%s", a1)
	}
}

func TestKeyNeverAppearsInAuditOrLog(t *testing.T) {
	kf := filepath.Join(t.TempDir(), "audit-key")
	os.WriteFile(kf, []byte(auditKeyCanary), 0o600)
	audit, log, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_FILE": kf})
	if err != nil {
		t.Fatal(err)
	}
	m := hmac.New(sha256.New, []byte(auditKeyCanary))
	m.Write([]byte("openagentix.io/a2a-gate/audit-user-id/v1"))
	sub := m.Sum(nil)
	for _, s := range []string{audit, log} {
		if strings.Contains(s, hex.EncodeToString(sub)) || strings.Contains(s, string(sub)) {
			t.Errorf("output holds the derived subkey:\n%s", s)
		}
		if strings.Contains(s, auditKeyCanary) || strings.Contains(s, auditKeyCanary[:12]) || strings.Contains(s, "kourier:k") {
			t.Errorf("output holds the key or the raw user id:\n%s", s)
		}
	}
	if !strings.Contains(log, "audit_key_id") {
		t.Errorf("start-up line has no key id:\n%s", log)
	}
}

func TestShortKeyFileRefusesToStart(t *testing.T) {
	kf := filepath.Join(t.TempDir(), "audit-key")
	os.WriteFile(kf, []byte("short-canary"), 0o600)
	_, log, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_FILE": kf})
	if err == nil {
		t.Fatal("a short key file must stop the gate")
	}
	if strings.Contains(err.Error(), "short-canary") || strings.Contains(log, "short-canary") {
		t.Errorf("the key text is in %v / %s", err, log)
	}
}

func TestMissingKeyFileFallsBackAndSaysSo(t *testing.T) {
	audit, log, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_FILE": "$DIR/nope/audit-key"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log, `"level":"WARN"`) || !strings.Contains(log, "ephemeral") {
		t.Errorf("no warning in the log:\n%s", log)
	}
	if !strings.Contains(audit, `"user_key":"ephemeral"`) {
		t.Errorf("audit line does not say the hash cannot be joined:\n%s", audit)
	}
}

func TestNoKeyFileSettingFallsBackToo(t *testing.T) {
	audit, _, err := startGate(t, nil)
	if err != nil || !strings.Contains(audit, `"user_key":"ephemeral"`) {
		t.Errorf("%v\n%s", err, audit)
	}
}

func TestRawModeNeedsNoKey(t *testing.T) {
	audit, _, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_USER_ID": "raw", "A2A_GATE_AUDIT_KEY_FILE": "$DIR/nope"})
	if err != nil || !strings.Contains(audit, `"user_id":"kourier:k"`) || strings.Contains(audit, "user_key") {
		t.Errorf("%v\n%s", err, audit)
	}
}

func TestUnreadableKeyFileRefusesToStart(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read a mode 0000 file")
	}
	kf := filepath.Join(t.TempDir(), "audit-key")
	os.WriteFile(kf, []byte(auditKeyCanary), 0o600)
	if err := os.Chmod(kf, 0); err != nil {
		t.Fatal(err)
	}
	_, log, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_FILE": kf})
	if err == nil {
		t.Fatal("an unreadable key file must stop the gate, not fall back")
	}
	if strings.Contains(err.Error(), auditKeyCanary) || strings.Contains(log, auditKeyCanary) {
		t.Errorf("key text in %v / %s", err, log)
	}
}

func TestRequiredKeyRefusesWhenFileIsMissing(t *testing.T) {
	for name, env := range map[string]map[string]string{
		"missing file": {"A2A_GATE_AUDIT_KEY_FILE": "$DIR/nope/audit-key", "A2A_GATE_AUDIT_KEY_REQUIRED": "true"},
		"no setting":   {"A2A_GATE_AUDIT_KEY_REQUIRED": "true"},
	} {
		_, _, err := startGate(t, env)
		if err == nil || !strings.Contains(err.Error(), "A2A_GATE_AUDIT_KEY_REQUIRED") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestRequiredKeyStartsWithAGoodFileAndIgnoresRaw(t *testing.T) {
	kf := filepath.Join(t.TempDir(), "audit-key")
	os.WriteFile(kf, []byte(auditKeyCanary), 0o600)
	if audit, _, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_FILE": kf, "A2A_GATE_AUDIT_KEY_REQUIRED": "true"}); err != nil || strings.Contains(audit, "ephemeral") {
		t.Errorf("%v\n%s", err, audit)
	}
	// the key also keys the conversation ids, so raw audit mode needs it too
	if _, _, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_USER_ID": "raw", "A2A_GATE_AUDIT_KEY_REQUIRED": "true"}); err == nil {
		t.Errorf("raw mode without a key file must refuse to start when the key is required")
	}
	if _, _, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_USER_ID": "raw", "A2A_GATE_AUDIT_KEY_FILE": kf, "A2A_GATE_AUDIT_KEY_REQUIRED": "true"}); err != nil {
		t.Errorf("raw mode with a key file starts: %v", err)
	}
}

func TestRefusalNamesTheSecretAndTheCommand(t *testing.T) {
	_, _, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_REQUIRED": "true"})
	if err == nil {
		t.Fatal("must refuse")
	}
	for _, want := range []string{"a2a-gate-audit-key", "kubectl create secret generic", "--from-file=key=<(openssl rand -hex 32)", "requireKey"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
}

func TestRefusalNamesTheSecretFromTheConfiguration(t *testing.T) {
	_, _, err := startGate(t, map[string]string{"A2A_GATE_AUDIT_KEY_REQUIRED": "true", "A2A_GATE_AUDIT_KEY_SECRET": "my-key-secret", "A2A_GATE_NAMESPACE": "my-gate-ns"})
	if err == nil {
		t.Fatal("must refuse")
	}
	for _, want := range []string{"kubectl create secret generic my-key-secret -n my-gate-ns --from-file=key=<(openssl rand -hex 32)"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "a2a-gate-audit-key") {
		t.Errorf("the default name is hard-coded: %v", err)
	}
}
