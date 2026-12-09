package equipment

import (
	"strings"
	"testing"
)

func TestRESTDeskPageAndExistingRoutes(t *testing.T) {
	d, _ := newDomain(t)
	w := rest(t, d, "GET", "/desk", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Kestrel Valley") || !strings.Contains(w.Body.String(), `data-ledger="0"`) {
		t.Fatalf("/desk: %d %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("no CSP")
	}
	if rest(t, d, "GET", "/desk/app.css", "", "").Code != 200 {
		t.Fatal("app.css")
	}
	if c := rest(t, d, "GET", "/approvals", "", "").Code; c != 200 {
		t.Fatalf("/approvals: %d", c)
	}
	if c := rest(t, d, "POST", "/approvals/APR-0001/approve", "", `{}`).Code; c != 401 {
		t.Fatalf("approve without token: %d", c)
	}
}
