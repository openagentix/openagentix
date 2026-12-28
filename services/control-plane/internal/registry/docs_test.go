package registry

import (
	"os"
	"strings"
	"testing"
)

// The reference page prints the table of codes; this keeps the page and the code the same.
func TestReferencePageListsExactlyTheCodes(t *testing.T) {
	b, err := os.ReadFile("../../../../docs/diary/reference/registry.md")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	i := strings.Index(page, "### Reason codes")
	if i < 0 {
		t.Fatal("the page has no Reason codes section")
	}
	section := page[i:]
	if j := strings.Index(section, "\n## "); j >= 0 {
		section = section[:j]
	}
	rows := map[string]string{}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "| `") {
			continue
		}
		cells := strings.Split(strings.Trim(line, "| "), " | ")
		if len(cells) != 3 {
			t.Fatalf("a row with %d cells: %s", len(cells), line)
		}
		rows[strings.Trim(cells[0], "`")] = cells[1] + "|" + cells[2]
	}
	if len(rows) != len(Codes) {
		t.Errorf("the page lists %d codes, the code %d", len(rows), len(Codes))
	}
	for _, d := range Codes {
		want := strings.ReplaceAll(d.Where, ",", ", ") + "|" + d.Sentence
		if got, ok := rows[d.Code]; !ok || got != want {
			t.Errorf("%s: page %q, code %q", d.Code, got, want)
		}
	}
}
