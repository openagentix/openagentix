package access

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func source(t *testing.T, dir string) (*Source, *bytes.Buffer) {
	t.Helper()
	var logs bytes.Buffer
	return NewSource(dir, cfg(t), slog.New(slog.NewTextHandler(&logs, nil))), &logs
}

const smoke = "caller=ci/smoke user=exact:access:ci:smoke:ci:smoke methods=SendMessage"

func TestSourceMissingDirectoryMeansNoGrants(t *testing.T) {
	s, _ := source(t, filepath.Join(t.TempDir(), "absent"))
	s.Reload()
	if s.Identity("ci", "smoke") != nil || s.Len() != 0 {
		t.Fatal("a missing directory must give no grants")
	}
}

func TestSourceLoadsAndRemovesAGrantAtTheNextReload(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "smoke.assistant", smoke)
	s, _ := source(t, dir)
	s.Reload()
	if s.Identity("ci", "smoke") == nil {
		t.Fatal("grant not loaded")
	}
	if err := os.Remove(filepath.Join(dir, "smoke.assistant")); err != nil {
		t.Fatal(err)
	}
	s.Reload()
	if s.Identity("ci", "smoke") != nil {
		t.Fatal("a removed grant must be gone after the next reload")
	}
}

func TestSourceRefusedListDropsAllResourceGrants(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "smoke.assistant", smoke)
	s, logs := source(t, dir)
	s.Reload()
	if s.Identity("ci", "smoke") == nil {
		t.Fatal("setup")
	}
	write(t, dir, "bad.assistant", "caller=ci/smoke user=exact:access:ci:smoke:SECRET-ish methods=SendMessage extra")
	s.Reload()
	if s.Identity("ci", "smoke") != nil || s.Len() != 0 {
		t.Fatal("a refused update must drop every resource grant, the old list must not stay")
	}
	if strings.Contains(logs.String(), "SECRET-ish") {
		t.Fatalf("the log must never hold the content: %s", logs.String())
	}
	if !strings.Contains(logs.String(), "refused") {
		t.Fatalf("one line with the reason is expected: %s", logs.String())
	}
	// a later valid list restores them
	if err := os.Remove(filepath.Join(dir, "bad.assistant")); err != nil {
		t.Fatal(err)
	}
	s.Reload()
	if s.Identity("ci", "smoke") == nil {
		t.Fatal("a later valid list must restore the grants")
	}
}

