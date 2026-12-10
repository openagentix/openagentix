package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func accessEnv(t *testing.T, grantees string) map[string]string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rules.json"), []byte(`{"callers":[{"name":"k","key":true,"agents":["kagent/a"],"userId":{"fixed":"k"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]string{
		"A2A_GATE_UPSTREAM": "http://x:1", "A2A_GATE_RULES": filepath.Join(dir, "rules.json"), "A2A_GATE_ADDR": "127.0.0.1:0",
		"A2A_GATE_ACCESS_DIR": filepath.Join(dir, "absent"), "A2A_GATE_ACCESS_AGENTS_NAMESPACE": "kagent",
		"A2A_GATE_ACCESS_CALLER_NAMESPACES": "ci", "A2A_GATE_ACCESS_CHART_GRANTEES": grantees,
	}
}

func TestRunRefusesAGranteeThatIsNotAServiceAccountCaller(t *testing.T) {
	env := accessEnv(t, "k") // k is a key caller
	err := run(context.Background(), func(k string) string { return env[k] }, deps{Stdout: io.Discard, Log: slog.New(slog.DiscardHandler), Reviewer: noReviewer{}})
	if err == nil || !strings.Contains(err.Error(), "access") {
		t.Fatalf("%v", err)
	}
	env = accessEnv(t, "ghost")
	err = run(context.Background(), func(k string) string { return env[k] }, deps{Stdout: io.Discard, Log: slog.New(slog.DiscardHandler), Reviewer: noReviewer{}})
	if err == nil || !strings.Contains(err.Error(), "access") {
		t.Fatalf("%v", err)
	}
}

func TestRunStartsWithAMissingAccessDirectory(t *testing.T) {
	env := accessEnv(t, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr := make(chan string, 1)
	done := make(chan error, 1)
	var logs syncBuf
	go func() {
		done <- run(ctx, func(k string) string { return env[k] }, deps{Stdout: io.Discard, Log: slog.New(slog.NewJSONHandler(&logs, nil)), OnListen: func(a string) { addr <- a }, Reviewer: noReviewer{}})
	}()
	select {
	case <-addr:
	case err := <-done:
		t.Fatalf("must start with no grants: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("did not start")
	}
	cancel()
	<-done
}
