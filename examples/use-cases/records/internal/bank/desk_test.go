package bank

import (
	"strings"
	"testing"
)

func TestRESTDeskPageAndExistingRoutes(t *testing.T) {
	d, _ := newDomain(t)
	w := rest(t, d, "GET", "/desk", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Fernvale Bank") || !strings.Contains(w.Body.String(), `data-ledger="1"`) {
		t.Fatalf("/desk: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("no CSP")
	}
	if rest(t, d, "GET", "/desk/app.js", "", "").Code != 200 {
		t.Fatal("app.js")
	}
	// Unchanged: the API still answers, and a decision still needs a token.
	if c := rest(t, d, "GET", "/approvals", "", "").Code; c != 200 {
		t.Fatalf("/approvals: %d", c)
	}
	if c := rest(t, d, "POST", "/approvals/APR-0001/approve", "", `{}`).Code; c != 401 {
		t.Fatalf("approve without token: %d", c)
	}
}