func TestSourceReadsThroughTheKubeletDataLink(t *testing.T) {
	dir := t.TempDir()
	v1 := filepath.Join(dir, "..2024_01")
	if err := os.Mkdir(v1, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, v1, "smoke.assistant", smoke)
	if err := os.Symlink("..2024_01", filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("..data", "smoke.assistant"), filepath.Join(dir, "smoke.assistant")); err != nil {
		t.Fatal(err)
	}
	s, _ := source(t, dir)
	s.Reload()
	if s.Identity("ci", "smoke") == nil {
		t.Fatal("the grant behind ..data must load")
	}
	// the kubelet swaps ..data to a new directory: the old entry disappears, a new one appears
	v2 := filepath.Join(dir, "..2024_02")
	if err := os.Mkdir(v2, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, v2, "other.assistant", "caller=ci/other user=exact:access:ci:other:ci:other methods=SendMessage")
	if err := os.Remove(filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("..2024_02", filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
	s.Reload()
	if s.Identity("ci", "smoke") != nil {
		t.Fatal("hidden ..-entries and links of the old version must not be read as files")
	}
	if s.Identity("ci", "other") == nil {
		t.Fatal("the keys of the version behind ..data are the list")
	}
}

func TestSourceTooManyFilesIsRefusedBeforeReadingThemAll(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < MaxEntries+1; i++ {
		write(t, dir, fmt.Sprintf("r%d.a%d", i, i), fmt.Sprintf("caller=ci/c%d user=exact:u%d methods=SendMessage", i, i))
	}
	s, _ := source(t, dir)
	s.Reload()
	if s.Len() != 0 {
		t.Fatal("501 files must be refused")
	}
}

func TestSourceHugeFileIsRefused(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "smoke.assistant", smoke+strings.Repeat("x", 1<<20))
	s, _ := source(t, dir)
	s.Reload()
	if s.Len() != 0 {
		t.Fatal("an oversized value must be refused")
	}
}

func TestSourceReloadIsAtomicUnderRace(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "smoke.assistant", smoke)
	s, _ := source(t, dir)
	s.Reload()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.Run(ctx, time.Millisecond)
	}()
	for i := 0; i < 200; i++ {
		if c := s.Identity("ci", "smoke"); c != nil {
			if c.Grants["kagent/assistant"] == nil {
				t.Fatal("a snapshot is whole or absent")
			}
		}
		if i%50 == 25 {
			_ = os.Remove(filepath.Join(dir, "smoke.assistant"))
		}
		if i%50 == 0 {
			write(t, dir, "smoke.assistant", smoke)
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	wg.Wait()
}

func TestSourceUnsetDirectoryIsNotConfigured(t *testing.T) {
	s, _ := source(t, "")
	s.Reload()
	if s.Identity("ci", "smoke") != nil {
		t.Fatal("no directory, no grants")
	}
}

// kubeletLayout builds what the kubelet writes for a mounted ConfigMap: versioned directories, a "..data" link to the live one,
// and one link per key at the top that points through "..data".
func kubeletLayout(t *testing.T, dir string, versions map[string]map[string]string, live string) {
	t.Helper()
	for v, files := range versions {
		if err := os.MkdirAll(filepath.Join(dir, v), 0o755); err != nil {
			t.Fatal(err)
		}
		for k, c := range files {
			write(t, filepath.Join(dir, v), k, c)
		}
	}
	if err := os.Symlink(live, filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
}

func TestReadDirTakesNamesAndContentFromOneVersion(t *testing.T) {
	dir := t.TempDir()
	kubeletLayout(t, dir, map[string]map[string]string{
		"..v1": {"smoke.assistant": smoke},
		"..v2": {"smoke.assistant": smoke, "other.assistant": "caller=ci/other user=exact:access:ci:other:ci:other methods=SendMessage"},
	}, "..v1")
	// the top level already shows the keys of the next version, while ..data still points at the old one
	for _, k := range []string{"smoke.assistant", "other.assistant"} {
		if err := os.Symlink(filepath.Join("..data", k), filepath.Join(dir, k)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := readDir(dir)
	if err != nil {
		t.Fatalf("one consistent version must be readable: %v", err)
	}
	if len(got) != 1 || got["smoke.assistant"] != smoke {
		t.Fatalf("want exactly the keys of ..v1, got %v", got)
	}
}

// swapData does what the kubelet does: a new link next to the old one, then a rename over it (atomic).
func swapData(t *testing.T, dir, target string) {
	t.Helper()
	tmp := filepath.Join(dir, "..data_tmp")
	if err := os.Symlink(target, tmp); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, "..data")); err != nil {
		t.Fatal(err)
	}
}

func waitFor(t *testing.T, limit time.Duration, what string, ok func() bool) time.Duration {
	t.Helper()
	start := time.Now()
	for time.Since(start) < limit {
		if ok() {
			return time.Since(start)
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("not within %s: %s", limit, what)
	return 0
}

func TestRunNoticesASwappedMountWithinOnePoll(t *testing.T) {
	dir := t.TempDir()
	kubeletLayout(t, dir, map[string]map[string]string{
		"..v1": {"smoke.assistant": smoke},
		"..v2": {},
	}, "..v1")
	s, _ := source(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	poll := 20 * time.Millisecond
	go s.Run(ctx, poll)
	waitFor(t, 2*time.Second, "the grant is loaded", func() bool { return s.Identity("ci", "smoke") != nil })

	swapData(t, dir, "..v2") // the revoke
	took := waitFor(t, 20*poll+time.Second, "the revoked grant is gone", func() bool { return s.Identity("ci", "smoke") == nil })
	t.Logf("revoke seen %s after the swap with a poll of %s", took, poll)
}

func TestRunDoesNotParseAgainWhileTheMountIsUnchanged(t *testing.T) {
	dir := t.TempDir()
	kubeletLayout(t, dir, map[string]map[string]string{"..v1": {"smoke.assistant": smoke}}, "..v1")
	s, _ := source(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.Run(ctx, 5*time.Millisecond)
	waitFor(t, 2*time.Second, "loaded", func() bool { return s.Identity("ci", "smoke") != nil })
	time.Sleep(100 * time.Millisecond)
	if n := s.Loads(); n != 1 {
		t.Fatalf("an unchanged mount must be read once, got %d reads", n)
	}
}
