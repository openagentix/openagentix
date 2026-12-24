package harness

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Without a gate token the harness calls the runtime's controller: the user is in one identity token, not in X-User-Id (ADR 0006 Amendment 6).
func TestDirectCallNamesTheUserInAnIdentityToken(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t","status":{"state":"TASK_STATE_COMPLETED"}}}}`))
	}))
	defer srv.Close()
	if _, err := sendMessage(context.Background(), srv.Client(), srv.URL, "eval:harness", "", "hi"); err != nil {
		t.Fatal(err)
	}
	if v := got.Values("X-User-Id"); len(v) != 0 {
		t.Fatalf("X-User-Id = %v", v)
	}
	parts := strings.Split(strings.TrimPrefix(got.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 || parts[2] != "" {
		t.Fatalf("Authorization = %q", got.Get("Authorization"))
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct{ Iss, Sub string }
	if json.Unmarshal(raw, &c) != nil || c.Iss != "openagentix" || c.Sub != "eval:harness" {
		t.Fatalf("claims %s", raw)
	}
}

// With a gate token the gate takes the caller from the token and the user from X-User-Id.
func TestGateCallKeepsTheUserHeader(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"task":{"id":"t","status":{"state":"TASK_STATE_COMPLETED"}}}}`))
	}))
	defer srv.Close()
	if _, err := sendMessage(context.Background(), srv.Client(), srv.URL, "eval:harness", "gate-token", "hi"); err != nil {
		t.Fatal(err)
	}
	if got.Get("X-User-Id") != "eval:harness" || got.Get("Authorization") != "Bearer gate-token" {
		t.Fatalf("headers %v", got)
	}
}
