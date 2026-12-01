package bank

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The first real-model run (issue 229) found graph facts for "Case DSP-0001" and "Marrowgate Travel" that matched no record: the graph seed named cases
// without the year and merchants without their id. The graph seed (examples/use-cases/bank/seed/graph) must agree with the records seed: every case id,
// merchant id and device in it exists in the seeded records, and every case sits at the merchant the graph says.

const graphSeed = "../../../bank/seed/graph/dispute-facts.yaml"

var (
	entityLine   = regexp.MustCompile(`^\s*- \{name: ([^,}]+)`)
	aliasesIn    = regexp.MustCompile(`aliases: \[([^\]]*)\]`)
	relationLine = regexp.MustCompile(`^\s*- \{source: ([^,]+), predicate: ([^,]+), target: ([^}]+)\}`)
	caseID       = regexp.MustCompile(`^Case (DSP-\d{4}-\d{4})$`)
	merchantID   = regexp.MustCompile(`^M-\d{3}$`)
)

type graphEntity struct {
	name    string
	aliases []string
}

func readGraph(t *testing.T) (entities []graphEntity, relations [][3]string) {
	t.Helper()
	raw, err := os.ReadFile(graphSeed)
	if err != nil {
		t.Fatal(err)
	}
	return parseGraph(string(raw))
}

func parseGraph(raw string) (entities []graphEntity, relations [][3]string) {
	for _, line := range strings.Split(raw, "\n") {
		if m := entityLine.FindStringSubmatch(line); m != nil {
			e := graphEntity{name: strings.TrimSpace(m[1])}
			if a := aliasesIn.FindStringSubmatch(line); a != nil {
				for _, x := range strings.Split(a[1], ",") {
					e.aliases = append(e.aliases, strings.TrimSpace(x))
				}
			}
			entities = append(entities, e)
		}
		if m := relationLine.FindStringSubmatch(line); m != nil {
			relations = append(relations, [3]string{strings.TrimSpace(m[1]), strings.TrimSpace(m[2]), strings.TrimSpace(m[3])})
		}
	}
	return
}

func TestGraphSeedAgreesWithTheRecordsSeed(t *testing.T) {
	d, _ := newDomain(t) // the test clock is in 2026: the case ids carry the year of the day the records pod started
	entities, relations := readGraph(t)
	agreeWithRecords(t, d, entities, relations)
}

// Issue 293: the facts file names the year 2026, and a records pod that started in 2027 seeds DSP-2027-NNNN. install.sh renders the facts with the year of the
// pod (seed/graph/render-facts.sh); the rendered facts must agree with the records seed of that year.
func TestRenderedGraphSeedAgreesWithTheRecordsSeedOfAnotherYear(t *testing.T) {
	d := newDomainAt(t, time.Date(2027, 3, 2, 10, 0, 0, 0, time.UTC))
	out, err := exec.Command("bash", "../../../bank/seed/graph/render-facts.sh", "2027", graphSeed).CombinedOutput()
	if err != nil {
		t.Fatalf("render-facts.sh 2027: %v: %s", err, out)
	}
	if strings.Contains(string(out), "DSP-2026-") {
		t.Fatalf("the rendered facts still name the year 2026")
	}
	entities, relations := parseGraph(string(out))
	agreeWithRecords(t, d, entities, relations)
}

func agreeWithRecords(t *testing.T, d *Domain, entities []graphEntity, relations [][3]string) {
	t.Helper()
	ctx := context.Background()
	cases, merchants := map[string]string{}, map[string]string{} // entity name -> id
	for _, e := range entities {
		if m := caseID.FindStringSubmatch(e.name); m != nil {
			cases[e.name] = m[1]
			if _, err := d.svc.GetCase(ctx, m[1]); err != nil {
				t.Errorf("the graph names %q, and the records seed has no case %s: %v", e.name, m[1], err)
			}
			continue
		}
		// The form of a case id (Case DSP-YYYY-NNNN) and the ends of every relation are enforced by the graph schema of the collection (seed/graph/schema.yaml, ADR 0030
		// slice 6), when the facts are loaded and in services/kb/internal/graph/usecase_seed_test.go. What is left here is what a schema cannot know: that an id exists in the
		// records seed, that a merchant has the name of the records seed, and which merchant a case sits at.
		for _, a := range e.aliases {
			if !merchantID.MatchString(a) {
				continue
			}
			merchants[e.name] = a
			var dbName string
			if err := d.db.QueryRow(`SELECT name FROM merchants WHERE id=?`, a).Scan(&dbName); err != nil {
				t.Errorf("the graph names the merchant %s (%q): not in the records seed: %v", a, e.name, err)
				continue
			}
			if !strings.Contains(e.name, dbName) || !strings.Contains(e.name, a) {
				t.Errorf("the graph entity %q must carry both the merchant id %s and the name %q of the records seed, so that a search by either finds it", e.name, a, dbName)
			}
		}
		if strings.HasPrefix(e.name, "Device dev-") {
			dev := strings.TrimPrefix(e.name, "Device ")
			if n := count(t, d, `SELECT COUNT(*) FROM transactions WHERE device_hash=?`, dev); n == 0 {
				t.Errorf("the graph names the device %s: no transaction of the records seed has it", dev)
			}
		}
	}
	if len(cases) == 0 || len(merchants) == 0 {
		t.Fatalf("the control is empty: %d cases, %d merchants read from the graph seed", len(cases), len(merchants))
	}
	for _, r := range relations {
		id, ok := cases[r[0]]
		if !ok || r[1] != "disputes_charge_at" {
			continue
		}
		want, known := merchants[r[2]]
		if !known {
			t.Errorf("the relation %v targets a merchant entity with no merchant id alias", r)
			continue
		}
		var got string
		if err := d.db.QueryRow(`SELECT merchant_id FROM cases WHERE id=?`, id).Scan(&got); err != nil || got != want {
			t.Errorf("the graph says %s disputes a charge at %s (%s); the records seed says %s", id, r[2], want, got)
		}
	}
	// the fraud ring: five cases at the ring merchant on one device
	ring := 0
	for _, r := range relations {
		if r[1] == "seen_on_device" {
			ring++
		}
	}
	if ring != 5 {
		t.Errorf("the graph holds %d seen_on_device relations, want the five of the ring", ring)
	}
}
