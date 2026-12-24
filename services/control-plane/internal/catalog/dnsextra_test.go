package catalog

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// The vectors are shared with the chart tests (charts/openagentix/tests/dns-extra.sh): an entry the chart accepts must never be refused here, and
// the other way round. See the header of the file for the format.
const dnsVectors = "../../../../charts/openagentix/tests/dns-extra-vectors.txt"

func TestDNSExtraCIDRVectorsSharedWithTheChart(t *testing.T) {
	f, err := os.Open(dnsVectors)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	n := 0
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		verdict, value, found := strings.Cut(line, "\t")
		if !found {
			t.Fatalf("vector %q has no tab", line)
		}
		var errs []error
		switch verdict {
		case "ok", "bad":
			errs = DNSExtraCIDRErrors([]string{value})
		case "listok", "listbad":
			var l []string
			if err := json.Unmarshal([]byte(value), &l); err != nil {
				errs = []error{err} // a list that is not a list of strings is refused by the chart; here the catalog does not decode
			} else {
				errs = DNSExtraCIDRErrors(l)
			}
		default:
			t.Fatalf("unknown verdict in %q", line)
		}
		n++
		want := strings.HasSuffix(verdict, "ok")
		if got := len(errs) == 0; got != want {
			t.Errorf("%s %q: accepted=%v, want %v (%v)", verdict, value, got, want, errs)
		}
	}
	if n < 50 {
		t.Fatalf("only %d vectors read: is the file there?", n)
	}
}

func TestDNSExtraCIDRsAreCheckedByTheCatalogLoader(t *testing.T) {
	for name, tc := range map[string]struct{ cidrs, want string }{
		"too wide":   {`["10.0.0.0/8"]`, "/24 or longer"},
		"mapped":     {`["::ffff:a00:1/128"]`, "IPv4-mapped"},
		"multicast":  {`["224.0.0.1/32"]`, "multicast"},
		"too many":   {`["10.0.0.1/32","10.0.0.2/32","10.0.0.3/32","10.0.0.4/32","10.0.0.5/32","10.0.0.6/32","10.0.0.7/32","10.0.0.8/32","10.0.0.9/32"]`, "at most 8"},
		"twice":      {`["10.0.0.1/32","10.0.0.1/32"]`, "listed twice"},
		"unspecific": {`["0.0.0.0/32"]`, "unspecified"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := containerCatalog(t, func(s string) string {
				return strings.Replace(s, `"namespace": "openagentix-agents"`, `"namespace": "openagentix-agents", "dnsExtraCIDRs": `+tc.cidrs, 1)
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("want an error with %q, got %v", tc.want, err)
			}
		})
	}
}
