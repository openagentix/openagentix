package contenthash

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The hash function has one source, the controller's package (services/control-plane/internal/registry/contenthash). A Go package under another module's
// internal directory cannot be imported, and a replace that leaves the module would break its image build, so this module holds a byte copy of the file and of
// the fixed vectors. This test fails when they differ: change the controller's file and copy it here in the same pull request.
//
// A missing source is a failure, never a skip: a moved file must not turn the test off without a word. The only skip is a run outside the repository tree (this
// module copied out alone), and CI sets OA_REGISTRY_REQUIRE_DRIFT=1, which turns even that skip into a failure.
const controllerDir = "services/control-plane/internal/registry/contenthash"

// repoRoot walks up from dir to the directory that holds both tools/oa-registry and services (the repository's root). ok is false outside the repository tree.
func repoRoot(dir string) (root string, ok bool) {
	for d := dir; ; d = filepath.Dir(d) {
		if isDir(filepath.Join(d, "tools", "oa-registry")) && isDir(filepath.Join(d, "services")) {
			return d, true
		}
		if filepath.Dir(d) == d {
			return "", false
		}
	}
}

func isDir(p string) bool { st, err := os.Stat(p); return err == nil && st.IsDir() }

func TestTheCopyIsTheControllersFile(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root, inRepo := repoRoot(wd)
	if !inRepo {
		if os.Getenv("OA_REGISTRY_REQUIRE_DRIFT") == "1" {
			t.Fatal("OA_REGISTRY_REQUIRE_DRIFT=1 and this module is not inside the repository tree: the drift test cannot run")
		}
		t.Skip("this module is not inside the repository tree, so the controller's package is not there to compare with (CI sets OA_REGISTRY_REQUIRE_DRIFT=1 and the test then fails instead of skipping)")
	}
	for _, f := range []string{"hash.go", "testdata/hash-vectors.json", "hash_test.go"} {
		there := filepath.Join(root, controllerDir, f)
		want, err := os.ReadFile(there)
		if err != nil {
			t.Fatalf("the controller's file %s is not readable (%v): it moved or was renamed, so the copy in this module has no source. Update this test and the copy together", there, err)
		}
		got, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from %s: copy the controller's file here", f, there)
		}
	}
}

func TestRepoRootIsFoundInsideTheTreeAndNotOutsideIt(t *testing.T) {
	wd, _ := os.Getwd()
	if _, ok := repoRoot(wd); !ok {
		t.Fatal("this test runs in the repository: the root must be found")
	}
	out := t.TempDir()
	if _, ok := repoRoot(out); ok {
		t.Fatalf("a directory outside the tree is not in the repository: %s", out)
	}
	// a tree that has the marker directories but not the controller's package is inside the repository: the missing source then fails the drift test
	fake := t.TempDir()
	for _, d := range []string{"tools/oa-registry", "services"} {
		if err := os.MkdirAll(filepath.Join(fake, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if r, ok := repoRoot(filepath.Join(fake, "tools", "oa-registry")); !ok || r != fake {
		t.Fatalf("the marker directories make the root: %q %v", r, ok)
	}
}
