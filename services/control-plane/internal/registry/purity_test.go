package registry

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/control-plane/internal/api"
)

// The decision logic is pure: no cluster client, no file, no network, no clock, no random numbers, no goroutines. Time is an input.
var bannedImports = []string{"os", "io/ioutil", "io/fs", "net", "net/http", "log", "log/slog", "math/rand", "math/rand/v2", "os/exec", "syscall", "context", "sync", "k8s.io/", "sigs.k8s.io/",
	"github.com/openagentix/openagentix/services/control-plane/internal/kube", "github.com/openagentix/openagentix/services/control-plane/internal/adapters"}
var bannedCalls = []string{"time.Now", "time.Since", "time.Until", "time.Sleep", "time.After", "time.Tick", "time.NewTimer", "time.NewTicker"}

func scanPure(t *testing.T, dir string) (files int, problems []string) {
	t.Helper()
	list, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil || len(list) == 0 {
		t.Fatalf("%s: no files: %v", dir, err)
	}
	fset := token.NewFileSet()
	for _, f := range list {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		files++
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		problems = append(problems, pureProblems(fset, af)...)
	}
	return files, problems
}

func pureProblems(fset *token.FileSet, af *ast.File) []string {
	var out []string
	for _, imp := range af.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		for _, b := range bannedImports {
			if p == b || strings.HasSuffix(b, "/") && strings.HasPrefix(p, b) || strings.HasPrefix(p, b+"/") && !strings.HasSuffix(b, "/") && b != "os" && b != "net" {
				out = append(out, fset.Position(imp.Pos()).String()+" imports "+p)
			}
		}
	}
	ast.Inspect(af, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.GoStmt:
			out = append(out, fset.Position(x.Pos()).String()+" starts a goroutine")
		case *ast.SelectorExpr:
			if id, ok := x.X.(*ast.Ident); ok {
				for _, c := range bannedCalls {
					if id.Name+"."+x.Sel.Name == c {
						out = append(out, fset.Position(x.Pos()).String()+" uses "+c)
					}
				}
			}
		}
		return true
	})
	return out
}

func TestTheDecisionLogicIsPure(t *testing.T) {
	for _, dir := range []string{".", "contenthash"} {
		files, problems := scanPure(t, dir)
		if files == 0 {
			t.Fatalf("%s: scanned nothing", dir)
		}
		for _, p := range problems {
			t.Error(p)
		}
	}
}

func TestThePurityScanSeesPlantedProblems(t *testing.T) {
	src := "package x\nimport (\"os\"; \"net/http\"; \"k8s.io/client-go/rest\"; \"math/rand\"; \"time\")\nfunc f() { _ = time.Now(); go f(); _ = os.Args; _ = http.StatusOK; _ = rest.Config{}; _ = rand.Int() }\n"
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, "x.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := pureProblems(fset, af); len(got) != 6 {
		t.Fatalf("want 5 imports... got %d problems: %v", len(got), got)
	}
	ok, _ := parser.ParseFile(token.NewFileSet(), "y.go", "package y\nimport (\"sort\"; \"strings\"; \"time\")\nfunc f(t time.Time) time.Time { sort.Strings(nil); _ = strings.ToLower(\"\"); return t.Add(time.Minute) }\n", 0)
	if got := pureProblems(token.NewFileSet(), ok); len(got) != 0 {
		t.Fatalf("%v", got)
	}
}

// ---- the table of codes -------------------------------------------------------------------------------------------

func TestEveryCodeIsDocumentedOnceWithASentence(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Codes {
		if d.Code == "" || d.Sentence == "" || d.Where == "" {
			t.Errorf("incomplete: %+v", d)
		}
		if seen[d.Code] {
			t.Errorf("%s twice", d.Code)
		}
		seen[d.Code] = true
		if strings.Contains(d.Sentence, "—") || strings.Contains(d.Sentence, "–") {
			t.Errorf("%s: no dashes in sentences", d.Code)
		}
	}
	if len(Codes) > 25 { // 25 with RenderRefused (ADR 0033 Amendment 8)
		t.Errorf("%d codes: keep them few, they become a public contract", len(Codes))
	}
}

// A code that internal/api/registry.go already lists must be listed for the condition the table says.
func TestCodesThatNameAnAPIReasonAreInThatTable(t *testing.T) {
	for _, d := range Codes {
		if d.APIReason == "" || strings.Contains(d.APIReason, "(") {
			continue
		}
		kind, cond, _ := strings.Cut(d.APIReason, "/")
		if !api.ValidRegistryReason(kind, cond, d.Code) {
			t.Errorf("%s is not a reason of %s", d.Code, d.APIReason)
		}
	}
}

func TestCodeConstantsAreTheirOwnText(t *testing.T) {
	for _, c := range []string{CodeAccepted, CodeSubjectNotFound, CodeHashMismatch, CodeSelfApproval, CodeSharedIdentity, CodePlatformApprovalNotAllowed,
		CodePolicyViolation, CodeReferenceNotFound, CodeBlocked, CodeAwaitingApproval, CodeRetired, CodeDeprecated, CodeLapsed, CodeReady, CodeAllRetired, CodeServerRetired,
		CodeNotRendered, CodeRenderRefused, CodeToolRetired, CodeToolBlocked, CodePreviousGenerationRunning, CodeNamespaceTerminating, CodeNotConsidered} {
		if !codeKnown(c) {
			t.Errorf("%s is not in Codes", c)
		}
	}
}

// The reason of a hold is read from its sentence: RenderRefused for a refused render, NotRendered for every other hold (ADR 0033 Amendment 8).
func TestHeldCodeReadsTheReasonOfAHoldFromItsSentence(t *testing.T) {
	for sentence, want := range map[string]string{
		"RenderRefused: the cluster refused to write the tool gateway of version 3": CodeRenderRefused,
		"NameCollision: the name x is in use":                                       CodeNotRendered,
		"the cap of 20 tool gateways for the namespace team is reached":             CodeNotRendered,
		"the tool gateway of version 2 is not ready yet":                            CodeNotRendered,
		"":              CodeNotRendered,
		"RenderRefused": CodeNotRendered,
	} {
		if got := HeldCode(sentence); got != want {
			t.Errorf("%q: %s, want %s", sentence, got, want)
		}
	}
}
