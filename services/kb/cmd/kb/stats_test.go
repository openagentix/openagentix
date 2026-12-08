package main

import (
	"bytes"
	"context"
	"io"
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
	adminValue  = "admin-token-0123456789abcdef0123456789abcdef"
	initBody    = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"x","version":"0"}}}`
)

func writeReader(t *testing.T, v string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(p, []byte(v), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// startStats starts the service and returns the base URLs of the main listener and of the stats listener.
func startStats(t *testing.T, env map[string]string, logs io.Writer) (main, stats string, stop func() error) {
	t.Helper()
	got := make(chan string, 1)
	onStatsListen = func(a string) { got <- a }
	t.Cleanup(func() { onStatsListen = nil })
	env["KB_STATS_ADDR"] = "127.0.0.1:0"
	main, stop = start(t, env, logs)
	select {
	case a := <-got:
		return main, "http://" + a, stop
	default:
		_ = stop()
		t.Fatal("the stats listener did not start")
		return "", "", nil
	}
}

func status(t *testing.T, method, url, authz, body string) int {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestStatsListenerServesTheConsoleAndNothingElse(t *testing.T) {
	env := writeAccess(t, `{"mode":"enforce","callers":[{"name":"a","collections":["x"]}]}`, map[string]string{"a": callerValue})
	env["KB_ADMIN_TOKEN"] = adminValue
	env["KB_STATS_READER_FILE"] = writeReader(t, readerValue)
	var logs bytes.Buffer
	mainURL, statsURL, stop := startStats(t, env, &logs)
	if c := status(t, "GET", statsURL+"/v1/stats", "Bearer "+readerValue, ""); c != 200 {
		t.Errorf("console value on the stats listener: %d", c)
	}
	for name, authz := range map[string]string{"none": "", "admin": "Bearer " + adminValue, "a tool group's value": callerValue} {
		if c := status(t, "GET", statsURL+"/v1/stats", authz, ""); c != 401 {
			t.Errorf("%s on the stats listener: %d, want 401", name, c)
		}
	}
	// nothing else is on that port, whoever asks
	for _, p := range []string{"/mcp", "/v1/collections", "/healthz", "/readyz", "/"} {
		for _, authz := range []string{"Bearer " + readerValue, "Bearer " + adminValue} {
			if c := status(t, "GET", statsURL+p, authz, ""); c != 404 {
				t.Errorf("GET %s on the stats listener: %d, want 404", p, c)
			}
		}
	}
	if c := status(t, "POST", statsURL+"/mcp", "Bearer "+readerValue, initBody); c != 404 {
		t.Errorf("POST /mcp on the stats listener: %d, want 404", c)
	}
	// the main listener no longer serves the route, and the console's value opens nothing there
	for _, authz := range []string{"Bearer " + readerValue, "Bearer " + adminValue} {
		if c := status(t, "GET", mainURL+"/v1/stats", authz, ""); c == 200 {
			t.Errorf("the main listener served /v1/stats")
		}
	}
	if c := status(t, "GET", mainURL+"/v1/collections", "Bearer "+readerValue, ""); c != 401 {
		t.Errorf("console value on /v1/collections: %d, want 401", c)
	}
	if c := status(t, "POST", mainURL+"/mcp", "Bearer "+readerValue, initBody); c != 401 {
		t.Errorf("console value on /mcp in enforce mode: %d, want 401", c)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), readerValue) {
		t.Fatalf("the log holds the console value: %s", logs.String())
	}
}

// In report mode /mcp refuses nobody (ADR 0030): the console's value is tagged as no known caller and the call goes through. This is the mode's
// behaviour for every value; the console pod cannot reach this port at all (the chart opens only the stats port to it).
func TestReaderValueOnMCPInReportModeIsLikeAnyUnknownValue(t *testing.T) {
	env := writeAccess(t, `{"mode":"report","callers":[{"name":"a","collections":["x"]}]}`, map[string]string{"a": callerValue})
	env["KB_STATS_READER_FILE"] = writeReader(t, readerValue)
	var logs bytes.Buffer
	mainURL, _, stop := startStats(t, env, &logs)
	if c := status(t, "POST", mainURL+"/mcp", "Bearer "+readerValue, initBody); c != 200 {
		t.Errorf("report mode: %d, want 200 (nothing is refused)", c)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), readerValue) {
		t.Fatalf("the log holds the console value")
	}
}

func TestMissingOrEmptyValueFileIsAWarningAndTheRouteRefuses(t *testing.T) {
	for name, path := range map[string]string{"missing": filepath.Join(t.TempDir(), "none"), "empty": writeReader(t, "\n")} {
		var logs bytes.Buffer
		env := map[string]string{"KB_ADMIN_TOKEN": adminValue, "KB_STATS_READER_FILE": path}
		mainURL, statsURL, stop := startStats(t, env, &logs)
		if c := status(t, "GET", statsURL+"/v1/stats", "Bearer "+readerValue, ""); c != 401 {
			t.Errorf("%s file: stats %d, want 401", name, c)
		}
		if c := status(t, "GET", mainURL+"/healthz", "", ""); c != 200 {
			t.Errorf("%s file: the knowledge base itself must be up: %d", name, c)
		}
		if err := stop(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(logs.String(), "not usable") {
			t.Errorf("%s file: no warning at start: %s", name, logs.String())
		}
	}
}

func TestStatsReaderValueThatIsAnotherIdentityStopsTheStart(t *testing.T) {
	quiet := slog.New(slog.NewJSONHandler(&bytes.Buffer{}, nil))
	cases := map[string]struct {
		env  map[string]string
		want string
	}{
		"admin token": {map[string]string{"KB_ADMIN_TOKEN": adminValue, "KB_STATS_READER_FILE": writeReader(t, adminValue)}, "admin token"},
		"short":       {map[string]string{"KB_STATS_READER_FILE": writeReader(t, "short")}, "at least"},
	}
	caller := writeAccess(t, `{"mode":"report","callers":[{"name":"a","collections":["x"]}]}`, map[string]string{"a": callerValue})
	caller["KB_STATS_READER_FILE"] = writeReader(t, strings.TrimPrefix(callerValue, "Bearer "))
	cases["a caller's value"] = struct {
		env  map[string]string
		want string
	}{caller, "caller"}
	for name, c := range cases {
		c.env["KB_ADDR"] = "127.0.0.1:0"
		c.env["KB_STATS_ADDR"] = "127.0.0.1:0"
		err := run(context.Background(), envFn(c.env), quiet, nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want it to say %q", name, err, c.want)
		}
		if err != nil && (strings.Contains(err.Error(), adminValue) || strings.Contains(err.Error(), "canary-main")) {
			t.Errorf("%s: the error holds a value: %v", name, err)
		}
	}
}
