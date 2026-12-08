package main

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	readerValue = "console-reader-0123456789abcdef0123456789abcdef"
	callerValue = "Bearer canary-main-4242424242424242424242424242"
)

func writeReader(t *testing.T, v string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestStatsRouteServesTheConsoleAndNobodyElseInEnforceMode(t *testing.T) {
	env := writeAccess(t, `{"mode":"enforce","callers":[{"name":"a","collections":["x"]}]}`, map[string]string{"a": callerValue})
	env["KB_ADMIN_TOKEN"] = "admin-token-0123456789abcdef0123456789abcdef"
	env["KB_STATS_READER_FILE"] = writeReader(t, readerValue)
	var logs bytes.Buffer
	base, stop := start(t, env, &logs)
	get := func(path, authz string) int {
		req, _ := http.NewRequest("GET", base+path, nil)
		if authz != "" {
			req.Header.Set("Authorization", authz)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := get("/v1/stats", "Bearer "+readerValue); c != 200 {
		t.Errorf("console value on /v1/stats: %d", c)
	}
	for name, authz := range map[string]string{"none": "", "admin": "Bearer " + env["KB_ADMIN_TOKEN"], "caller": callerValue} {
		if c := get("/v1/stats", authz); c != 401 {
			t.Errorf("%s on /v1/stats: %d, want 401", name, c)
		}
	}
	// the console's value is no caller: it reads no collection through /mcp and no admin route
	post := func(authz string) int {
		req, _ := http.NewRequest("POST", base+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"x","version":"0"}}}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		req.Header.Set("Authorization", authz)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := post("Bearer " + readerValue); c != 401 {
		t.Errorf("console value on /mcp in enforce mode: %d, want 401", c)
	}
	if c := get("/v1/collections", "Bearer "+readerValue); c != 401 {
		t.Errorf("console value on /v1/collections: %d, want 401", c)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), readerValue) {
		t.Fatalf("the log holds the console value: %s", logs.String())
	}
}

func TestStatsReaderValueThatIsAnotherIdentityStopsTheStart(t *testing.T) {
	quiet := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	adm := "admin-token-0123456789abcdef0123456789abcdef"
	cases := map[string]struct {
		env  map[string]string
		want string
	}{
		"admin token": {map[string]string{"KB_ADMIN_TOKEN": adm, "KB_STATS_READER_FILE": writeReader(t, adm)}, "admin token"},
		"short":       {map[string]string{"KB_STATS_READER_FILE": writeReader(t, "short")}, "at least"},
		"missing":     {map[string]string{"KB_STATS_READER_FILE": filepath.Join(t.TempDir(), "none")}, "cannot be read"},
	}
	caller := writeAccess(t, `{"mode":"report","callers":[{"name":"a","collections":["x"]}]}`, map[string]string{"a": callerValue})
	caller["KB_STATS_READER_FILE"] = writeReader(t, strings.TrimPrefix(callerValue, "Bearer "))
	cases["a caller's value"] = struct {
		env  map[string]string
		want string
	}{caller, "caller"}
	for name, c := range cases {
		c.env["KB_ADDR"] = "127.0.0.1:0"
		err := run(context.Background(), envFn(c.env), quiet, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to say %q", name, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), adm) || strings.Contains(err.Error(), "canary-main")) {
			t.Errorf("%s: the error holds a value: %v", name, err)
		}
	}
}
