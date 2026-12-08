package kb

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/openagentix/openagentix/services/kb/internal/embed"
)

func TestConsoleStatsHoldsCountsAndNoText(t *testing.T) {
	s := newSvc(embed.None{})
	s.DocMaxChars = 5000
	ctx := context.Background()
	if _, err := s.Put(ctx, "runbooks", "restart", DocInput{Title: "Private title", SourceURI: "https://wiki.example/private", Text: "Secret sentence about the restart.\n\nAnother private paragraph that is long enough to be a second chunk of text."}); err != nil {
		t.Fatal(err)
	}
	st, err := s.ConsoleStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Collections) != 1 || st.Collections[0].Name != "runbooks" || st.Collections[0].Documents != 1 || st.Collections[0].Chunks < 1 || st.Collections[0].LastIngest == "" {
		t.Fatalf("collections: %+v", st.Collections)
	}
	if st.Graph.Enabled || len(st.Graph.Collections) != 0 {
		t.Fatalf("graph is off but the answer has it: %+v", st.Graph)
	}
	raw, _ := json.Marshal(st)
	for _, leak := range []string{"Secret sentence", "private", "Private title", "wiki.example"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("the stats carry %q: %s", leak, raw)
		}
	}
}
