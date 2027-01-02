package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `apiVersion: openagentix.io/v1alpha1
kind: ToolServerVersion
metadata: {name: s.1}
spec:
  toolServer: s
  version: "1"
  publishedBy: "user:x"
  source: {remote: {url: "https://a.example/mcp?x=1&y=<2>", transport: streamable-http}}
  tools: [{name: q, effect: read}]
`

func run(t *testing.T, stdin string, args ...string) (code int, out, errOut string) {
	t.Helper()
	var o, e bytes.Buffer
	code = Run(args, strings.NewReader(stdin), &o, &e)
	return code, o.String(), e.String()
}

func TestHashOfAFile(t *testing.T) {
	f := filepath.Join(t.TempDir(), "v.yaml")
	if err := os.WriteFile(f, []byte(good), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := run(t, "", "hash", f)
	if code != 0 || errOut != "" {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if !strings.HasPrefix(out, "sha256:") || len(strings.TrimSpace(out)) != 71 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("output %q", out)
	}
	code2, out2, _ := run(t, good, "hash", "-")
	if code2 != 0 || out2 != out {
		t.Fatalf("stdin gives %q (code %d), the file gives %q", out2, code2, out)
	}
}

func TestCanonicalFlagPrintsTheHashedText(t *testing.T) {
	code, out, _ := run(t, good, "hash", "--canonical", "-")
	if code != 0 || !strings.Contains(out, `\u0026y=\u003c2\u003e`) || !strings.Contains(out, "sha256:") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestARefusalExitsOneAndNamesTheField(t *testing.T) {
	code, out, errOut := run(t, strings.Replace(good, "tools:", "extra: 1\n  tools:", 1), "hash", "-")
	if code != 1 || out != "" || !strings.Contains(errOut, "spec.extra") {
		t.Fatalf("code %d out %q err %q", code, out, errOut)
	}
}

func TestUsageErrorsExitTwo(t *testing.T) {
	for _, args := range [][]string{{}, {"hash"}, {"hash", "a", "b"}, {"frobnicate"}, {"hash", "/no/such/file"}} {
		if code, _, errOut := run(t, "", args...); code != 2 || errOut == "" {
			t.Errorf("%v: code %d, stderr %q", args, code, errOut)
		}
	}
}
