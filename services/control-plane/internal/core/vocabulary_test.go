package core

import (
	"go/scanner"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The platform packages (plan, policy, api, access, registry, registryctl, registrygw, registrylink) hold platform words only. An upstream product's name belongs to its adapter, to
// the catalog's adapter-owned section, or to the chart. This reads every non-test file of the three packages and refuses the
// five words below (case-insensitive) in code, in identifiers and in strings; a comment may use them only when it cites an ADR.
func TestPlatformPackagesHoldNoUpstreamVocabulary(t *testing.T) {
	banned := []string{"kagent", "toolhive", "vmcp", "harness", "modelconfig"}
	files := 0
	for _, pkg := range []string{"plan", "policy", "api", "access", "registry", "registry/contenthash", "registryctl", "registrygw", "registrylink"} {
		list, err := filepath.Glob(filepath.Join("..", pkg, "*.go"))
		if err != nil || len(list) == 0 {
			t.Fatalf("%s: no files: %v", pkg, err)
		}
		for _, f := range list {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			files++
			fset := token.NewFileSet()
			file := fset.AddFile(f, fset.Base(), len(src))
			var s scanner.Scanner
			s.Init(file, src, nil, scanner.ScanComments)
			for {
				pos, tok, lit := s.Scan()
				if tok == token.EOF {
					break
				}
				text := lit
				if tok != token.COMMENT && tok != token.IDENT && tok != token.STRING && tok != token.CHAR {
					continue
				}
				if tok == token.COMMENT && strings.Contains(text, "ADR") {
					continue
				}
				low := strings.ToLower(text)
				for _, b := range banned {
					if strings.Contains(low, b) {
						t.Errorf("%s: %q names an upstream product (%s); move it to the adapter or the catalog's adapter section", fset.Position(pos), text, b)
					}
				}
			}
		}
	}
	if files < 6 {
		t.Fatalf("scanned %d files: the test is broken", files)
	}
}

// The test above must be able to fail: this feeds it a word it must refuse.
func TestVocabularyScanSeesAPlantedWord(t *testing.T) {
	var s scanner.Scanner
	fset := token.NewFileSet()
	src := []byte("package x\n// uses kagent here\nvar a = \"ModelConfig\"\nvar harnessEnv int\n// see ADR 0012 about toolhive\n")
	s.Init(fset.AddFile("x.go", fset.Base(), len(src)), src, nil, scanner.ScanComments)
	hits := 0
	for {
		_, tok, lit := s.Scan()
		if tok == token.EOF {
			break
		}
		if (tok == token.COMMENT && !strings.Contains(lit, "ADR") || tok == token.STRING || tok == token.IDENT) && (strings.Contains(strings.ToLower(lit), "kagent") || strings.Contains(strings.ToLower(lit), "modelconfig") || strings.Contains(strings.ToLower(lit), "harness")) {
			hits++
		}
	}
	if hits != 3 {
		t.Fatalf("hits %d, want 3 (a comment, a string, an identifier; the ADR comment is allowed)", hits)
	}
}

// ADR 0033: the registry kinds are platform words only. Their CRDs (the schema, the descriptions and the printer columns are what a person reads) may not
// name an upstream product either. The words are the five above and the names of the upstream kinds the registry's adapters write.
func TestRegistryCRDsHoldNoUpstreamVocabulary(t *testing.T) {
	files := []string{"toolserver", "toolserverversion", "toolprofile", "toolprofileversion", "registryapproval"}
	for _, f := range files {
		src, err := os.ReadFile(filepath.Join("..", "..", "crd", f+".yaml"))
		if err != nil {
			t.Fatal(err)
		}
		if hits := registryUpstreamWords(string(src)); len(hits) > 0 {
			t.Errorf("%s.yaml names an upstream product: %v", f, hits)
		}
	}
	// the Go types of the registry are in package api, which the first test scans; this makes sure the file is there to be scanned
	if _, err := os.Stat(filepath.Join("..", "api", "registry.go")); err != nil {
		t.Fatal(err)
	}
}

func registryUpstreamWords(text string) []string {
	var hits []string
	low := strings.ToLower(text)
	for _, w := range []string{"kagent", "toolhive", "vmcp", "harness", "modelconfig", "virtualmcp", "mcpserver", "mcpgroup", "mcpexternalauth", "agentgateway", "stacklok"} {
		if strings.Contains(low, w) {
			hits = append(hits, w)
		}
	}
	return hits
}

func TestRegistryVocabularyScanSeesAPlantedWord(t *testing.T) {
	if got := registryUpstreamWords("description: served by a VirtualMCPServer of ToolHive"); len(got) != 3 {
		t.Fatalf("want virtualmcp, mcpserver and toolhive, got %v", got)
	}
	if got := registryUpstreamWords("description: an MCP endpoint that already runs"); len(got) != 0 {
		t.Fatalf("MCP is a platform word: %v", got)
	}
}
