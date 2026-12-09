package core

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func deskMux(cfg DeskConfig) http.Handler {
	mux := http.NewServeMux()
	MountDesk(mux, cfg)
	return mux
}

func deskGet(h http.Handler, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	hr := httptest.NewRequest("GET", path, nil)
	hr.Host = "127.0.0.1:8081"
	h.ServeHTTP(w, hr)
	return w
}

var wantDeskHeaders = map[string]string{
	"Content-Security-Policy": "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
	"X-Content-Type-Options":  "nosniff",
	"Referrer-Policy":         "no-referrer",
	"Cache-Control":           "no-store",
}

func TestDeskServesPageAndAssetsWithSecurityHeaders(t *testing.T) {
	h := deskMux(DeskConfig{Title: "Fernvale Bank: approvals desk", Ledger: true})
	for path, ctype := range map[string]string{"/desk": "text/html", "/desk/app.js": "text/javascript", "/desk/app.css": "text/css"} {
		w := deskGet(h, path)
		if w.Code != 200 {
			t.Fatalf("%s: %d", path, w.Code)
		}
		if got := w.Header().Get("Content-Type"); !strings.HasPrefix(got, ctype) {
			t.Fatalf("%s: content type %q, want %q", path, got, ctype)
		}
		for k, v := range wantDeskHeaders {
			if got := w.Header().Get(k); got != v {
				t.Fatalf("%s: header %s = %q, want %q", path, k, got, v)
			}
		}
	}
}

func TestDeskPageEscapesTitleAndCarriesLedgerFlag(t *testing.T) {
	on := deskGet(deskMux(DeskConfig{Title: "A <b>&\"bank\"", Ledger: true}), "/desk").Body.String()
	if strings.Contains(on, "<b>") || !strings.Contains(on, "&lt;b&gt;") {
		t.Fatal("the title must be HTML escaped")
	}
	if !strings.Contains(on, `data-ledger="1"`) {
		t.Fatal("ledger flag missing")
	}
	off := deskGet(deskMux(DeskConfig{Title: "x"}), "/desk").Body.String()
	if !strings.Contains(off, `data-ledger="0"`) {
		t.Fatal("ledger flag should be 0")
	}
}

func TestDeskFilesAreSafe(t *testing.T) {
	h := deskMux(DeskConfig{Title: "t", Ledger: true})
	page := deskGet(h, "/desk").Body.String()
	js := deskGet(h, "/desk/app.js").Body.String()
	css := deskGet(h, "/desk/app.css").Body.String()
	external := regexp.MustCompile(`(?i)https?://|//cdn|@import|url\(`)
	for name, body := range map[string]string{"page": page, "js": js, "css": css} {
		for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "localStorage", "sessionStorage", "document.cookie"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s contains %q", name, bad)
			}
		}
		if external.MatchString(body) {
			t.Errorf("%s holds an external reference", name)
		}
	}
	scripts := regexp.MustCompile(`(?is)<script[^>]*>(.*?)</script>`).FindAllStringSubmatch(page, -1)
	if len(scripts) == 0 {
		t.Fatal("page has no script tag")
	}
	for _, s := range scripts {
		if strings.TrimSpace(s[1]) != "" {
			t.Fatalf("inline script body: %q", s[1])
		}
	}
	if regexp.MustCompile(`(?i)\son[a-z]+\s*=|\sstyle\s*=|<style`).MatchString(page) {
		t.Fatal("inline handler or style in the page")
	}
	if !strings.Contains(page, `src="/desk/app.js"`) || !strings.Contains(page, `href="/desk/app.css"`) {
		t.Fatal("page must load its own assets")
	}
}

func TestDeskTokenIsKeptOnlyInMemoryAndSentAsBearer(t *testing.T) {
	js := deskGet(deskMux(DeskConfig{Title: "t"}), "/desk/app.js").Body.String()
	if !strings.Contains(js, "Authorization") || !strings.Contains(js, "Bearer ") {
		t.Fatal("the decision must send a Bearer token")
	}
	if strings.Contains(js, "location.search") || strings.Contains(js, "location.hash") {
		t.Fatal("the script must not read a token from the URL")
	}
}

func TestDeskOnlyGET(t *testing.T) {
	h := deskMux(DeskConfig{Title: "t"})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "http://127.0.0.1:8081/desk", strings.NewReader("{}")))
	if w.Code != 405 {
		t.Fatalf("POST /desk: %d", w.Code)
	}
	if deskGet(h, "/desk/nothing").Code != 404 {
		t.Fatal("unknown asset must be 404")
	}
}
