package guardtest

// ADR 0033 Amendment 9: the limits of the tool gateway guard that a team can reach, in one file (services/control-plane/internal/adapters/toolhive/testdata/
// gateway-limits.json) that the renderer, the decision logic, the schema of the server version and this guard all answer. A value just inside each limit is
// accepted by every judge that the file names, a value just outside is refused by every one of them. The guard can then not be made stricter (or looser)
// than the renderer and the schema without a red test.

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type limitsFile struct {
	Limits []struct {
		ID    string   `json:"id"`
		Guard []string `json:"guard"`
	} `json:"limits"`
	Ignored []struct {
		Token string `json:"token"`
		Why   string `json:"why"`
	} `json:"ignored"`
	// GuardComparisons is the number of size or length comparisons in the rendered guard (see sizeComparison). A new one changes the count, so it cannot be
	// added without this file being read and changed.
	GuardComparisons int         `json:"guardComparisons"`
	Cases            []limitCase `json:"cases"`
}

type limitCase struct {
	Limit string `json:"limit"`
	Name  string `json:"name"`
	Field string `json:"field"`
	Value *struct {
		Prefix string `json:"prefix"`
		Pad    string `json:"pad"`
		N      int    `json:"n"`
		Suffix string `json:"suffix"`
	} `json:"value"`
	AllowPrivate bool              `json:"allowPrivate"`
	Servers      int               `json:"servers"`
	Tools        int               `json:"tools"`
	Want         map[string]string `json:"want"`
}

func (c limitCase) text() string {
	return c.Value.Prefix + strings.Repeat(c.Value.Pad, c.Value.N) + c.Value.Suffix
}

func loadLimits(t *testing.T) limitsFile {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot(), "services/control-plane/internal/adapters/toolhive/testdata/gateway-limits.json"))
	if err != nil {
		t.Fatal(err)
	}
	var f limitsFile
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	if len(f.Cases) < 40 {
		t.Fatalf("%d cases", len(f.Cases))
	}
	return f
}

func TestTheGatewayGuardAnswersEveryCaseOfTheLimitsFileAsTheFileSays(t *testing.T) {
	e, tns := gwEngine(t)
	for _, c := range loadLimits(t).Cases {
		want := c.Want["guard"]
		t.Run(c.Limit+"/"+c.Name, func(t *testing.T) {
			set := gwSet(tns)
			entry, vmcp := set["mcpserverentries"], set["virtualmcpservers"]
			es := entry["spec"].(m)
			hf := es["headerForward"].(m)["addHeadersFromSecret"].([]any)[0].(m)
			switch c.Field {
			case "url":
				es["remoteUrl"] = c.text()
				if c.AllowPrivate {
					es["allowPrivateEndpoint"] = true
				} else {
					delete(es, "allowPrivateEndpoint")
				}
			case "header":
				hf["headerName"] = c.text()
			case "key":
				hf["valueSecretRef"].(m)["key"] = c.text()
			case "tool":
				setTools(vmcp, []string{cent}, [][]string{{c.text()}})
			case "counts":
				var ws []string
				var fs [][]string
				for i := 0; i < c.Servers; i++ {
					ws = append(ws, fmt.Sprintf("ts-s%d-0123456789abcdef", i))
					var f []string
					for j := 0; j < c.Tools; j++ {
						f = append(f, fmt.Sprintf("t%d", j))
					}
					fs = append(fs, f)
				}
				setTools(vmcp, ws, fs)
			default:
				t.Fatalf("unknown field %s", c.Field)
			}
			judged := entry
			plural := "mcpserverentries"
			if c.Field == "tool" || c.Field == "counts" {
				judged, plural = vmcp, "virtualmcpservers"
			}
			v := judge(e, tns, plural, "CREATE", judged, nil)
			switch {
			case want == "accept" && !v.Allowed:
				t.Errorf("the guard refuses a value inside the limit: %v", v.Why)
			case want == "refuse" && v.Allowed:
				t.Errorf("the guard allows a value outside the limit")
			}
		})
	}
}

// setTools makes the aggregation list the given workloads with the given tools, and the allow list one statement for each tool and the one that lists them.
func setTools(vmcp m, workloads []string, filters [][]string) {
	var agg, pol []any
	for i, w := range workloads {
		var f []any
		for _, tl := range filters[i] {
			f = append(f, tl)
			pol = append(pol, fmt.Sprintf(`permit(principal, action == Action::"call_tool", resource == Tool::"%s_%s");`, w, tl))
		}
		agg = append(agg, m{"workload": w, "filter": f})
	}
	pol = append(pol, `permit(principal, action == Action::"list_tools", resource);`)
	vmcp["spec"].(m)["config"].(m)["aggregation"].(m)["tools"] = agg
	vmcp["spec"].(m)["incomingAuth"].(m)["authzConfig"].(m)["inline"].(m)["policies"] = pol
}

