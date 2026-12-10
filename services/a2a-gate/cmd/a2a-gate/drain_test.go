package main

import (
	"context"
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

// A rolling restart sends SIGTERM while a request is in flight: the server stops accepting and lets that request finish (ADR 0024).
func TestRunDrainsInFlightRequestOnStop(t *testing.T) {
	started := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(700 * time.Millisecond)
		io.WriteString(w, `{"result":"slow"}`)
	}))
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
	var out syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	addr := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, func(k string) string { return env[k] }, deps{Stdout: &out, Log: slog.New(slog.NewJSONHandler(io.Discard, nil)), OnListen: func(a string) { addr <- a }, Reviewer: noReviewer{}})
	}()
	a := <-addr
	type result struct {
		code int
		body string
		err  error
	}
	res := make(chan result, 1)
	go func() {
		req, _ := http.NewRequest("POST", "http://"+a+"/agents/kagent/assistant", strings.NewReader(`{"method":"SendMessage","params":{"message":{"contextId":"c1"}}}`))
		req.Header.Set("Authorization", "Bearer the-key")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			res <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		res <- result{code: resp.StatusCode, body: string(b)}
	}()
	<-started
	cancel() // SIGTERM
	r := <-res
	if r.err != nil || r.code != 200 || !strings.Contains(r.body, "slow") {
		t.Fatalf("the in-flight request was cut: %+v", r)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop after the request ended")
	}
}

// A request that is longer than the drain (1 s here) is not cut at SIGTERM: the gate waits for it until the drain is over, then stops.
func TestRunStopsAtTheEndOfTheDrainWhenARequestIsLonger(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer up.Close()
	defer close(release)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "rules.json"), []byte(`{"callers":[{"name":"k","key":true,"agents":["kagent/assistant"],"userId":{"fixed":"kourier:k"}}]}`), 0o600)
	os.Mkdir(filepath.Join(dir, "keys"), 0o700)
	h := sha256.Sum256([]byte("the-key"))
	os.WriteFile(filepath.Join(dir, "keys", "k"), []byte(hex.EncodeToString(h[:])), 0o600)
	env := map[string]string{
		"A2A_GATE_UPSTREAM": up.URL, "A2A_GATE_RULES": filepath.Join(dir, "rules.json"), "A2A_GATE_KEYS_DIR": filepath.Join(dir, "keys"),
		"A2A_GATE_ADDR": "127.0.0.1:0", "A2A_GATE_DRAIN_SECONDS": "1",
	}
	var out syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	addr := make(chan string, 1)
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, func(k string) string { return env[k] }, deps{Stdout: &out, Log: slog.New(slog.NewJSONHandler(io.Discard, nil)), OnListen: func(a string) { addr <- a }, Reviewer: noReviewer{}})
	}()
	a := <-addr
	go func() {
		req, _ := http.NewRequest("POST", "http://"+a+"/agents/kagent/assistant", strings.NewReader(`{"method":"SendMessage","params":{"message":{"contextId":"c1"}}}`))
		req.Header.Set("Authorization", "Bearer the-key")
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	}()
	<-started
	t0 := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop at the end of the drain")
	}
	if d := time.Since(t0); d < 800*time.Millisecond || d > 3*time.Second {
		t.Fatalf("stopped after %s: it should wait for the request until the 1 s drain is over", d)
	}
}
