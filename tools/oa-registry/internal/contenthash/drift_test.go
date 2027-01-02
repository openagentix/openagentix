package contenthash

import (
	"bytes"
	"os"
	"testing"
)

// The hash function has one source, the controller's package (services/control-plane/internal/registry/contenthash). A Go package under another module's
// internal directory cannot be imported, and a replace that leaves the module would break its image build, so this module holds a byte copy of the file and of
// the fixed vectors. This test fails when they differ: change the controller's file and copy it here in the same pull request.
func TestTheCopyIsTheControllersFile(t *testing.T) {
	for _, f := range []struct{ here, there string }{
		{"hash.go", "hash.go"},
		{"testdata/hash-vectors.json", "testdata/hash-vectors.json"},
		{"hash_test.go", "hash_test.go"},
	} {
		there := "../../../../services/control-plane/internal/registry/contenthash/" + f.there
		want, err := os.ReadFile(there)
		if err != nil {
			t.Skipf("the controller's package is not next to this module (%v): the test runs in the repository", err)
		}
		got, err := os.ReadFile(f.here)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s differs from %s: copy the controller's file here", f.here, there)
		}
	}
}