// The schema of the server version answers the same cases (the URL, the header, the key, the tool names, the tools of one version). A value that the guard
// refuses cannot be made into a server version at all.
func TestTheServerVersionSchemaAnswersEveryCaseOfTheLimitsFileAsTheFileSays(t *testing.T) {
	c := loadCRDFile(t, "services/control-plane/crd/toolserverversion.yaml")
	for _, lc := range loadLimits(t).Cases {
		want := lc.Want["crd"]
		if want == "" {
			continue
		}
		lc := lc
		t.Run(lc.Limit+"/"+lc.Name, func(t *testing.T) {
			obj := edit(tsvObj("vulndb.1.4.0"), func(s m) {
				rm := s["source"].(m)["remote"].(m)
				switch lc.Field {
				case "url":
					rm["url"] = lc.text()
				case "header":
					rm["credential"].(m)["header"] = lc.text()
				case "key":
					rm["credential"].(m)["key"] = lc.text()
				case "tool":
					s["tools"] = []any{m{"name": lc.text(), "effect": "read"}}
				case "counts":
					var l []any
					for j := 0; j < lc.Tools; j++ {
						l = append(l, m{"name": fmt.Sprintf("t%d", j), "effect": "read"})
					}
					s["tools"] = l
				}
			})
			errs := c.check(t, obj, nil)
			switch {
			case want == "accept" && len(errs) > 0:
				t.Errorf("the schema refuses a value inside the limit: %v", errs)
			case want == "refuse" && len(errs) == 0:
				t.Errorf("the schema accepts a value outside the limit")
			}
		})
	}
}

// limitToken finds a bounded quantifier and every comparison of a size or a length with a number, in either order and with any operator.
var limitToken = regexp.MustCompile(`\{\d+(?:,\d+)?\}|size\(\)\s*(?:<=|>=|==|!=|<|>)\s*\d+|\d+\s*(?:<=|>=|==|!=|<|>)\s*[\w.\[\]()]*size\(\)`)

// Every number that the guard enforces is in the file: a limit that is added to the guard, or changed, without a case in the file, is a red test. The tokens
// that are not limits of a team field are listed in the file with the reason.
func TestEveryLimitOfTheGatewayGuardHasCasesInTheLimitsFile(t *testing.T) {
	f := loadLimits(t)
	r := render(t, registrySets...)
	var exprs []string
	for _, p := range r.Policies {
		if p.Name != "openagentix-control-plane-guard-registry-gateway" {
			continue
		}
		for _, v := range p.Spec.Validations {
			exprs = append(exprs, v.Expression)
		}
		for _, v := range p.Spec.Variables {
			exprs = append(exprs, v.Expression)
		}
	}
	if len(exprs) < 10 {
		t.Fatalf("the gateway guard was not found: %d expressions", len(exprs))
	}
	all := strings.Join(exprs, "\n")
	known := map[string]bool{}
	for _, l := range f.Limits {
		for _, g := range l.Guard {
			if !strings.Contains(all, g) {
				t.Errorf("the limit %s names %q, and the guard has no such text: the guard changed, and so must the file", l.ID, g)
			}
			for _, tok := range limitToken.FindAllString(g, -1) {
				known[tok] = true
			}
		}
		var accept, refuse int
		for _, c := range f.Cases {
			if c.Limit == l.ID && c.Want["guard"] == "accept" {
				accept++
			}
			if c.Limit == l.ID && c.Want["guard"] == "refuse" {
				refuse++
			}
		}
		if accept == 0 || refuse == 0 {
			t.Errorf("the limit %s has %d cases inside and %d outside: it needs both", l.ID, accept, refuse)
		}
	}
	for _, ig := range f.Ignored {
		if ig.Why == "" {
			t.Errorf("the ignored token %q has no reason", ig.Token)
		}
		known[ig.Token] = true
	}
	for _, tok := range limitToken.FindAllString(all, -1) {
		if !known[tok] {
			t.Errorf("the guard enforces %q and the limits file has neither a case for it nor a reason to ignore it", tok)
		}
	}
	// the stronger check: the count of all such comparisons is the count the file declares, whatever the operator and whatever was written around it
	if n := len(limitToken.FindAllString(all, -1)); n != f.GuardComparisons {
		t.Errorf("the gateway guard holds %d size or length comparisons and the limits file declares %d: a limit was added or removed, and the file needs a case for it (then set guardComparisons)", n, f.GuardComparisons)
	}
	ids := map[string]bool{}
	for _, l := range f.Limits {
		ids[l.ID] = true
	}
	for _, c := range f.Cases {
		if !ids[c.Limit] {
			t.Errorf("the case %q names the limit %q, which the file does not list", c.Name, c.Limit)
		}
	}
}
